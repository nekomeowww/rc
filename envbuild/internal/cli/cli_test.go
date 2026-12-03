/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package cli

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nekomeowww/rc/envbuild/pkg/registry"
	"github.com/nekomeowww/rc/envbuild/pkg/report"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/envbuild/pkg/builder"
)

const (
	testEnvRepoFlag   = "--env-repo=registry.example.com/envs/demo"
	testBaseDigest    = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	testPushDigest    = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testHitDigest     = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	testSecretValue   = "super-secret"
	testEnvSpecSecret = `{"schemaVersion":"envspec/v1","platform":{"os":"linux","arch":"amd64"},` +
		`"base":{"image":"registry.example.com/base:latest"},` +
		`"system":{"layers":[{"name":"hello","run":"echo hello","env":{"NPM_TOKEN":{"type":"secret","value":"npm_token"}}}]}}`
)

// fakeEnvBuildRegistry resolves digests, answers HEAD, and records pushes.
type fakeEnvBuildRegistry struct {
	resolveErr error
	headDigest string
	// overlayMiss makes HEAD of overlay tags miss while the environment hits.
	overlayMiss bool
	pushed      *registry.PushRequest
	layer       map[string]string
	// raw is every byte the pusher was asked to push, tar or not: the real
	// pusher does not check that a layer is a tar.
	raw []byte
}

func (f *fakeEnvBuildRegistry) Head(_ context.Context, ref string) (string, bool, error) {
	if f.overlayMiss && strings.Contains(ref, "/setups/") {
		return "", false, nil
	}

	return f.headDigest, f.headDigest != "", nil
}

func (f *fakeEnvBuildRegistry) ResolveDigest(context.Context, string) (string, error) {
	if f.resolveErr != nil {
		return "", f.resolveErr
	}

	return testBaseDigest, nil
}

func (f *fakeEnvBuildRegistry) ImageLabels(context.Context, string) (map[string]string, error) {
	return nil, nil
}

func (f *fakeEnvBuildRegistry) PullFeatureBlob(context.Context, string) (string, []byte, error) {
	return "", nil, errors.New("no features in this test")
}

func (f *fakeEnvBuildRegistry) AppendAndPush(_ context.Context, req registry.PushRequest) (string, error) {
	f.pushed = &req
	f.layer = map[string]string{}
	rc, err := req.Layer()
	if err != nil {
		return "", err
	}
	raw, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		return "", err
	}
	f.raw = append(f.raw, raw...)
	tr := tar.NewReader(bytes.NewReader(raw))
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

	return testPushDigest, nil
}

// envBuildPod runs the three stages the way the build Pod's containers do,
// sharing one work dir, with a step runner that writes into a fake root.
type envBuildPod struct {
	t        *testing.T
	dir      string
	workDir  string
	root     string
	specPath string
	termLog  string
	secrets  string
	tools    string
	reg      *fakeEnvBuildRegistry
	ran      []builder.Step
	stepEnvs [][]string
	failStep string
}

func newEnvBuildPod(t *testing.T) *envBuildPod {
	t.Helper()

	return newEnvBuildPodWithSpec(t, testEnvSpecSecret)
}

