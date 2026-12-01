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
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/moby/buildkit/session"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/pkg/envbuilder"
	"github.com/nekomeowww/rc/pkg/envspec"
)

const (
	testBakeStep     = "bake"
	testEnvRepoFlag  = "--env-repo=registry.example.com/envs/demo"
	testRegistryHost = "registry.example.com"
	testSolveDigest  = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

type fakeEnvBuildRegistry struct {
	digests map[string]string
	heads   map[string]string
}

func (f *fakeEnvBuildRegistry) Head(_ context.Context, ref string) (string, bool, error) {
	if d, ok := f.heads[ref]; ok {
		return d, true, nil
	}
	return "", false, nil
}

func (f *fakeEnvBuildRegistry) ResolveDigest(_ context.Context, ref string) (string, error) {
	if d, ok := f.digests[ref]; ok {
		return d, nil
	}
	return "sha256:1111111111111111111111111111111111111111111111111111111111111111", nil
}

func (f *fakeEnvBuildRegistry) PullFeatureBlob(_ context.Context, _ string) (string, []byte, error) {
	return "", nil, errors.New("unexpected feature pull")
}

type fakeEnvBuildSolver struct {
	digest      string
	solveErr    error
	gotSecrets  map[string][]byte
	gotCacheRef string
}

func (f *fakeEnvBuildSolver) Solve(_ context.Context, req envbuilder.SolveRequest) (*envbuilder.SolveOutcome, error) {
	f.gotSecrets = req.Secrets
	f.gotCacheRef = req.CacheRef
	emitter := envbuilder.NewProgressEmitter(req.ProgressWriter, req.OnProgress)
	emitter.Emit(envbuilder.ProgressEvent{
		Phase:  req.Phase,
		Step:   testBakeStep,
		Status: envbuilder.StepStatusCompleted,
	})
	if f.solveErr != nil {
		return &envbuilder.SolveOutcome{
			FailedStep: &envbuilder.FailedStepDetail{
				Name:  testBakeStep,
				Error: f.solveErr.Error(),
			},
		}, f.solveErr
	}
	return &envbuilder.SolveOutcome{
		Digest: f.digest,
		Steps: []envbuilder.BuildStepSummary{
			{
				Name:       testBakeStep,
				Status:     envbuilder.StepStatusCompleted,
				DurationMs: 250,
			},
		},
		CacheStats: envbuilder.BuildCacheStats{
			TotalSteps: 1,
		},
	}, nil
}

func TestEnvBuildCommandWritesNDJSONAndTerminationLog(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	specPath := filepath.Join(tmpDir, "envspec.json")
	termLogPath := filepath.Join(tmpDir, "termination-log")
	secretsDir := filepath.Join(tmpDir, "secrets")
	require.NoError(t, os.MkdirAll(secretsDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(secretsDir, "npm_token"), []byte("super-secret"), 0o600))

	specJSON := `{"schemaVersion":"envspec/v1","platform":{"os":"linux","arch":"amd64"},"base":{"image":"registry.example.com/base:latest"}}`
	require.NoError(t, os.WriteFile(specPath, []byte(specJSON), 0o600))

	solver := &fakeEnvBuildSolver{
		digest: testSolveDigest,
	}
	reg := &fakeEnvBuildRegistry{}

	cmd := newEnvBuildCommandWithDeps(envBuildRuntimeDeps{
		newBuilder: func(_ context.Context, _ envBuildFlags) (*envbuilder.Builder, []session.Attachable, func(), error) {
			return envbuilder.NewBuilder(reg, solver), nil, func() {}, nil
		},
	})

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{
		testEnvRepoFlag,
		"--spec-file=" + specPath,
		"--build-secrets-dir=" + secretsDir,
		"--termination-log=" + termLogPath,
	})

	require.NoError(t, cmd.Execute())
	assert.Equal(t, []byte("super-secret"), solver.gotSecrets["npm_token"])

	// Verify NDJSON progress was emitted to stdout.
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	require.NotEmpty(t, lines)
	var firstEvent envbuilder.ProgressEvent
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &firstEvent))
	assert.NotEmpty(t, firstEvent.Phase)

	// Verify bounded BuildResult JSON was written to termination log.
	termData, err := os.ReadFile(termLogPath)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(termData), envbuilder.MaxTerminationLogBytes)

	var buildRes envbuilder.BuildResult
	require.NoError(t, json.Unmarshal(termData, &buildRes))
	assert.Equal(t, envbuilder.BuildPhaseSucceeded, buildRes.Phase)
	require.NotNil(t, buildRes.ResolvedEnv)
	assert.Equal(
		t,
		"registry.example.com/envs/demo@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		buildRes.ResolvedEnv.Image,
	)
}

