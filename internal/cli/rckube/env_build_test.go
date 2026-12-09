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

package rckube

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/builder/step"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/registry"
	"github.com/nekomeowww/rc/enva/pkg/report"
)

const (
	testBaseDigest     = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	testPushDigest     = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testSecretID       = "npm-token"
	testSecret         = "s3cr3t-value"
	testStepName       = "hello"
	testStepOutput     = "opt/hello"
	testRegistryPrefix = "registry.example.com/rc"
	testBaseImage      = "registry.example.com/library/ubuntu:24.04"
)

// fakeRegistry misses every lookup, resolves every base, and records the
// layer it is asked to push.
type fakeRegistry struct {
	credentials []bool
	pushed      *registry.PushRequest
	layer       map[string]string
}

func (f *fakeRegistry) Head(context.Context, string) (string, bool, error) {
	return "", false, nil
}

func (f *fakeRegistry) ResolveDigest(context.Context, string) (string, error) {
	return testBaseDigest, nil
}

func (f *fakeRegistry) PullLayer(context.Context, string, types.MediaType) (v1.Layer, error) {
	return nil, errors.New("no features in this test")
}

func (f *fakeRegistry) FetchImageLabels(context.Context, string) (map[string]string, error) {
	return nil, nil
}

func (f *fakeRegistry) AppendAndPush(_ context.Context, req registry.PushRequest) (string, error) {
	f.pushed = &req

	f.layer = map[string]string{}

	layer, err := req.Layer()
	if err != nil {
		return "", err
	}

	defer func() {
		_ = layer.Close()
	}()

	reader := tar.NewReader(layer)

	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return testPushDigest, nil
		}

		if err != nil {
			return "", err
		}

		body, err := io.ReadAll(reader)
		if err != nil {
			return "", err
		}

		f.layer[header.Name] = string(body)
	}
}

// buildPod runs the build stages the way the containers of a build Pod
// do, sharing one config, with a step runner that writes into a fake root.
type buildPod struct {
	t        *testing.T
	config   string
	root     string
	output   string
	termLog  string
	reg      *fakeRegistry
	ran      []step.Step
	failStep string
}

func newBuildPod(t *testing.T) *buildPod {
	t.Helper()

	dir := t.TempDir()
	pod := &buildPod{
		t:       t,
		config:  filepath.Join(dir, "config.json"),
		root:    filepath.Join(dir, "root"),
		output:  filepath.Join(dir, "output"),
		termLog: filepath.Join(dir, "termination-log"),
		reg:     &fakeRegistry{},
	}
	require.NoError(t, os.MkdirAll(pod.root, 0o755))

	secretFile := filepath.Join(dir, "secret")
	require.NoError(t, os.WriteFile(secretFile, []byte(testSecret), 0o600))
	writeTestConfig(t, pod.config, &builder.Config{
		EnvSpec: &envspec.EnvSpec{
			SchemaVersion: envspec.SchemaVersionV1,
			Platform: envspec.PlatformSpec{
				Arch: envspec.ArchAMD64,
			},
			Base: envspec.BaseSpec{
				Image: testBaseImage,
			},
			System: &envspec.SystemSpec{
				Layers: []envspec.SystemLayer{
					{
						Name: testStepName,
						Run:  "echo hello",
						Env: map[string]envspec.EnvValue{
							"NPM_TOKEN": {
								Type:  envspec.EnvValueTypeSecret,
								Value: testSecretID,
							},
						},
					},
				},
			},
		},
		Platform: envspec.PlatformSpec{
			OS:   envspec.OSLinux,
			Arch: envspec.ArchAMD64,
		},
		Root:        pod.root,
		PreparedDir: filepath.Join(dir, "prepared"),
		OutputDir:   pod.output,
		Registry: &builder.RegistryConfig{
			Prefix:   testRegistryPrefix,
			RepoName: "app",
		},
		BuildSecretFiles: map[string]string{
			testSecretID: secretFile,
		},
	})

	return pod
}

func (p *buildPod) runStep(_ context.Context, s step.Step, env []string, out io.Writer) error {
	p.ran = append(p.ran, s)
	assert.Contains(p.t, env, "NPM_TOKEN="+testSecret, "the run stage reads the build secrets")

	_, _ = io.WriteString(out, "step "+s.Name+" output\n")

	if s.Name == p.failStep {
		return errors.New("exit status 2")
	}

	path := filepath.Join(p.root, testStepOutput)

	err := os.MkdirAll(filepath.Dir(path), 0o755)
	if err != nil {
		return err
	}

	return os.WriteFile(path, []byte("installed"), 0o644)
}

// fakeRegistries opens reg for every config and records whether a stage
// asked for the push credentials.
type fakeRegistries struct {
	reg *fakeRegistry
}

func (registries fakeRegistries) Open(*builder.Config) (envRegistry, error) {
	registries.reg.credentials = append(registries.reg.credentials, false)
	return registries.reg, nil
}

func (registries fakeRegistries) OpenToPush(*builder.Config) (envRegistry, error) {
	registries.reg.credentials = append(registries.reg.credentials, true)
	return registries.reg, nil
}

func (p *buildPod) stage(name string, args ...string) error {
	p.t.Helper()

	command := newEnvBuildCommand(fakeRegistries{p.reg}, p.runStep, func() ([]string, error) {
		return nil, nil
	})
	command.SetArgs(append([]string{name, "--config", p.config}, args...))
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	return command.ExecuteContext(context.Background())
}

