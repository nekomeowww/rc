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

package workspaces

import (
	"context"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/report"
	"github.com/nekomeowww/rc/enva/pkg/toolchains"
)

func TestPlacePrefixEnvSpec(t *testing.T) {
	t.Parallel()

	prefix := envspec.DefaultOverlayMountRoot + "/py"
	spec := func(mountPaths ...string) *envspec.EnvSpec {
		spec := new(envspec.EnvSpec)
		for index, mountPath := range mountPaths {
			spec.Overlays = append(spec.Overlays, envspec.OverlayRef{
				Name:      []string{"proj", "web"}[index],
				MountPath: mountPath,
			})
		}

		return spec
	}

	tests := []struct {
		name       string
		spec       *envspec.EnvSpec
		mountPaths []string
		err        string
	}{
		{
			name: "overlays without mountPath get subdirectories",
			spec: spec(
				"",
				"",
			),
			mountPaths: []string{
				prefix + "/proj",
				prefix + "/web",
			},
		},
		{
			name:       "the environment's own directory",
			spec:       spec(prefix),
			mountPaths: []string{prefix},
		},
		{
			name:       "inside the environment's directory",
			spec:       spec(prefix + "/proj/"),
			mountPaths: []string{prefix + "/proj/"},
		},
		{
			name: "a sibling that shares the prefix",
			spec: spec("/opt/rc/envs/python"),
			err:  "overlay proj is mounted at /opt/rc/envs/python, outside /opt/rc/envs/py",
		},
		{
			name: "a path that leaves the directory",
			spec: spec(prefix + "/../node"),
			err:  "overlay proj is mounted at /opt/rc/envs/node, outside /opt/rc/envs/py",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			original := tt.spec.Overlays[0].MountPath

			placed, err := placePrefixEnvSpec("py", tt.spec)

			assert.Equal(t, original, tt.spec.Overlays[0].MountPath, "the input is not changed")

			if tt.err != "" {
				require.ErrorContains(t, err, tt.err)
				return
			}

			require.NoError(t, err)

			for index, mountPath := range tt.mountPaths {
				assert.Equal(t, mountPath, placed.Overlays[index].MountPath)
			}
		})
	}
}

// TestCheckEnvSpecAcceptsDetectedEnvSpecs builds EnvSpecs the way a
// repository's detection does, from realistic project files, and expects rc
// to build them as they are in a Prefix environment.
func TestCheckEnvSpecAcceptsDetectedEnvSpecs(t *testing.T) {
	t.Parallel()

	repositories := map[string]fstest.MapFS{
		"mise": {
			"mise.toml": {Data: []byte("[tools]\nnode = \"22\"\n\"npm:pnpm\" = \"9.15.0\"\npython = \"3.12\"\n")},
		},
		"pixi": {
			"pixi.toml": {Data: []byte("[workspace]\nname = \"app\"\nchannels = [\"conda-forge\"]\nplatforms = [\"linux-64\"]\n\n[dependencies]\npython = \"3.12.*\"\n")},
			"pixi.lock": {Data: []byte("version: 6\nenvironments: {}\npackages: []\n")},
		},
		"proto and node": {
			".prototools":  {Data: []byte("node = \"22.11.0\"\npnpm = \"9.15.0\"\n")},
			"package.json": {Data: []byte("{\"name\": \"web\", \"engines\": {\"node\": \">=22\"}, \"packageManager\": \"pnpm@9.15.0\"}\n")},
		},
		"tool-versions": {
			".tool-versions": {Data: []byte("nodejs 22.11.0\npython 3.12.7\n")},
		},
	}
	environment := &workspacesv1alpha1.WorkspaceEnvironment{
		ObjectMeta: metav1.ObjectMeta{Name: "env-app"},
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			Scope: workspacesv1alpha1.EnvironmentScopePrefix,
		},
	}

	for name, files := range repositories {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			results, err := toolchains.Detect(context.Background(), files)
			require.NoError(t, err)
			require.NotEmpty(t, results)
			spec, err := envspec.NewFromDetection(results)
			require.NoError(t, err)

			reason, message := checkEnvSpec(environment, spec)
			assert.Empty(t, reason, message)

			placed, err := placePrefixEnvSpec(environment.Name, spec)
			require.NoError(t, err)
			require.NoError(t, placed.Validate())
		})
	}
}

// testFailedBuildStep is a step that failed a build.
const testFailedBuildStep = "tools"

func TestEnvironmentBuildResultTransient(t *testing.T) {
	t.Parallel()

	failed := func(log string) environmentBuildResult {
		return environmentBuildResult{apply: &report.ApplyResult{FailedStep: &report.FailedStep{Name: testFailedBuildStep, LogTail: log}}}
	}

	assert.True(t, failed("curl: (56) GnuTLS recv error (-110): The TLS connection was non-properly terminated.").transient())
	assert.True(t, failed("Failed to download primary link https://example.com/sdk.tar.gz").transient())
	assert.True(t, failed("dial tcp: lookup example.com: Temporary failure in name resolution").transient())
	assert.True(t, environmentBuildResult{unreadable: "the apply container exited with code 1: read: connection reset by peer"}.transient())
	assert.False(t, failed("mise ERROR xcodegen is not available on linux").transient())
	assert.False(t, failed("error: no matching package found for jq").transient())
	assert.False(t, environmentBuildResult{}.transient())
}

func TestEnvironmentBuildRetryDelay(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 30*time.Second, environmentBuildRetryDelay(1))
	assert.Equal(t, 2*time.Minute, environmentBuildRetryDelay(2))
}

// TestEnvironmentBuildStepStatusesCoverEveryReportStatus keeps every step
// enva reports in status.build.steps.
func TestEnvironmentBuildStepStatusesCoverEveryReportStatus(t *testing.T) {
	t.Parallel()

	statuses := []report.StepStatus{
		report.StepStatusStarted,
		report.StepStatusRunning,
		report.StepStatusCached,
		report.StepStatusCompleted,
		report.StepStatusFailed,
		report.StepStatusSkipped,
	}

	for _, status := range statuses {
		assert.Contains(t, environmentBuildStepStatuses, status, "report status %s has no API status", status)
	}

	assert.Equal(t, workspacesv1alpha1.EnvironmentBuildStepStatusSkipped, environmentBuildStepStatuses[report.StepStatusSkipped])
}