func TestEnvBuildCommandWritesFailureTerminationLog(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	specPath := filepath.Join(tmpDir, "envspec.json")
	termLogPath := filepath.Join(tmpDir, "termination-log")
	require.NoError(t, os.WriteFile(specPath, []byte(`{"schemaVersion":"envspec/v1","platform":{"os":"linux","arch":"amd64"},"base":{"image":"registry.example.com/base:latest"}}`), 0o600))

	solver := &fakeEnvBuildSolver{
		solveErr: errors.New("apt-get exited with status 100"),
	}
	reg := &fakeEnvBuildRegistry{}

	cmd := newEnvBuildCommandWithDeps(envBuildRuntimeDeps{
		newBuilder: func(_ context.Context, _ envBuildFlags) (*envbuilder.Builder, []session.Attachable, func(), error) {
			return envbuilder.NewBuilder(reg, solver), nil, func() {}, nil
		},
	})
	cmd.SetArgs([]string{
		testEnvRepoFlag,
		"--spec-file=" + specPath,
		"--termination-log=" + termLogPath,
	})

	err := cmd.Execute()
	require.Error(t, err)

	termData, readErr := os.ReadFile(termLogPath)
	require.NoError(t, readErr)
	var buildRes envbuilder.BuildResult
	require.NoError(t, json.Unmarshal(termData, &buildRes))
	assert.Equal(t, envbuilder.BuildPhaseFailed, buildRes.Phase)
	assert.Contains(t, buildRes.Error, "apt-get exited with status 100")
}

func TestSplitEnvRepository(t *testing.T) {
	t.Parallel()

	prefix, repo, err := splitEnvRepository("registry.example.com/envs/my-app")
	require.NoError(t, err)
	assert.Equal(t, "registry.example.com", prefix)
	assert.Equal(t, "my-app", repo)

	prefix, repo, err = splitEnvRepository("registry.example.com/team/my-app")
	require.NoError(t, err)
	assert.Equal(t, "registry.example.com/team", prefix)
	assert.Equal(t, "my-app", repo)
}

func TestNewDockerAuthProviderConfigLoadsCredentials(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	encoded := base64.StdEncoding.EncodeToString([]byte("testuser:testpass"))
	configJSON := `{"auths":{"registry.example.com":{"auth":"` + encoded + `"}}}`
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "config.json"), []byte(configJSON), 0o600))

	authCfg, err := newDockerAuthProviderConfig(tmpDir, "", nil)
	require.NoError(t, err)
	require.NotNil(t, authCfg.AuthConfigProvider)

	creds, err := authCfg.AuthConfigProvider(context.Background(), "registry.example.com", nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "testuser", creds.Username)
	assert.Equal(t, "testpass", creds.Password)
}

func TestNewDockerAuthProviderConfigTrustsRegistryCAForHosts(t *testing.T) {
	t.Parallel()

	caFile := filepath.Join(t.TempDir(), "ca.crt")
	require.NoError(t, os.WriteFile(caFile, []byte("unused by this assertion"), 0o600))

	authCfg, err := newDockerAuthProviderConfig(
		t.TempDir(),
		caFile,
		[]string{
			testRegistryHost,
			"mirror.example.com:5000",
		},
	)
	require.NoError(t, err)

	require.Len(t, authCfg.TLSConfigs, 2)
	for _, host := range []string{testRegistryHost, "mirror.example.com:5000"} {
		require.Contains(t, authCfg.TLSConfigs, host)
		assert.Equal(t, []string{caFile}, authCfg.TLSConfigs[host].RootCAs)
	}
}

