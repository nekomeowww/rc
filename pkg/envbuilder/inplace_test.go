package envbuilder

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/pkg/envspec"
)

const (
	inPlaceBaseDigest  = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	inPlaceHitDigest   = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	inPlacePushDigest  = "sha256:3333333333333333333333333333333333333333333333333333333333333333"
	inPlaceBaseImage   = "registry.example.com/library/ubuntu:24.04"
	inPlaceRegistry    = "registry.example.com/rc"
	inPlaceFeatureRef  = "ghcr.io/devcontainers/features/node:1"
	inPlaceFeatureID   = "node"
	inPlaceSecretID    = "npm-token"
	inPlaceSecretValue = "s3cr3t-value"
)

func inPlaceSpec(t *testing.T, bake *envspec.BakeSpec) *envspec.EnvSpec {
	t.Helper()

	spec := &envspec.EnvSpec{
		SchemaVersion: envspec.SchemaVersionV1,
		Platform: envspec.PlatformSpec{
			OS:   envspec.PlatformOSLinux,
			Arch: envspec.PlatformArchAMD64,
		},
		Base: envspec.BaseSpec{
			Image: inPlaceBaseImage,
		},
		Bake: bake,
	}
	require.NoError(t, spec.Validate())

	return spec
}

func preparedNodeFeature(dir string) PreparedFeature {
	return PreparedFeature{
		Ref: inPlaceFeatureRef,
		Dir: dir,
		Metadata: FeatureMetadata{
			ID: inPlaceFeatureID,
			ContainerEnv: map[string]string{
				"NODE_HOME": "/usr/local/node",
			},
		},
	}
}

func stepNames(steps []InPlaceStep) []string {
	names := make([]string, 0, len(steps))
	for _, s := range steps {
		names = append(names, s.Name)
	}

	return names
}

func TestPlanInPlaceOrdersPackagesFeaturesAndRuns(t *testing.T) {
	t.Parallel()

	spec := inPlaceSpec(t, &envspec.BakeSpec{
		PackageManager: "apt",
		Packages: []string{
			"jq",
		},
		Layers: []envspec.BakeLayer{
			{
				Feature: &envspec.DevContainerFeature{
					Ref: inPlaceFeatureRef,
				},
			},
			{
				Name: "hello",
				Run:  "echo hello > /opt/hello",
			},
			{
				Run: "echo unnamed",
			},
		},
	})

	plan, err := PlanInPlace(spec, []PreparedFeature{preparedNodeFeature("/scratch/features/node")}, nil)
	require.NoError(t, err)

	assert.Equal(t, []string{
		"install-packages",
		"install-feature-node",
		"hello",
		"bake-run-2",
	}, stepNames(plan.Steps))
	assert.Contains(t, plan.Steps[0].Script, "apt-get install -y --no-install-recommends jq")
	assert.Contains(t, plan.Steps[1].Script, "/scratch/features/node")
	assert.Contains(t, plan.Steps[1].Script, "./install.sh")
	assert.Equal(t, DefaultRemoteUser, plan.Steps[1].Env["_REMOTE_USER"])
	assert.Equal(t, "echo hello > /opt/hello", plan.Steps[2].Script)
}

func TestPlanInPlaceCarriesFeatureContainerEnvToLaterStepsAndImage(t *testing.T) {
	t.Parallel()

	spec := inPlaceSpec(t, &envspec.BakeSpec{
		Layers: []envspec.BakeLayer{
			{
				Feature: &envspec.DevContainerFeature{
					Ref: inPlaceFeatureRef,
				},
			},
			{
				Name: "after",
				Run:  "true",
			},
		},
	})

	plan, err := PlanInPlace(spec, []PreparedFeature{preparedNodeFeature("/scratch/node")}, nil)
	require.NoError(t, err)

	assert.Equal(t, "/usr/local/node", plan.Steps[1].Env["NODE_HOME"])
	assert.Equal(t, "/usr/local/node", plan.ImageEnv["NODE_HOME"])
}

