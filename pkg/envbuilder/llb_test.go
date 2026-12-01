package envbuilder

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/moby/buildkit/client/llb"
	"github.com/moby/buildkit/solver/pb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/pkg/envspec"
)

func unmarshalLLBOps(t *testing.T, state llb.State) []*pb.Op {
	t.Helper()
	def, err := state.Marshal(context.Background())
	require.NoError(t, err)

	ops := make([]*pb.Op, 0, len(def.Def))
	for _, dt := range def.Def {
		var op pb.Op
		require.NoError(t, op.UnmarshalVT(dt))
		ops = append(ops, &op)
	}
	return ops
}

func TestCompileBakeLLBAPTHygieneFeaturesAndSecrets(t *testing.T) {
	spec := &envspec.EnvSpec{
		SchemaVersion: envspec.SchemaVersionV1,
		Platform: envspec.PlatformSpec{
			OS:   envspec.PlatformOSLinux,
			Arch: envspec.PlatformArchAMD64,
		},
		Base: envspec.BaseSpec{
			Image: testBaseImage,
		},
		Bake: &envspec.BakeSpec{
			PackageManager: pkgMgrAPT,
			Packages: []string{
				"jq",
				"ca-certificates",
				"curl",
			},
			Env: map[string]envspec.EnvValue{
				"PIP_INDEX_URL": {
					Type:  envspec.EnvValueTypeLiteral,
					Value: "https://pypi.example.com/simple",
				},
				"NPM_TOKEN": {
					Type:  envspec.EnvValueTypeSecret,
					Value: "npm-token-secret",
				},
			},
			Layers: []envspec.BakeLayer{
				{
					Name: "install-go",
					Feature: &envspec.DevContainerFeature{
						Ref: testFeatureGoRef,
						With: map[string]envspec.OptionValue{
							testOptVersion:        envspec.StringOption("1.24.2"),
							testOptInstallGoTools: envspec.BoolOption(false),
						},
					},
				},
				{
					Name: "custom-setup",
					Run:  "echo building",
				},
			},
		},
		Runtime: envspec.RuntimeSpec{
			Workdir: "/workspace",
		},
	}

	featureDir := t.TempDir()
	prepared := []PreparedFeature{
		{
			Ref:       testFeatureGoRef,
			Digest:    "sha256:abcdef123456",
			LocalName: "feature-0-abcdef123456",
			Dir:       featureDir,
			Metadata: FeatureMetadata{
				ID: "go",
				ContainerEnv: map[string]string{
					"GOROOT": "/usr/local/go",
				},
			},
			Options: spec.Bake.Layers[0].Feature.With,
		},
	}

	compiled, err := CompileBakeLLB(
		spec,
		envspec.CompileTarget{
			OS:      envspec.PlatformOSLinux,
			Arch:    envspec.PlatformArchAMD64,
			Flatten: false,
		},
		CompileBakeOptions{
			PreparedFeatures: prepared,
		},
	)
	require.NoError(t, err)
	require.NotNil(t, compiled)

	assert.Equal(t, []string{"npm-token-secret"}, compiled.SecretIDs)
	assert.Equal(t, featureDir, compiled.LocalDirs["feature-0-abcdef123456"])
	assert.Equal(t, "1000:1000", compiled.ImageConfig.Config.User)
	assert.Equal(t, "/workspace", compiled.ImageConfig.Config.WorkingDir)

	// ContainerEnv from feature is propagated, but secret NPM_TOKEN MUST NOT appear in image ENV.
	assert.Contains(t, compiled.ImageConfig.Config.Env, "GOROOT=/usr/local/go")
	for _, envEntry := range compiled.ImageConfig.Config.Env {
		assert.False(
			t,
			strings.HasPrefix(envEntry, "NPM_TOKEN="),
			"secret must never be persisted into image ENV",
		)
	}

	ops := unmarshalLLBOps(t, compiled.State)

	var (
		foundAPTHygiene   bool
		foundAPTCache     bool
		foundRattlerCache bool
		foundUVCache      bool
		foundFeatureRW    bool
		foundSecretMount  bool
	)

	for _, op := range ops {
		execOp := op.GetExec()
		if execOp == nil {
			continue
		}
		joinedArgs := strings.Join(execOp.Meta.Args, " ")
		if strings.Contains(joinedArgs, "docker-clean") &&
			strings.Contains(joinedArgs, "Keep-Downloaded-Packages") {
			foundAPTHygiene = true
		}

		// Verify secret is never passed in exec Meta.Env directly.
		for _, envEntry := range execOp.Meta.Env {
			assert.False(
				t,
				strings.HasPrefix(envEntry, "NPM_TOKEN="),
				"secret must not be injected via exec ENV",
			)
		}

		for _, m := range execOp.Mounts {
			if m.MountType == pb.MountType_CACHE {
				switch m.Dest {
				case aptCacheTarget:
					foundAPTCache = true
				case rattlerCacheTarget:
					foundRattlerCache = true
				case uvCacheTarget:
					foundUVCache = true
				}
			}
			if m.MountType == pb.MountType_BIND && strings.HasPrefix(m.Dest, "/tmp/build-features/") {
				assert.False(t, m.Readonly, "feature bind-mount must be rw (ephemeral)")
				foundFeatureRW = true
			}
			if m.MountType == pb.MountType_SECRET && m.Dest == "/run/secrets/NPM_TOKEN" {
				assert.Equal(t, "npm-token-secret", m.SecretOpt.ID)
				foundSecretMount = true
			}
		}
	}

	assert.True(t, foundAPTHygiene, "expected APT docker-clean hygiene step")
	assert.True(t, foundAPTCache, "expected persistent /var/cache/apt cache mount")
	assert.True(t, foundRattlerCache, "expected persistent rattler cache mount")
	assert.True(t, foundUVCache, "expected persistent uv cache mount")
	assert.True(t, foundFeatureRW, "expected rw llb.Local bind-mount for Dev Container Feature")
	assert.True(t, foundSecretMount, "expected llb.AddSecret mount for NPM_TOKEN")
}

