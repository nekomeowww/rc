package builder

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/nekomeowww/rc/enva/pkg/builder/step"
	"github.com/nekomeowww/rc/enva/pkg/devcontainer"
	"github.com/nekomeowww/rc/enva/pkg/feature"
	"github.com/nekomeowww/rc/enva/pkg/registry"
	"github.com/nekomeowww/rc/enva/pkg/report"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/encoding/tar"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

const (
	inPlaceBaseDigest   = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	inPlaceHitDigest    = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	inPlacePushDigest   = "sha256:3333333333333333333333333333333333333333333333333333333333333333"
	inPlaceBaseImage    = "registry.example.com/library/ubuntu:24.04"
	inPlaceRegistry     = "registry.example.com/rc"
	inPlaceFeatureRef   = "ghcr.io/devcontainers/features/node:1"
	inPlaceFeatureID    = "node"
	inPlaceSecretID     = "npm-token"
	inPlaceSecretValue  = "s3cr3t-value"
	stepInstallPackages = "install-packages"
	testJQBinary        = "jq-binary"
	testJQPath          = "usr/bin/jq"
	testArchARM64       = "arm64"
)

func inPlaceSpec(t *testing.T, system *envspec.SystemSpec) *envspec.EnvSpec {
	t.Helper()

	spec := &envspec.EnvSpec{
		SchemaVersion: envspec.SchemaVersionV1,
		Platform: envspec.PlatformSpec{
			OS:   envspec.OSLinux,
			Arch: envspec.ArchAMD64,
		},
		Base: envspec.BaseSpec{
			Image: inPlaceBaseImage,
		},
		System: system,
	}
	require.NoError(t, spec.Validate())

	return spec
}

func preparedNodeFeature(dir string) feature.Prepared {
	return feature.Prepared{
		Feature: devcontainer.Feature{
			Ref: inPlaceFeatureRef,
			Metadata: &devcontainer.FeatureMetadata{
				ID: inPlaceFeatureID,
				ContainerEnv: map[string]string{
					"NODE_HOME": "/usr/local/node",
				},
			},
		},
		Dir: dir,
	}
}

func stepNames(steps []step.Step) []string {
	names := make([]string, 0, len(steps))
	for _, s := range steps {
		names = append(names, s.Name)
	}

	return names
}