func (p *buildPod) buildResult() report.BuildResult {
	p.t.Helper()

	data, err := os.ReadFile(p.termLog)
	require.NoError(p.t, err)

	var res report.BuildResult

	require.NoError(p.t, json.Unmarshal(data, &res))

	return res
}

func writeTestConfig(t *testing.T, path string, cfg *builder.Config) {
	t.Helper()

	data, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o600))
}

func TestEnvBuild(t *testing.T) {
	t.Parallel()

	t.Run("captures the steps and pushes them through the three stages", func(t *testing.T) {
		t.Parallel()

		pod := newBuildPod(t)
		require.NoError(t, pod.stage("prepare"))
		require.NoError(t, pod.stage("run"))
		require.NoError(t, pod.stage("publish", "--termination-log", pod.termLog))

		require.Len(t, pod.ran, 1)
		assert.Equal(t, testStepName, pod.ran[0].Name)
		require.NotNil(t, pod.reg.pushed)
		assert.Equal(t, "installed", pod.reg.layer[testStepOutput])
		assert.Equal(t, envspec.OSLinux.String(), pod.reg.pushed.Platform.OS, "an EnvSpec for any OS builds a linux image")
		assert.Equal(t, []bool{true, true}, pod.reg.credentials, "only prepare and publish use the registry, with credentials")

		res := pod.buildResult()
		assert.Equal(t, report.OutcomeSucceeded, res.Outcome)
		assert.Equal(t, "registry.example.com/rc/envs/app@"+testPushDigest, res.ResolvedEnv.Image)
	})

	t.Run("reports a failing step in the termination log", func(t *testing.T) {
		t.Parallel()

		pod := newBuildPod(t)
		pod.failStep = testStepName
		require.NoError(t, pod.stage("prepare"))
		require.NoError(t, pod.stage("run"), "the run stage records the failure for publish")
		require.Error(t, pod.stage("publish", "--termination-log", pod.termLog))

		assert.Nil(t, pod.reg.pushed)
		res := pod.buildResult()
		assert.Equal(t, report.OutcomeFailed, res.Outcome)
		require.NotNil(t, res.FailedStep)
		assert.Equal(t, testStepName, res.FailedStep.Name)
		assert.Contains(t, res.FailedStep.LogTail, "step hello output")
	})

	t.Run("fails publish when the run stage left no run.json on a miss", func(t *testing.T) {
		t.Parallel()

		pod := newBuildPod(t)
		require.NoError(t, pod.stage("prepare"))
		require.Error(t, pod.stage("publish", "--termination-log", pod.termLog))

		assert.Equal(t, report.OutcomeFailed, pod.buildResult().Outcome)
	})

	t.Run("refuses a config without the dirs the stages share", func(t *testing.T) {
		t.Parallel()

		pod := newBuildPod(t)

		var cfg builder.Config

		data, err := os.ReadFile(pod.config)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(data, &cfg))
		cfg.PreparedDir = ""
		writeTestConfig(t, pod.config, &cfg)

		require.ErrorContains(t, pod.stage("prepare"), "preparedDir and outputDir")
	})
}

func TestReadBuilderConfig(t *testing.T) {
	t.Parallel()

	t.Run("rejects an unknown field", func(t *testing.T) {
		t.Parallel()

		path := filepath.Join(t.TempDir(), "config.json")
		require.NoError(t, os.WriteFile(path, []byte(`{"envSpecc":{}}`), 0o600))

		_, err := readBuilderConfig(path)
		require.ErrorContains(t, err, "envSpecc")
	})

	t.Run("rejects an invalid config", func(t *testing.T) {
		t.Parallel()

		path := filepath.Join(t.TempDir(), "config.json")
		require.NoError(t, os.WriteFile(path, []byte(`{"platform":{"os":"plan9"}}`), 0o600))

		_, err := readBuilderConfig(path)
		require.ErrorContains(t, err, "platform.os")
	})
}

func TestRemoteRegistries(t *testing.T) {
	t.Parallel()

	t.Run("refuses push credentials not named config.json", func(t *testing.T) {
		t.Parallel()

		_, err := remoteRegistries{}.OpenToPush(&builder.Config{
			Registry: &builder.RegistryConfig{
				Prefix:              testRegistryPrefix,
				PushCredentialsFile: "/var/run/rc/push/.dockerconfigjson",
			},
		})
		require.ErrorContains(t, err, "config.json")
	})

	t.Run("ignores push credentials when not asked for them", func(t *testing.T) {
		t.Parallel()

		reg, err := remoteRegistries{}.Open(&builder.Config{
			Registry: &builder.RegistryConfig{
				Prefix:              testRegistryPrefix,
				PushCredentialsFile: "/var/run/rc/push/.dockerconfigjson",
			},
		})
		require.NoError(t, err)
		assert.NotNil(t, reg)
	})

	t.Run("reads push credentials from config.json", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		config := filepath.Join(dir, "config.json")
		require.NoError(t, os.WriteFile(config, []byte(`{"auths":{}}`), 0o600))

		reg, err := remoteRegistries{}.OpenToPush(&builder.Config{
			Registry: &builder.RegistryConfig{
				Prefix:              testRegistryPrefix,
				PushCredentialsFile: config,
			},
		})
		require.NoError(t, err)
		assert.NotNil(t, reg)
	})
}
