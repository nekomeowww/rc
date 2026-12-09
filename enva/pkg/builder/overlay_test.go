package builder

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nekomeowww/rc/enva/pkg/builder/overlays"
	"github.com/nekomeowww/rc/enva/pkg/builder/step"
	"github.com/nekomeowww/rc/enva/pkg/registry"
	"github.com/nekomeowww/rc/enva/pkg/report"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

const (
	overlayModelsRef    = "registry.example.com/models/demo:v1"
	overlayModelsDigest = "sha256:4444444444444444444444444444444444444444444444444444444444444444"
	overlayPushDigest   = "sha256:5555555555555555555555555555555555555555555555555555555555555555"
	overlayHitDigest    = "sha256:6666666666666666666666666666666666666666666666666666666666666666"
)

func pixiOverlay() envspec.OverlayRef {
	return envspec.OverlayRef{
		Name:     "py",
		Kind:     envspec.OverlayKindPixi,
		LockPath: envspec.PixiLockFile,
		Files: map[string]string{
			envspec.PixiManifestFile: "[workspace]\nchannels = [\"conda-forge\"]\n",
			envspec.PixiLockFile:     "version: 6\n",
		},
	}
}

func protoOverlay() envspec.OverlayRef {
	return envspec.OverlayRef{
		Name: "tools",
		Kind: envspec.OverlayKindProto,
		Files: map[string]string{
			envspec.ProtoToolsFile: "node = \"22\"\n",
		},
	}
}

// overlayRegistry resolves base and overlay refs, answers HEAD per tag
// prefix, and returns labels of overlay images.
type overlayRegistry struct {
	fakeInPlaceRegistry

	overlayHit string
	labels     map[string]string
}

func (r *overlayRegistry) ResolveDigest(_ context.Context, ref string) (string, error) {
	if ref == overlayModelsRef {
		return overlayModelsDigest, nil
	}

	return inPlaceBaseDigest, nil
}

func (r *overlayRegistry) Head(_ context.Context, ref string) (string, bool, error) {
	if strings.Contains(ref, "/setups/") {
		return r.overlayHit, r.overlayHit != "", nil
	}

	return r.headDigest, r.headDigest != "", nil
}

func (r *overlayRegistry) FetchImageLabels(context.Context, string) (map[string]string, error) {
	return r.labels, nil
}

// overlayPusher records every push and answers with distinct digests.
type overlayPusher struct {
	reqs []registry.PushRequest
}

func (p *overlayPusher) AppendAndPush(_ context.Context, req registry.PushRequest) (string, error) {
	p.reqs = append(p.reqs, req)

	if req.BaseRef == "" {
		return overlayPushDigest, nil
	}

	return inPlacePushDigest, nil
}

// overlayRunner fakes pixi and proto: it writes what the tool would install
// under root and the activation a pixi step reports into scratch.
type overlayRunner struct {
	root    string
	scratch string
	ran     []step.Step
	files   map[string]map[string]string
}

const pixiActivation = `{"environment_variables":{` +
	`"CONDA_PREFIX":"/opt/rc/envs/py/.pixi/envs/default",` +
	`"PATH":"/opt/rc/envs/py/.pixi/envs/default/bin:/usr/bin",` +
	`"PIXI_ENVIRONMENT_NAME":"default",` +
	`"PIXI_EXE":"/run/rc/setup/bin/pixi",` +
	`"PIXI_IN_SHELL":"1",` +
	`"PIXI_PROMPT":"(py) "}}`

func (r *overlayRunner) run(_ context.Context, s step.Step, _ []string, out io.Writer) error {
	r.ran = append(r.ran, s)

	_, _ = io.WriteString(out, "ran "+s.Name+"\n")

	for rel, body := range r.files[s.Name] {
		p := filepath.Join(r.root, rel)

		err := os.MkdirAll(filepath.Dir(p), 0o755)
		if err != nil {
			return err
		}

		err = os.WriteFile(p, []byte(body), 0o755)
		if err != nil {
			return err
		}
	}

	if s.Name == "overlay-py" {
		return os.WriteFile(filepath.Join(r.scratch, "activation-py.json"), []byte(pixiActivation), 0o644)
	}

	return nil
}