func TestPlanInPlacePassesSecretsOnlyThroughStepEnv(t *testing.T) {
	t.Parallel()

	spec := inPlaceSpec(t, &envspec.BakeSpec{
		Layers: []envspec.BakeLayer{
			{
				Name: "login",
				Run:  "npm whoami",
				Env: map[string]envspec.EnvValue{
					"NPM_TOKEN": {
						Type:  envspec.EnvValueTypeSecret,
						Value: inPlaceSecretID,
					},
					"REGISTRY": {
						Type:  envspec.EnvValueTypeLiteral,
						Value: "https://registry.example.com",
					},
				},
			},
		},
	})

	plan, err := PlanInPlace(spec, nil, map[string][]byte{
		inPlaceSecretID: []byte(inPlaceSecretValue),
	})
	require.NoError(t, err)

	require.Len(t, plan.Steps, 1)
	assert.Equal(t, inPlaceSecretValue, plan.Steps[0].Env["NPM_TOKEN"])
	assert.Equal(t, "https://registry.example.com", plan.Steps[0].Env["REGISTRY"])
	assert.NotContains(t, plan.Steps[0].Script, inPlaceSecretValue)
	for k, v := range plan.ImageEnv {
		assert.NotContains(t, v, inPlaceSecretValue, k)
	}
}