func TestCompileOverlayLLBPixiConstantPrefixAndActivationLabel(t *testing.T) {
	overlay := envspec.OverlayRef{
		Name:     "ml-py",
		Kind:     envspec.OverlayKindPixi,
		LockPath: testPixiLock,
		EnvName:  "default",
		Default:  true,
	}
	platform := envspec.PlatformSpec{
		OS:   envspec.PlatformOSLinux,
		Arch: envspec.PlatformArchAMD64,
	}
	target := envspec.CompileTarget{
		OS:       envspec.PlatformOSLinux,
		Arch:     envspec.PlatformArchAMD64,
		LockMode: envspec.LockModeFrozen,
	}

	ctxDir := t.TempDir()
	compiled, err := CompileOverlayLLB(overlay, platform, target, CompileOverlayOptions{
		LocalContextDir: ctxDir,
	})
	require.NoError(t, err)
	assert.Equal(t, "/opt/rc/setups/ml-py", compiled.MountPath)
	assert.Equal(t, ctxDir, compiled.LocalDirs["overlay-ctx-ml-py"])

	// Verify io.ayaka.rc.setup.v1 label payload.
	labelRaw, ok := compiled.ImageConfig.Config.Labels[SetupLabelKey]
	require.True(t, ok, "expected %s image label", SetupLabelKey)

	var payload SetupLabelPayload
	require.NoError(t, json.Unmarshal([]byte(labelRaw), &payload))
	assert.Equal(t, "ml-py", payload.Name)
	assert.Equal(t, "/opt/rc/setups/ml-py", payload.MountPath)
	require.NotNil(t, payload.Activation)
	assert.Equal(t, []string{"/opt/rc/setups/ml-py/.pixi/envs/default/bin"}, payload.Activation.PathPrepend)
	assert.Equal(t, "/opt/rc/setups/ml-py/share/jupyter", payload.Activation.JupyterPath)

	// Verify Pixi build script runs at canonical prefix, cleans dangling symlinks,
	// evaluates pixi shell-hook, generates Jupyter kernel.json, and normalizes 0:0 perms.
	ops := unmarshalLLBOps(t, compiled.State)
	var foundPixiExec bool
	var foundCopyToScratch bool
	for _, op := range ops {
		if execOp := op.GetExec(); execOp != nil {
			joined := strings.Join(execOp.Meta.Args, " ")
			if strings.Contains(joined, "pixi install --frozen") &&
				strings.Contains(joined, "/opt/rc/setups/ml-py") &&
				strings.Contains(joined, "-xtype l -delete") &&
				strings.Contains(joined, "pixi shell-hook --as-is -s bash") &&
				strings.Contains(joined, "ipykernel") &&
				strings.Contains(joined, "chown -R 0:0") {
				foundPixiExec = true
			}
		}
		if fileOp := op.GetFile(); fileOp != nil {
			for _, act := range fileOp.Actions {
				if cp := act.GetCopy(); cp != nil && cp.Src == "/opt/rc/setups/ml-py" && cp.Dest == "/" {
					foundCopyToScratch = true
				}
			}
		}
	}
	assert.True(t, foundPixiExec, "expected constant-prefix pixi exec step")
	assert.True(t, foundCopyToScratch, "expected copy from canonical mountPath into scratch")
}