func newOverlayTest(
	t *testing.T,
	refs ...envspec.OverlayRef,
) (*Builder, *overlayRegistry, *overlayPusher, *overlayRunner, Options) {
	t.Helper()

	_, _, _, opts := newInPlaceTest(t, "") //nolint:dogsled // only options are needed from the shared fixture helper
	opts.Spec.Overlays = refs
	require.NoError(t, opts.Spec.Validate())

	tools := t.TempDir()
	for _, tool := range []string{
		"pixi",
		"proto",
		"proto-shim",
		overlays.CABundle,
	} {
		require.NoError(t, os.WriteFile(filepath.Join(tools, tool), []byte("#!/bin/sh\n"), 0o755))
	}

	opts.ToolsDir = tools

	runner := &overlayRunner{
		root:    opts.Root,
		scratch: opts.OutputDir,
		files: map[string]map[string]string{
			stepInstallPackages: {
				testJQPath: testJQBinary,
			},
			"overlay-py": {
				"opt/rc/envs/py/.pixi/envs/default/bin/python": "python",
			},
			"overlay-tools": {
				"opt/rc/envs/tools/bin/node":                    "node",
				"opt/rc/envs/tools/tools/node/22.11.0/bin/npm":  "npm",
				"opt/rc/envs/tools/tools/node/22.11.0/bin/node": "node",
			},
		},
	}
	opts.RunStep = runner.run
	reg := &overlayRegistry{}
	pusher := &overlayPusher{}

	b, err := New(reg, pusher)
	require.NoError(t, err)

	return b, reg, pusher, runner, opts
}

func build(t *testing.T, b *Builder, opts Options) *PublishResult {
	t.Helper()

	outcome, err := b.Build(context.Background(), opts)
	require.NoError(t, err)
	require.Equal(t, report.OutcomeSucceeded, outcome.BuildResult.Outcome)

	return outcome
}