func TestNewSystemPlan(t *testing.T) {
	t.Parallel()

	t.Run("orders packages, features, and runs", func(t *testing.T) {
		t.Parallel()

		spec := inPlaceSpec(t, &envspec.SystemSpec{
			PackageManager: "apt",
			Packages: []string{
				"jq",
			},
			Layers: []envspec.SystemLayer{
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

		plan, err := NewSystemPlan(spec, []feature.Prepared{preparedNodeFeature("/scratch/features/node")}, nil)
		require.NoError(t, err)

		assert.Equal(t, []string{
			stepInstallPackages,
			"install-feature-node",
			"hello",
			"system-run-2",
		}, stepNames(plan.Steps))
		assert.Contains(t, plan.Steps[0].Script, "apt-get install -y --no-install-recommends jq")
		assert.Contains(t, plan.Steps[1].Script, "/scratch/features/node")
		assert.Contains(t, plan.Steps[1].Script, "./install.sh")
		assert.Equal(t, envspec.RuntimeUser, plan.Steps[1].Env["_REMOTE_USER"])
		assert.Equal(t, "echo hello > /opt/hello", plan.Steps[2].Script)
	})

	t.Run("carries feature containerEnv to later steps and the image", func(t *testing.T) {
		t.Parallel()

		spec := inPlaceSpec(t, &envspec.SystemSpec{
			Layers: []envspec.SystemLayer{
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

		plan, err := NewSystemPlan(spec, []feature.Prepared{preparedNodeFeature("/scratch/node")}, nil)
		require.NoError(t, err)

		assert.Equal(t, "/usr/local/node", plan.Steps[1].Env["NODE_HOME"])
		assert.Equal(t, "/usr/local/node", plan.ImageEnv["NODE_HOME"])
	})

	t.Run("passes secrets only through step env", func(t *testing.T) {
		t.Parallel()

		spec := inPlaceSpec(t, &envspec.SystemSpec{
			Layers: []envspec.SystemLayer{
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

		plan, err := NewSystemPlan(spec, nil, map[string][]byte{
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
	})

	t.Run("rejects a missing secret", func(t *testing.T) {
		t.Parallel()

		spec := inPlaceSpec(t, &envspec.SystemSpec{
			Layers: []envspec.SystemLayer{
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

		_, err := NewSystemPlan(spec, nil, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), `"absent"`)
	})

	// ROOT CAUSE:
	//
	// A layer that named neither a feature nor a run script was skipped
	// without a word, so a spec that skipped validation lost a step.
	//
	// The plan now switches on the layer kind and fails on any other.
	t.Run("rejects a layer that names neither a feature nor a run script", func(t *testing.T) {
		t.Parallel()

		spec := &envspec.EnvSpec{
			System: &envspec.SystemSpec{
				Layers: []envspec.SystemLayer{
					{
						Name: "empty",
						Run:  " ",
					},
				},
			},
		}

		_, err := NewSystemPlan(spec, nil, nil)
		require.ErrorContains(t, err, "system.layers[0]: names neither a feature nor a run script")
	})

	// ROOT CAUSE:
	//
	// Features install in dependency order at the feature slots of the layer
	// list, but the plan gave each slot's layer env to whichever feature
	// landed there. When a feature declared first installed after another,
	// the two swapped env.
	//
	// The env now follows the feature that declared it.
	t.Run("keeps layer env with its feature when features are reordered", func(t *testing.T) {
		t.Parallel()

		const (
			refA = "registry.example.com/features/a:1"
			refB = "registry.example.com/features/b:1"
		)

		spec := inPlaceSpec(t, &envspec.SystemSpec{
			Layers: []envspec.SystemLayer{
				{
					Feature: &envspec.DevContainerFeature{
						Ref: refA,
					},
					Env: map[string]envspec.EnvValue{
						"WHO": {
							Type:  envspec.EnvValueTypeLiteral,
							Value: "a",
						},
					},
				},
				{
					Feature: &envspec.DevContainerFeature{
						Ref: refB,
					},
					Env: map[string]envspec.EnvValue{
						"WHO": {
							Type:  envspec.EnvValueTypeLiteral,
							Value: "b",
						},
					},
				},
			},
		})
		// a installsAfter b, so feature.Fetch returns b first.
		prepared := []feature.Prepared{
			{
				Feature: devcontainer.Feature{
					Ref: refB,
					Metadata: &devcontainer.FeatureMetadata{
						ID: "b",
					},
				},
				Dir: "/scratch/b",
			},
			{
				Feature: devcontainer.Feature{
					Ref: refA,
					Metadata: &devcontainer.FeatureMetadata{
						ID: "a",
					},
				},
				Dir: "/scratch/a",
			},
		}

		plan, err := NewSystemPlan(spec, prepared, nil)
		require.NoError(t, err)

		require.Len(t, plan.Steps, 2)
		assert.Equal(t, "install-feature-b", plan.Steps[0].Name, "dependencies install first")
		assert.Equal(t, "b", plan.Steps[0].Env["WHO"])
		assert.Equal(t, "install-feature-a", plan.Steps[1].Name)
		assert.Equal(t, "a", plan.Steps[1].Env["WHO"])
	})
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

func (f *fakeInPlaceRegistry) FetchImageLabels(context.Context, string) (map[string]string, error) {
	return nil, nil
}

func (f *fakeInPlaceRegistry) PullLayer(context.Context, string, types.MediaType) (v1.Layer, error) {
	return nil, errors.New("no features in this test")
}

// fakeImagePusher records the pushed layer instead of pushing.
type fakeImagePusher struct {
	req    registry.PushRequest
	layer  map[string]string
	called bool
}

func (f *fakeImagePusher) AppendAndPush(_ context.Context, req registry.PushRequest) (string, error) {
	f.called = true
	f.req = req

	rc, err := req.Layer()
	if err != nil {
		return "", err
	}

	defer func() {
		_ = rc.Close()
	}()

	f.layer, err = tar.ReadEntries(rc)
	if err != nil {
		return "", err
	}

	return inPlacePushDigest, nil
}

// scriptedRunner runs steps by writing into the build root instead of a shell.
type scriptedRunner struct {
	root  string
	ran   []step.Step
	fail  string
	write map[string]string
}

func (r *scriptedRunner) run(_ context.Context, s step.Step, _ []string, out io.Writer) error {
	r.ran = append(r.ran, s)

	_, _ = fmt.Fprintf(out, "running %s\n", s.Name)

	if s.Name == r.fail {
		_, _ = fmt.Fprintln(out, "E: Unable to locate package nope")
		return errors.New("exit status 100")
	}

	for rel, body := range r.write {
		p := filepath.Join(r.root, rel)

		err := os.MkdirAll(filepath.Dir(p), 0o755)
		if err != nil {
			return err
		}

		err = os.WriteFile(p, []byte(body), 0o644)
		if err != nil {
			return err
		}
	}

	return nil
}

func newInPlaceTest(
	t *testing.T,
	headDigest string,
) (*Builder, *fakeImagePusher, *scriptedRunner, Options) {
	t.Helper()

	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "usr/bin"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "usr/bin/sh"), []byte("sh"), 0o755))

	pusher := &fakeImagePusher{}
	runner := &scriptedRunner{
		root: root,
		write: map[string]string{
			testJQPath: testJQBinary,
		},
	}
	builder, err := New(&fakeInPlaceRegistry{headDigest: headDigest}, pusher)
	require.NoError(t, err)
	opts := Options{
		Spec: inPlaceSpec(t, &envspec.SystemSpec{
			PackageManager: "apt",
			Packages: []string{
				"jq",
			},
		}),
		RegistryPrefix: inPlaceRegistry,
		RepoName:       "app",
		Root:           root,
		PreparedDir:    t.TempDir(),
		OutputDir:      t.TempDir(),
		RunStep:        runner.run,
	}

	return builder, pusher, runner, opts
}

func TestBuild(t *testing.T) {
	t.Parallel()

	t.Run("short-circuits on a registry hit", func(t *testing.T) {
		t.Parallel()

		builder, pusher, runner, opts := newInPlaceTest(t, inPlaceHitDigest)

		outcome, err := builder.Build(context.Background(), opts)
		require.NoError(t, err)

		assert.Empty(t, runner.ran)
		assert.False(t, pusher.called)
		assert.Equal(t, report.OutcomeSucceeded, outcome.BuildResult.Outcome)
		assert.True(t, outcome.BuildResult.CacheStats.RegistryHeadHit)
		assert.True(t, outcome.CacheHit)
		assert.Equal(t, inPlaceRegistry+"/envs/app@"+inPlaceHitDigest, outcome.ResolvedEnv.Image)
	})

	t.Run("captures steps and pushes them onto the base", func(t *testing.T) {
		t.Parallel()

		builder, pusher, runner, opts := newInPlaceTest(t, "")

		outcome, err := builder.Build(context.Background(), opts)
		require.NoError(t, err)

		require.Len(t, runner.ran, 1)
		assert.Equal(t, stepInstallPackages, runner.ran[0].Name)

		require.True(t, pusher.called)
		assert.Equal(t, "registry.example.com/library/ubuntu@"+inPlaceBaseDigest, pusher.req.BaseRef)

		tagPrefix := inPlaceRegistry + "/envs/app:" + BuildKeyTagPrefix
		assert.True(t, strings.HasPrefix(pusher.req.TargetRef, tagPrefix), pusher.req.TargetRef)
		assert.Equal(t, envspec.ArchAMD64.String(), pusher.req.Platform.Architecture)
		assert.Equal(t, testJQBinary, pusher.layer[testJQPath])
		assert.NotContains(t, pusher.layer, "usr/bin/sh")
		assert.Equal(t, fmt.Sprintf("%d:%d", envspec.RuntimeUID, envspec.RuntimeGID), pusher.req.User)

		res := outcome.BuildResult
		assert.Equal(t, report.OutcomeSucceeded, res.Outcome)
		assert.Equal(t, inPlaceRegistry+"/envs/app@"+inPlacePushDigest, outcome.ResolvedEnv.Image)
		require.Len(t, res.Steps, 1)
		assert.Equal(t, report.StepStatusCompleted, res.Steps[0].Status)
		assert.Equal(t, 1, res.CacheStats.TotalSteps)

		for _, key := range []report.Phase{
			report.PhaseHeadCheck,
			report.PhaseBuildSteps,
			report.PhaseBuildCapture,
			report.PhaseBuildPush,
			report.PhaseTotal,
		} {
			assert.Contains(t, res.PhaseDurations, key)
		}
	})

	t.Run("pushes a linux image for an EnvSpec for any OS", func(t *testing.T) {
		t.Parallel()

		builder, pusher, _, opts := newInPlaceTest(t, "")
		opts.Spec.Platform.OS = ""

		_, err := builder.Build(context.Background(), opts)
		require.NoError(t, err)

		require.True(t, pusher.called)
		assert.Equal(t, envspec.OSLinux.String(), pusher.req.Platform.OS)
	})

	t.Run("reports the failing step with its log tail", func(t *testing.T) {
		t.Parallel()

		builder, pusher, runner, opts := newInPlaceTest(t, "")
		runner.fail = stepInstallPackages

		outcome, err := builder.Build(context.Background(), opts)
		require.Error(t, err)

		assert.False(t, pusher.called)

		res := outcome.BuildResult
		assert.Equal(t, report.OutcomeFailed, res.Outcome)
		require.NotNil(t, res.FailedStep)
		assert.Equal(t, stepInstallPackages, res.FailedStep.Name)
		assert.Contains(t, res.FailedStep.LogTail, "Unable to locate package nope")
		assert.Contains(t, res.FailedStep.Error, "exit status 100")
		require.Len(t, res.Steps, 1)
		assert.Equal(t, report.StepStatusFailed, res.Steps[0].Status)
	})

	t.Run("streams step output", func(t *testing.T) {
		t.Parallel()

		builder, _, _, opts := newInPlaceTest(t, "")

		var logs strings.Builder

		opts.LogWriter = &logs

		_, err := builder.Build(context.Background(), opts)
		require.NoError(t, err)

		assert.Contains(t, logs.String(), "running install-packages")
	})

	// ROOT CAUSE:
	//
	// Step output went unfiltered to the build container's log and, for a
	// failing step, its last 2 KiB to the WorkspaceSetupJob status.
	// A secret a step printed was readable there.
	//
	// A line-buffered writer now replaces every secret value (each line of a
	// multi-line one) with *** before either sees it.
	t.Run("redacts secrets from step output", func(t *testing.T) {
		t.Parallel()

		// The failing step's log tail lands in the WorkspaceSetupJob status,
		// which more people can read than the Secret.
		builder, _, _, opts := newInPlaceTest(t, "")
		opts.Spec.System = &envspec.SystemSpec{
			Layers: []envspec.SystemLayer{
				{
					Name: "login",
					Run:  "npm login",
					Env: map[string]envspec.EnvValue{
						"NPM_TOKEN": {
							Type:  envspec.EnvValueTypeSecret,
							Value: inPlaceSecretID,
						},
					},
				},
			},
		}
		opts.Secrets = map[string][]byte{
			inPlaceSecretID: []byte(inPlaceSecretValue),
		}

		var logs strings.Builder

		opts.LogWriter = &logs
		opts.RunStep = func(_ context.Context, _ step.Step, _ []string, out io.Writer) error {
			_, _ = fmt.Fprintf(out, "npm ERR! auth failed for token %s\n", inPlaceSecretValue)
			return fmt.Errorf("exit status 1: token %s", inPlaceSecretValue)
		}

		outcome, err := builder.Build(t.Context(), opts)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), inPlaceSecretValue)

		require.NotNil(t, outcome.BuildResult.FailedStep)
		assert.NotContains(t, outcome.BuildResult.FailedStep.Error, inPlaceSecretValue)
		assert.NotContains(t, outcome.BuildResult.FailedStep.LogTail, inPlaceSecretValue)
		assert.Contains(t, outcome.BuildResult.FailedStep.LogTail, "auth failed for token")
		assert.NotContains(t, logs.String(), inPlaceSecretValue)
	})

	// ROOT CAUSE:
	//
	// The build result carried ResolvedEnv.Runtime, which the controller
	// never reads, in the 4 KiB termination log that also has to carry the
	// overlays.
	//
	// publish now leaves Runtime out of the result, alongside failing builds
	// whose overlays do not fit the termination log.
	t.Run("leaves runtime out of the result", func(t *testing.T) {
		t.Parallel()

		// The controller never reads ResolvedEnv.Runtime, and the termination
		// log has 4 KiB for everything it does read.
		builder, _, _, opts := newInPlaceTest(t, "")
		opts.Spec.Runtime.Workdir = "/workspace/app"
		outcome, err := builder.Build(t.Context(), opts)
		require.NoError(t, err)

		assert.Equal(t, envspec.RuntimeSpec{}, outcome.ResolvedEnv.Runtime)
	})
}