func TestCompileOverlayLLBRejectsNixInV1(t *testing.T) {
	_, err := CompileOverlayLLB(
		envspec.OverlayRef{
			Name: "nix-tools",
			Kind: envspec.OverlayKindNix,
			Ref:  "flake.lock",
		},
		envspec.PlatformSpec{
			OS:   envspec.PlatformOSLinux,
			Arch: envspec.PlatformArchAMD64,
		},
		envspec.CompileTarget{
			OS:   envspec.PlatformOSLinux,
			Arch: envspec.PlatformArchAMD64,
		},
		CompileOverlayOptions{},
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "V3")
}

func TestCompileBakeLLBFlattenMergesOverlay(t *testing.T) {
	spec := &envspec.EnvSpec{
		SchemaVersion: envspec.SchemaVersionV1,
		Platform: envspec.PlatformSpec{
			OS:   envspec.PlatformOSLinux,
			Arch: envspec.PlatformArchAMD64,
		},
		Base: envspec.BaseSpec{
			Image: testBaseImage,
		},
		Overlays: []envspec.OverlayRef{
			{
				Name:    "py",
				Kind:    envspec.OverlayKindOCI,
				Ref:     "registry.example.com/setups/py:1",
				Default: true,
			},
		},
	}

	ovCompiled, err := CompileOverlayLLB(
		spec.Overlays[0],
		spec.Platform,
		envspec.CompileTarget{
			OS:      envspec.PlatformOSLinux,
			Arch:    envspec.PlatformArchAMD64,
			Flatten: true,
		},
		CompileOverlayOptions{},
	)
	require.NoError(t, err)

	ovCompiled.Activation = &envspec.ActivationSpec{
		PathPrepend: []string{"/opt/rc/setups/py/bin"},
		Env: map[string]string{
			"CONDA_PREFIX": "/opt/rc/setups/py",
		},
		JupyterPath: "/opt/rc/setups/py/share/jupyter",
	}

	baked, err := CompileBakeLLB(
		spec,
		envspec.CompileTarget{
			OS:      envspec.PlatformOSLinux,
			Arch:    envspec.PlatformArchAMD64,
			Flatten: true,
		},
		CompileBakeOptions{
			FlattenedOverlays: []FlattenedOverlayInput{
				{
					Overlay:    spec.Overlays[0],
					State:      ovCompiled.State,
					MountPath:  ovCompiled.MountPath,
					Activation: ovCompiled.Activation,
				},
			},
		},
	)
	require.NoError(t, err)
	assert.Contains(t, baked.ImageConfig.Config.Env, "CONDA_PREFIX=/opt/rc/setups/py")
	assert.Contains(t, baked.ImageConfig.Config.Env, "JUPYTER_PATH=/opt/rc/setups/py/share/jupyter")

	ops := unmarshalLLBOps(t, baked.State)
	var foundFlattenCopy bool
	for _, op := range ops {
		if fileOp := op.GetFile(); fileOp != nil {
			for _, act := range fileOp.Actions {
				if cp := act.GetCopy(); cp != nil && cp.Dest == "/opt/rc/setups/py" {
					foundFlattenCopy = true
				}
			}
		}
	}
	assert.True(t, foundFlattenCopy, "expected COPY --from folding overlay into /opt/rc/setups/py")
}