func TestBuildOverlays(t *testing.T) {
	t.Parallel()

	t.Run("resolves an image overlay without building", func(t *testing.T) {
		t.Parallel()

		b, _, pusher, runner, opts := newOverlayTest(t, envspec.OverlayRef{
			Name:    "models",
			Kind:    envspec.OverlayKindWeights,
			Ref:     overlayModelsRef,
			Default: true,
		})
		outcome := build(t, b, opts)

		for _, step := range runner.ran {
			assert.False(t, strings.HasPrefix(step.Name, "overlay-"), step.Name)
		}

		require.Len(t, pusher.reqs, 1, "only the environment image is pushed")
		require.Len(t, outcome.ResolvedEnv.Overlays, 1)
		assert.Equal(t, envspec.ResolvedOverlay{
			Name:      "models",
			Image:     "registry.example.com/models/demo@" + overlayModelsDigest,
			MountPath: "/opt/rc/envs/models",
			Default:   true,
		}, outcome.ResolvedEnv.Overlays[0])
	})

	// ROOT CAUSE:
	//
	// The pixi activation kept the shell-hook variables that describe the
	// build (PIXI_EXE, PIXI_IN_SHELL, PIXI_PROMPT), which pointed at a pixi
	// binary that is gone at runtime.
	//
	// The activation now drops them.
	t.Run("builds an overlay from an empty mount path", func(t *testing.T) {
		t.Parallel()

		// Whatever the base image or a system step put at the mount path is not
		// covered by the overlay key, so it must not end up in the overlay
		// image other environments reuse. The mount hides it at runtime.
		b, _, pusher, runner, opts := newOverlayTest(t, pixiOverlay())
		fromBase := filepath.Join(opts.Root, "opt/rc/envs/py/from-base")
		require.NoError(t, os.MkdirAll(filepath.Dir(fromBase), 0o755))
		require.NoError(t, os.WriteFile(fromBase, []byte("base"), 0o644))

		runner.files[stepInstallPackages]["opt/rc/envs/py/lib/from-system"] = "system"

		build(t, b, opts)

		var overlay registry.PushRequest

		for _, req := range pusher.reqs {
			if req.BaseRef == "" {
				overlay = req
			}
		}

		overlayLayer := readLayer(t, overlay.Layer)
		assert.NotContains(t, overlayLayer, "from-base")
		assert.NotContains(t, overlayLayer, "lib/from-system")
		assert.Contains(t, overlayLayer, "pixi.toml")
	})

	t.Run("builds, captures, and pushes a pixi overlay on its own", func(t *testing.T) {
		t.Parallel()

		b, _, pusher, runner, opts := newOverlayTest(t, pixiOverlay())
		outcome := build(t, b, opts)

		require.Len(t, runner.ran, 2)
		step := runner.ran[1]
		assert.Equal(t, "overlay-py", step.Name)
		assert.Contains(t, step.Script, "pixi install --locked")
		assert.Contains(t, step.Script, "shell-hook --json")
		assert.Contains(t, step.Script, "/opt/rc/envs/py")

		manifest, err := os.ReadFile(filepath.Join(opts.Root, "opt/rc/envs/py/pixi.toml"))
		require.NoError(t, err)
		assert.Contains(t, string(manifest), "conda-forge")

		require.Len(t, pusher.reqs, 2)

		env, overlay := pusher.reqs[0], pusher.reqs[1]
		if env.BaseRef == "" {
			env, overlay = overlay, env
		}

		envLayer := readLayer(t, env.Layer)
		assert.Contains(t, envLayer, testJQPath)

		for name := range envLayer {
			assert.False(t, strings.HasPrefix(name, "opt/rc/envs"), "environment layer holds overlay path %s", name)
		}

		assert.Empty(t, overlay.BaseRef)

		overlayTag := inPlaceRegistry + "/setups/py:" + BuildKeyTagPrefix
		assert.True(t, strings.HasPrefix(overlay.TargetRef, overlayTag), overlay.TargetRef)
		overlayLayer := readLayer(t, overlay.Layer)
		assert.Equal(t, "python", overlayLayer[".pixi/envs/default/bin/python"])
		assert.Contains(t, overlayLayer, "pixi.toml")

		var label OverlayLabel

		require.NoError(t, json.Unmarshal([]byte(overlay.Labels[OverlayLabelKey]), &label))
		assert.Equal(t, "/opt/rc/envs/py", label.MountPath)

		require.Len(t, outcome.ResolvedEnv.Overlays, 1)
		resolved := outcome.ResolvedEnv.Overlays[0]
		assert.Equal(t, inPlaceRegistry+"/setups/py@"+overlayPushDigest, resolved.Image)
		require.NotNil(t, resolved.Activation)
		assert.Equal(t, []string{"/opt/rc/envs/py/.pixi/envs/default/bin"}, resolved.Activation.PathPrepend)
		assert.Equal(t, "/opt/rc/envs/py/.pixi/envs/default", resolved.Activation.Env["CONDA_PREFIX"])
		assert.NotContains(t, resolved.Activation.Env, "PATH")
		// Build-time shell state: the pixi binary is gone at runtime.
		assert.NotContains(t, resolved.Activation.Env, "PIXI_EXE")
		assert.NotContains(t, resolved.Activation.Env, "PIXI_IN_SHELL")
		assert.NotContains(t, resolved.Activation.Env, "PIXI_PROMPT")
		assert.Equal(t, label.Activation, resolved.Activation)
	})

	// ROOT CAUSE:
	//
	// Overlay steps relied on the base image's CA store, and base images
	// such as ubuntu ship none, so pixi and proto could not reach HTTPS
	// channels in a real base image.
	//
	// A CA bundle now ships with the overlay tools and every overlay step
	// gets SSL_CERT_FILE pointing at it.
	t.Run("points overlay steps at the bundled CAs", func(t *testing.T) {
		t.Parallel()

		// Base images such as ubuntu ship no CA certificates, and the static
		// pixi and proto binaries read only the system store or SSL_CERT_FILE.
		b, _, _, runner, opts := newOverlayTest(t, pixiOverlay(), protoOverlay())
		build(t, b, opts)

		bundle := filepath.Join(opts.PreparedDir, "bin", overlays.CABundle)
		require.FileExists(t, bundle)
		require.Greater(t, len(runner.ran), 1, "expected overlay steps to run")

		for _, step := range runner.ran[1:] {
			assert.Equal(t, bundle, step.Env["SSL_CERT_FILE"], step.Name)
		}
	})

	t.Run("copies the CA bundle of CABundleFile", func(t *testing.T) {
		t.Parallel()

		b, _, _, _, opts := newOverlayTest(t, pixiOverlay())
		opts.CABundleFile = filepath.Join(t.TempDir(), "ca.crt")
		require.NoError(t, os.WriteFile(opts.CABundleFile, []byte("custom CA"), 0o644))
		build(t, b, opts)

		bundle, err := os.ReadFile(filepath.Join(opts.PreparedDir, "bin", overlays.CABundle))
		require.NoError(t, err)
		assert.Equal(t, "custom CA", string(bundle))
	})

	// ROOT CAUSE:
	//
	// proto install created no shims because proto-shim was not in the
	// overlay's bin, and the activation PATH held only that bin, so tool
	// companions such as npm needed the proto binary at runtime.
	//
	// The build now copies proto-shim into the overlay's bin first, and the
	// activation PATH also holds each tool's own bin.
	t.Run("installs a proto overlay into its mount path", func(t *testing.T) {
		t.Parallel()

		b, _, pusher, runner, opts := newOverlayTest(t, protoOverlay())
		outcome := build(t, b, opts)

		step := runner.ran[1]
		assert.Equal(t, "overlay-tools", step.Name)
		assert.Contains(t, step.Script, "proto install")
		// proto creates shims only with proto-shim in $PROTO_HOME/bin.
		assert.Contains(t, step.Script, "proto-shim")
		assert.FileExists(t, filepath.Join(opts.PreparedDir, "bin", "proto-shim"))
		assert.Equal(t, "/opt/rc/envs/tools", step.Env["PROTO_HOME"])
		require.Len(t, pusher.reqs, 2)

		resolved := outcome.ResolvedEnv.Overlays[0]
		require.NotNil(t, resolved.Activation)
		// bin holds only each tool's primary binary; npm and npx live in the
		// tool's own bin, which proto reaches through shims that need proto.
		assert.Equal(t, []string{
			"/opt/rc/envs/tools/bin",
			"/opt/rc/envs/tools/tools/node/22.11.0/bin",
		}, resolved.Activation.PathPrepend)
		assert.Equal(t, "/opt/rc/envs/tools", resolved.Activation.Env["PROTO_HOME"])
	})

	t.Run("reuses a built overlay from the registry", func(t *testing.T) {
		t.Parallel()

		b, reg, pusher, runner, opts := newOverlayTest(t, pixiOverlay())
		activation := &envspec.ActivationSpec{
			PathPrepend: []string{
				"/opt/rc/envs/py/.pixi/envs/default/bin",
			},
		}
		label, err := json.Marshal(OverlayLabel{
			SchemaVersion: envspec.SchemaVersionV1,
			Name:          "py",
			Kind:          envspec.OverlayKindPixi,
			MountPath:     "/opt/rc/envs/py",
			Activation:    activation,
		})
		require.NoError(t, err)

		reg.overlayHit = overlayHitDigest
		reg.labels = map[string]string{
			OverlayLabelKey: string(label),
		}
		reg.headDigest = inPlaceHitDigest

		outcome := build(t, b, opts)

		assert.Empty(t, runner.ran)
		assert.Empty(t, pusher.reqs)
		assert.True(t, outcome.BuildResult.CacheStats.RegistryHeadHit)
		require.Len(t, outcome.ResolvedEnv.Overlays, 1)
		assert.Equal(t, inPlaceRegistry+"/setups/py@"+overlayHitDigest, outcome.ResolvedEnv.Overlays[0].Image)
		assert.Equal(t, activation, outcome.ResolvedEnv.Overlays[0].Activation)
	})
}