func newEnvBuildPodWithSpec(t *testing.T, spec string) *envBuildPod {
	t.Helper()

	dir := t.TempDir()
	pod := &envBuildPod{
		t:        t,
		dir:      dir,
		workDir:  filepath.Join(dir, "work"),
		root:     filepath.Join(dir, "root"),
		specPath: filepath.Join(dir, "envspec.json"),
		termLog:  filepath.Join(dir, "termination-log"),
		secrets:  filepath.Join(dir, "secrets"),
		reg:      &fakeEnvBuildRegistry{},
	}
	require.NoError(t, os.MkdirAll(pod.workDir, 0o777))
	require.NoError(t, os.MkdirAll(filepath.Join(pod.root, "usr/bin"), 0o755))
	require.NoError(t, os.MkdirAll(pod.secrets, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(pod.secrets, "npm_token"), []byte(testSecretValue), 0o600))
	require.NoError(t, os.WriteFile(pod.specPath, []byte(spec), 0o600))
	pod.tools = filepath.Join(dir, "tools")
	require.NoError(t, os.MkdirAll(pod.tools, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(pod.tools, "pixi"), []byte("pixi"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(pod.tools, "ca-certificates.crt"), []byte("ca"), 0o644))

	return pod
}

func (p *envBuildPod) runStep(_ context.Context, step builder.Step, env []string, out io.Writer) error {
	p.ran = append(p.ran, step)
	p.stepEnvs = append(p.stepEnvs, env)
	_, _ = io.WriteString(out, "step "+step.Name+" output\n")
	if step.Name == p.failStep {
		return errors.New("exit status 2")
	}
	if name, ok := strings.CutPrefix(step.Name, "overlay-"); ok {
		activation := filepath.Join(p.workDir, "output", "activation-"+name+".json")
		if err := os.WriteFile(activation, []byte(`{"environment_variables":{}}`), 0o644); err != nil {
			return err
		}
	}
	path := filepath.Join(p.root, "opt", step.Name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	return os.WriteFile(path, []byte("installed"), 0o644)
}

func (p *envBuildPod) stage(args ...string) error {
	p.t.Helper()

	cmd := newEnvBuildCommandWithDeps(envBuildRuntimeDeps{
		newRegistry: func(envBuildFlags) (envBuildRegistry, error) {
			return p.reg, nil
		},
		runStep: p.runStep,
	})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(append(args, "--work-dir="+p.workDir, "--spec-file="+p.specPath))

	return cmd.Execute()
}

// build runs prepare, run, and publish and returns publish's error.
func (p *envBuildPod) build() error {
	p.t.Helper()

	err := p.stage("prepare", testEnvRepoFlag, "--tools-dir="+p.tools)
	require.NoError(p.t, err, "prepare reports failures through the work dir")
	err = p.stage("run", "--root="+p.root, "--skip-mounts=false", "--build-secrets-dir="+p.secrets)
	require.NoError(p.t, err, "run reports failures through the work dir")
	err = p.stage("publish", testEnvRepoFlag, "--termination-log="+p.termLog)

	return err
}

func (p *envBuildPod) result() report.BuildResult {
	p.t.Helper()

	data, err := os.ReadFile(p.termLog)
	require.NoError(p.t, err)
	assert.LessOrEqual(p.t, len(data), report.MaxTerminationLogBytes)
	var res report.BuildResult
	require.NoError(p.t, json.Unmarshal(data, &res))

	return res
}

func TestStages(t *testing.T) {
	t.Parallel()

	t.Run("builds and pushes the captured layer", func(t *testing.T) {
		t.Parallel()

		pod := newEnvBuildPod(t)
		require.NoError(t, pod.build())

		res := pod.result()
		assert.Equal(t, report.BuildPhaseSucceeded, res.Phase)
		require.NotNil(t, res.ResolvedEnv)
		assert.Equal(t, "registry.example.com/envs/demo@"+testPushDigest, res.ResolvedEnv.Image)
		require.Len(t, res.Steps, 1)
		assert.Equal(t, "hello", res.Steps[0].Name)

		require.NotNil(t, pod.reg.pushed)
		assert.Equal(t, "registry.example.com/base@"+testBaseDigest, pod.reg.pushed.BaseRef)
		assert.Equal(t, "installed", pod.reg.layer["opt/hello"])
	})

	t.Run("gives secrets only to steps", func(t *testing.T) {
		t.Parallel()

		pod := newEnvBuildPod(t)
		require.NoError(t, pod.build())

		require.Len(t, pod.stepEnvs, 1)
		assert.Contains(t, pod.stepEnvs[0], "NPM_TOKEN="+testSecretValue)
		for _, kv := range pod.stepEnvs[0] {
			assert.NotContains(t, kv, `"schemaVersion"`, "the EnvSpec must not leak into step environments")
		}

		err := filepath.WalkDir(pod.workDir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			assert.NotContains(t, string(data), testSecretValue, path)

			return nil
		})
		require.NoError(t, err)
		assert.NotContains(t, pod.reg.layer, "secrets/npm_token")
	})

	t.Run("skips steps on a registry hit", func(t *testing.T) {
		t.Parallel()

		pod := newEnvBuildPod(t)
		pod.reg.headDigest = testHitDigest
		require.NoError(t, pod.build())

		assert.Empty(t, pod.ran)
		assert.Nil(t, pod.reg.pushed)
		res := pod.result()
		assert.Equal(t, report.BuildPhaseSucceeded, res.Phase)
		assert.True(t, res.CacheStats.RegistryHeadHit)
		assert.Equal(t, "registry.example.com/envs/demo@"+testHitDigest, res.ResolvedEnv.Image)
	})

	t.Run("builds a missing overlay when the environment is cached", func(t *testing.T) {
		t.Parallel()

		spec := `{"schemaVersion":"envspec/v1","platform":{"os":"linux","arch":"amd64"},` +
			`"base":{"image":"registry.example.com/base:latest"},` +
			`"overlays":[{"name":"py","kind":"pixi","files":{"pixi.toml":"[workspace]\\n"}}]}`
		pod := newEnvBuildPodWithSpec(t, spec)
		pod.reg.headDigest = testHitDigest
		pod.reg.overlayMiss = true
		require.NoError(t, pod.build())

		require.Len(t, pod.ran, 1)
		assert.Equal(t, "overlay-py", pod.ran[0].Name)
		res := pod.result()
		assert.Equal(t, report.BuildPhaseSucceeded, res.Phase)
		assert.False(t, res.CacheStats.RegistryHeadHit)
		assert.Equal(t, "registry.example.com/envs/demo@"+testHitDigest, res.ResolvedEnv.Image)
		require.Len(t, res.ResolvedEnv.Overlays, 1)
		assert.Equal(t, "registry.example.com/setups/py@"+testPushDigest, res.ResolvedEnv.Overlays[0].Image)
	})

	// ROOT CAUSE:
	//
	// The prepare, run, and publish stages shared one writable work dir, so
	// the run stage, which executes user code as root, could rewrite
	// prepare.json and steer where publish pushes.
	//
	// prepare now writes to prepared/, which the run stage gets read-only,
	// and the run stage writes only to output/.
	t.Run("keeps prepared and output apart", func(t *testing.T) {
		t.Parallel()

		// The controller mounts prepared/ read-only into the root run stage, so
		// everything publish trusts must live there and the run stage must only
		// write to output/.
		pod := newEnvBuildPod(t)
		require.NoError(t, pod.build())

		assert.FileExists(t, filepath.Join(pod.workDir, "prepared", "prepare.json"))
		assert.FileExists(t, filepath.Join(pod.workDir, "output", "run.json"))
		assert.FileExists(t, filepath.Join(pod.workDir, "output", "layer.tar"))
		assert.NoFileExists(t, filepath.Join(pod.workDir, "prepared", "run.json"))
		assert.NoFileExists(t, filepath.Join(pod.workDir, "prepared", "layer.tar"))
	})

	// ROOT CAUSE:
	//
	// --lock-mode is a flag of the prepare stage, but pixi overlays install
	// in the run stage, which never saw it.
	// A frozen build ran pixi install --locked.
	//
	// prepare now records the lock mode in prepare.json for the run stage.
	t.Run("passes the frozen lock mode to the overlay build", func(t *testing.T) {
		t.Parallel()

		// lockMode is a prepare flag, but pixi runs in the run stage.
		spec := `{"schemaVersion":"envspec/v1","platform":{"os":"linux","arch":"amd64"},` +
			`"base":{"image":"registry.example.com/base:latest"},` +
			`"overlays":[{"name":"py","kind":"pixi","lockPath":"pixi.lock",` +
			`"files":{"pixi.toml":"[workspace]\\n","pixi.lock":"version: 6\\n"}}]}`
		pod := newEnvBuildPodWithSpec(t, spec)
		require.NoError(t, pod.stage("prepare", testEnvRepoFlag, "--tools-dir="+pod.tools, "--lock-mode=frozen"))
		require.NoError(t, pod.stage("run", "--root="+pod.root, "--skip-mounts=false"))

		require.Len(t, pod.ran, 1)
		assert.Contains(t, pod.ran[0].Script, "install --frozen")
	})
}

func TestPublishStage(t *testing.T) {
	t.Parallel()

	t.Run("reports the failing step", func(t *testing.T) {
		t.Parallel()

		pod := newEnvBuildPod(t)
		pod.failStep = "hello"
		require.Error(t, pod.build())

		assert.Nil(t, pod.reg.pushed)
		res := pod.result()
		assert.Equal(t, report.BuildPhaseFailed, res.Phase)
		require.NotNil(t, res.FailedStep)
		assert.Equal(t, "hello", res.FailedStep.Name)
		assert.Contains(t, res.FailedStep.LogTail, "step hello output")
	})

	t.Run("reports a prepare failure", func(t *testing.T) {
		t.Parallel()

		pod := newEnvBuildPod(t)
		pod.reg.resolveErr = errors.New("registry unauthorized")
		require.Error(t, pod.build())

		assert.Empty(t, pod.ran)
		res := pod.result()
		assert.Equal(t, report.BuildPhaseFailed, res.Phase)
		assert.Contains(t, res.Error, "registry unauthorized")
	})

	t.Run("fails when run never ran", func(t *testing.T) {
		t.Parallel()

		pod := newEnvBuildPod(t)
		err := pod.stage("prepare", testEnvRepoFlag)
		require.NoError(t, err)
		err = pod.stage("publish", testEnvRepoFlag, "--termination-log="+pod.termLog)
		require.Error(t, err)

		assert.Equal(t, report.BuildPhaseFailed, pod.result().Phase)
	})

	// ROOT CAUSE:
	//
	// publish read the layer path from run.json, which the root run stage
	// writes, and followed a symlinked layer.tar.
	// User code could point either at the publish container's registry
	// credential, and publish pushed it as a layer blob.
	//
	// run.json no longer records paths: publish opens fixed file names in
	// output/ through os.Root and accepts only regular files.
	t.Run("does not follow files the root stage controls", func(t *testing.T) {
		t.Parallel()

		// The run stage executes user code as root and can rewrite its own
		// output. A credential the publish container mounts must never become
		// a layer, whatever run.json or the layer file says.
		pod := newEnvBuildPod(t)
		credential := filepath.Join(pod.dir, "docker", "config.json")
		require.NoError(t, os.MkdirAll(filepath.Dir(credential), 0o700))
		require.NoError(t, os.WriteFile(credential, []byte("REGISTRY-CREDENTIAL"), 0o600))

		require.NoError(t, pod.stage("prepare", testEnvRepoFlag, "--tools-dir="+pod.tools))
		require.NoError(t, pod.stage("run", "--root="+pod.root, "--skip-mounts=false", "--build-secrets-dir="+pod.secrets))

		output := filepath.Join(pod.workDir, "output")
		layer := filepath.Join(output, "layer.tar")
		require.NoError(t, os.Remove(layer))
		require.NoError(t, os.Symlink(credential, layer))
		runFile := filepath.Join(output, "run.json")
		raw, err := os.ReadFile(runFile)
		require.NoError(t, err)
		forged := strings.Replace(string(raw), "{", `{"layerPath":"`+credential+`",`, 1)
		require.NoError(t, os.WriteFile(runFile, []byte(forged), 0o644))

		require.Error(t, pod.stage("publish", testEnvRepoFlag, "--termination-log="+pod.termLog))
		assert.NotContains(t, string(pod.reg.raw), "REGISTRY-CREDENTIAL")
		assert.Equal(t, report.BuildPhaseFailed, pod.result().Phase)
	})
}

func TestSplitEnvRepository(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		envRepo    string
		wantPrefix string
		wantRepo   string
	}{
		{
			name:       "cuts at the envs segment",
			envRepo:    "registry.example.com/envs/my-app",
			wantPrefix: "registry.example.com",
			wantRepo:   "my-app",
		},
		{
			name:       "cuts at the last slash without an envs segment",
			envRepo:    "registry.example.com/team/my-app",
			wantPrefix: "registry.example.com/team",
			wantRepo:   "my-app",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			prefix, repo, err := splitEnvRepository(tt.envRepo)
			require.NoError(t, err)
			assert.Equal(t, tt.wantPrefix, prefix)
			assert.Equal(t, tt.wantRepo, repo)
		})
	}
}