func TestPlanInPlaceRejectsMissingSecret(t *testing.T) {
	t.Parallel()

	spec := inPlaceSpec(t, &envspec.BakeSpec{
		Layers: []envspec.BakeLayer{
			{
				Run: "true",
				Env: map[string]envspec.EnvValue{
					"TOKEN": {
						Type:  envspec.EnvValueTypeSecret,
						Value: "absent",
					},
				},
			},
		},
	})

	_, err := PlanInPlace(spec, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"absent"`)
}

func TestPlanInPlaceRejectsOverlays(t *testing.T) {
	t.Parallel()

	spec := inPlaceSpec(t, nil)
	spec.Overlays = []envspec.OverlayRef{
		{
			Name: "py",
			Kind: "pixi",
		},
	}

	_, err := PlanInPlace(spec, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "overlays")
}

// fakeInPlaceRegistry answers HEAD and digest lookups.
type fakeInPlaceRegistry struct {
	headDigest string
	heads      []string
}

func (f *fakeInPlaceRegistry) Head(_ context.Context, ref string) (string, bool, error) {
	f.heads = append(f.heads, ref)

	return f.headDigest, f.headDigest != "", nil
}

func (f *fakeInPlaceRegistry) ResolveDigest(context.Context, string) (string, error) {
	return inPlaceBaseDigest, nil
}

func (f *fakeInPlaceRegistry) PullFeatureBlob(context.Context, string) (string, []byte, error) {
	return "", nil, errors.New("no features in this test")
}

// fakeImagePusher records the pushed layer instead of pushing.
type fakeImagePusher struct {
	req    PushRequest
	layer  map[string]string
	called bool
}

func (f *fakeImagePusher) AppendAndPush(_ context.Context, req PushRequest) (string, error) {
	f.called = true
	f.req = req
	f.layer = map[string]string{}
	rc, err := req.Layer()
	if err != nil {
		return "", err
	}
	defer func() {
		_ = rc.Close()
	}()
	tr := tar.NewReader(rc)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			return "", err
		}
		f.layer[hdr.Name] = string(body)
	}

	return inPlacePushDigest, nil
}

// scriptedRunner runs steps by writing into the build root instead of a shell.
type scriptedRunner struct {
	root  string
	ran   []InPlaceStep
	fail  string
	write map[string]string
}

func (r *scriptedRunner) run(_ context.Context, step InPlaceStep, _ []string, out io.Writer) error {
	r.ran = append(r.ran, step)
	_, _ = fmt.Fprintf(out, "running %s\n", step.Name)
	if step.Name == r.fail {
		_, _ = fmt.Fprintln(out, "E: Unable to locate package nope")
		return errors.New("exit status 100")
	}
	for rel, body := range r.write {
		p := filepath.Join(r.root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			return err
		}
	}

	return nil
}

func newInPlaceTest(
	t *testing.T,
	headDigest string,
) (*InPlaceBuilder, *fakeImagePusher, *scriptedRunner, InPlaceOptions) {
	t.Helper()

	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "usr/bin"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "usr/bin/sh"), []byte("sh"), 0o755))

	pusher := &fakeImagePusher{}
	runner := &scriptedRunner{
		root: root,
		write: map[string]string{
			"usr/bin/jq": "jq-binary",
		},
	}
	builder := NewInPlaceBuilder(&fakeInPlaceRegistry{headDigest: headDigest}, pusher)
	opts := InPlaceOptions{
		Spec: inPlaceSpec(t, &envspec.BakeSpec{
			PackageManager: "apt",
			Packages: []string{
				"jq",
			},
		}),
		Target: envspec.CompileTarget{
			OS:   envspec.PlatformOSLinux,
			Arch: envspec.PlatformArchAMD64,
		},
		RegistryPrefix: inPlaceRegistry,
		RepoName:       "app",
		Push:           true,
		Root:           root,
		ScratchDir:     t.TempDir(),
		RunStep:        runner.run,
	}

	return builder, pusher, runner, opts
}

func TestInPlaceBuildShortCircuitsOnRegistryHit(t *testing.T) {
	t.Parallel()

	builder, pusher, runner, opts := newInPlaceTest(t, inPlaceHitDigest)

	outcome, err := builder.Build(context.Background(), opts)
	require.NoError(t, err)

	assert.Empty(t, runner.ran)
	assert.False(t, pusher.called)
	assert.Equal(t, BuildPhaseSucceeded, outcome.BuildResult.Phase)
	assert.True(t, outcome.BuildResult.CacheStats.RegistryHeadHit)
	assert.True(t, outcome.CacheHit)
	assert.Equal(t, inPlaceRegistry+"/envs/app@"+inPlaceHitDigest, outcome.ResolvedEnv.Image)
	assert.True(t, outcome.ResolvedEnv.Flattened)
}

func TestInPlaceBuildCapturesStepsAndPushesOntoBase(t *testing.T) {
	t.Parallel()

	builder, pusher, runner, opts := newInPlaceTest(t, "")

	outcome, err := builder.Build(context.Background(), opts)
	require.NoError(t, err)

	require.Len(t, runner.ran, 1)
	assert.Equal(t, "install-packages", runner.ran[0].Name)

	require.True(t, pusher.called)
	assert.Equal(t, "registry.example.com/library/ubuntu@"+inPlaceBaseDigest, pusher.req.BaseRef)
	tagPrefix := inPlaceRegistry + "/envs/app:" + BuildKeyTagPrefix
	assert.True(t, strings.HasPrefix(pusher.req.TargetRef, tagPrefix), pusher.req.TargetRef)
	assert.Equal(t, envspec.PlatformArchAMD64, pusher.req.Platform.Architecture)
	assert.Equal(t, "jq-binary", pusher.layer["usr/bin/jq"])
	assert.NotContains(t, pusher.layer, "usr/bin/sh")
	assert.Equal(t, fmt.Sprintf("%d:%d", DefaultRemoteUID, DefaultRemoteGID), pusher.req.User)

	res := outcome.BuildResult
	assert.Equal(t, BuildPhaseSucceeded, res.Phase)
	assert.Equal(t, inPlaceRegistry+"/envs/app@"+inPlacePushDigest, outcome.ResolvedEnv.Image)
	require.Len(t, res.Steps, 1)
	assert.Equal(t, StepStatusCompleted, res.Steps[0].Status)
	assert.Equal(t, 1, res.CacheStats.TotalSteps)
	for _, key := range []string{
		phaseHeadCheck,
		phaseBuildSteps,
		phaseBuildCapture,
		phaseBuildPush,
		phaseTotal,
	} {
		assert.Contains(t, res.PhaseDurations, key)
	}
}

func TestInPlaceBuildReportsFailingStepWithLogTail(t *testing.T) {
	t.Parallel()

	builder, pusher, runner, opts := newInPlaceTest(t, "")
	runner.fail = "install-packages"

	outcome, err := builder.Build(context.Background(), opts)
	require.Error(t, err)

	assert.False(t, pusher.called)
	res := outcome.BuildResult
	assert.Equal(t, BuildPhaseFailed, res.Phase)
	require.NotNil(t, res.FailedStep)
	assert.Equal(t, "install-packages", res.FailedStep.Name)
	assert.Contains(t, res.FailedStep.LogTail, "Unable to locate package nope")
	assert.Contains(t, res.FailedStep.Error, "exit status 100")
	require.Len(t, res.Steps, 1)
	assert.Equal(t, StepStatusFailed, res.Steps[0].Status)
}

func TestInPlaceBuildStreamsStepOutput(t *testing.T) {
	t.Parallel()

	builder, _, _, opts := newInPlaceTest(t, "")
	var logs strings.Builder
	opts.LogWriter = &logs

	_, err := builder.Build(context.Background(), opts)
	require.NoError(t, err)

	assert.Contains(t, logs.String(), "running install-packages")
}