func TestOverlayToolsDigest(t *testing.T) {
	t.Parallel()

	t.Run("changes with the overlay tool binary", func(t *testing.T) {
		t.Parallel()

		// The image pins pixi and proto, so a new enva release can ship
		// another tool version. Overlays it builds must not reuse images
		// built by the old one.
		tags := map[string]string{}

		for _, pixi := range []string{
			"#!/bin/sh\n# pixi 0.85.0\n",
			"#!/bin/sh\n# pixi 0.86.0\n",
		} {
			b, _, _, _, opts := newOverlayTest(t, pixiOverlay())
			require.NoError(t, os.WriteFile(filepath.Join(opts.ToolsDir, "pixi"), []byte(pixi), 0o755))
			prepared, err := b.Prepare(context.Background(), opts)
			require.NoError(t, err)
			require.Len(t, prepared.Overlays, 1)
			tags[pixi] = prepared.Overlays[0].TagRef
		}

		assert.Len(t, slices.Compact(slices.Sorted(maps.Values(tags))), 2)
	})
}

func TestWriteOverlayFilesRejectsEscapingNames(t *testing.T) {
	t.Parallel()

	badNames := []string{
		`..\..\escape`,
		"../escape",
		"/etc/passwd",
		"C:escape",
		".",
		"",
	}
	for _, name := range badNames {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			parent := t.TempDir()
			dir := filepath.Join(parent, "mount")
			err := writeOverlayFiles(dir, envspec.OverlayRef{
				Name: "py",
			}, map[string]string{
				name: "x",
			})
			require.Error(t, err)
			assert.NoFileExists(t, filepath.Join(parent, "escape"))
		})
	}
}

func readLayer(t *testing.T, open func() (io.ReadCloser, error)) map[string]string {
	t.Helper()

	p := &fakeImagePusher{}
	_, err := p.AppendAndPush(context.Background(), registry.PushRequest{
		Layer: open,
	})
	require.NoError(t, err)

	return p.layer
}