func TestNewDockerAuthProviderConfigWithoutRegistryCAHasNoTLSConfigs(t *testing.T) {
	t.Parallel()

	authCfg, err := newDockerAuthProviderConfig(t.TempDir(), "", []string{testRegistryHost})
	require.NoError(t, err)
	assert.Empty(t, authCfg.TLSConfigs)
}

func TestRegistryHostsForBuildCoversOutputsAndBaseImage(t *testing.T) {
	t.Parallel()

	spec, err := envspec.ParseJSON([]byte(`{"schemaVersion":"envspec/v1","platform":{"os":"linux","arch":"amd64"},"base":{"image":"base.example.com:8443/rc/runner:latest"}}`))
	require.NoError(t, err)

	hosts := registryHostsForBuild(envBuildFlags{
		envRepo:   "registry.example.com/envs/demo",
		setupRepo: "registry.example.com/setups",
		cacheRepo: "cache.example.com/cache/demo",
	}, spec)

	assert.Equal(t, []string{
		"base.example.com:8443",
		"cache.example.com",
		testRegistryHost,
	}, hosts)
}

func TestEnvBuildCommandPassesRegistryCAAndHostsToBuilder(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	specPath := filepath.Join(tmpDir, "envspec.json")
	specJSON := `{"schemaVersion":"envspec/v1","platform":{"os":"linux","arch":"amd64"},"base":{"image":"base.example.com/rc/runner:latest"}}`
	require.NoError(t, os.WriteFile(specPath, []byte(specJSON), 0o600))

	var got envBuildFlags
	cmd := newEnvBuildCommandWithDeps(envBuildRuntimeDeps{
		newBuilder: func(_ context.Context, flags envBuildFlags) (*envbuilder.Builder, []session.Attachable, func(), error) {
			got = flags
			return envbuilder.NewBuilder(&fakeEnvBuildRegistry{}, &fakeEnvBuildSolver{
				digest: testSolveDigest,
			}), nil, func() {}, nil
		},
	})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{
		testEnvRepoFlag,
		"--spec-file=" + specPath,
		"--termination-log=" + filepath.Join(tmpDir, "termination-log"),
		"--registry-ca-file=/var/run/rc/registry-ca/ca.crt",
	})

	require.NoError(t, cmd.Execute())
	assert.Equal(t, "/var/run/rc/registry-ca/ca.crt", got.registryCAFile)
	assert.Equal(t, []string{
		"base.example.com",
		testRegistryHost,
	}, got.registryHosts)
}

func TestEnvBuildCommandScopesCachesWithCacheScope(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	specPath := filepath.Join(tmpDir, "envspec.json")
	specJSON := `{"schemaVersion":"envspec/v1","platform":{"os":"linux","arch":"amd64"},"base":{"image":"registry.example.com/base:latest"},"bake":{"packageManager":"apt","packages":["jq"]}}`
	require.NoError(t, os.WriteFile(specPath, []byte(specJSON), 0o600))

	solver := &fakeEnvBuildSolver{
		digest: testSolveDigest,
	}
	cmd := newEnvBuildCommandWithDeps(envBuildRuntimeDeps{
		newBuilder: func(_ context.Context, _ envBuildFlags) (*envbuilder.Builder, []session.Attachable, func(), error) {
			return envbuilder.NewBuilder(&fakeEnvBuildRegistry{}, solver), nil, func() {}, nil
		},
	})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{
		testEnvRepoFlag,
		"--spec-file=" + specPath,
		"--termination-log=" + filepath.Join(tmpDir, "termination-log"),
		"--cache-scope=namespace/team-a",
	})

	require.NoError(t, cmd.Execute())
	assert.True(
		t,
		strings.HasSuffix(solver.gotCacheRef, ":scope-"+envbuilder.CacheScopeKey("namespace/team-a")),
		solver.gotCacheRef,
	)
}
