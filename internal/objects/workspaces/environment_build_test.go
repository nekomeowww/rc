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
	corev1 "k8s.io/api/core/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/report"
	"github.com/nekomeowww/rc/enva/pkg/toolchains"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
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

			placed, err := PlacePrefixEnvSpec("py", tt.spec)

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
		Name: "env-app",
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

			reason, message := CheckEnvSpec(environment, spec)
			assert.Empty(t, reason, message)

			placed, err := PlacePrefixEnvSpec(environment.Name, spec)
			require.NoError(t, err)
			require.NoError(t, placed.Validate())
		})
	}
}

func TestEnvironmentBuildRetryDelay(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 30*time.Second, EnvironmentBuildRetryDelay(1))
	assert.Equal(t, 2*time.Minute, EnvironmentBuildRetryDelay(2))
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

// ROOT CAUSE:
//
// FallbackToLogsOnError can put arbitrary container output in the termination
// message. The decoder copied it into status and decode errors. Keep the exit
// summary and retry classification without publishing the fallback text.
func TestDecodeEnvironmentBuildResult(t *testing.T) {
	t.Parallel()

	t.Run("does not publish fallback output from either container", func(t *testing.T) {
		t.Parallel()

		pod := new(corev1.Pod)
		pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{
			Name: rcplatform.BuildPublishContainerName,
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
				ExitCode: 1,
				Message:  "connection reset by peer: private-marker",
			}},
		}}
		pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
			Name: rcplatform.BuildApplyContainerName,
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
				ExitCode: 2,
				Message:  `{"error":"private-marker"}`,
			}},
		}}

		result, err := DecodeEnvironmentBuildResult(pod)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "private-marker")
		assert.Nil(t, result.Apply)
		assert.Nil(t, result.Capture)
		assert.Equal(t, "the apply container exited with code 2", result.ErrorMessage())
		assert.True(t, result.Transient(), "a transient publish failure still schedules a retry")
	})

	t.Run("retains structured diagnostics", func(t *testing.T) {
		t.Parallel()

		pod := new(corev1.Pod)
		pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
			Name: rcplatform.BuildApplyContainerName,
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
				ExitCode: 1,
				Message:  `{"activation":{},"error":"download denied for [REDACTED]"}`,
			}},
		}}

		result, err := DecodeEnvironmentBuildResult(pod)
		require.NoError(t, err)
		assert.Equal(t, "download denied for [REDACTED]", result.ErrorMessage())
	})
}

func TestNeedsCapturedSystemImage(t *testing.T) {
	t.Parallel()

	sysSpec := &envspec.EnvSpec{
		System: &envspec.SystemSpec{
			Packages: []string{"curl"},
		},
	}
	layerSpec := &envspec.EnvSpec{
		System: &envspec.SystemSpec{
			Layers: []envspec.SystemLayer{{Name: "layer"}},
		},
	}

	tests := []struct {
		name     string
		env      *workspacesv1alpha1.WorkspaceEnvironment
		revision *workspacesv1alpha1.EnvironmentRevision
		spec     *envspec.EnvSpec
		want     bool
	}{
		{
			name:     "linux home revision with system packages and no captured image",
			env:      &workspacesv1alpha1.WorkspaceEnvironment{},
			revision: &workspacesv1alpha1.EnvironmentRevision{Revision: 1},
			spec:     sysSpec,
			want:     true,
		},
		{
			name:     "linux home revision with system layers and no captured image",
			env:      &workspacesv1alpha1.WorkspaceEnvironment{},
			revision: &workspacesv1alpha1.EnvironmentRevision{Revision: 1},
			spec:     layerSpec,
			want:     true,
		},
		{
			name:     "linux home revision with a captured image",
			env:      &workspacesv1alpha1.WorkspaceEnvironment{},
			revision: &workspacesv1alpha1.EnvironmentRevision{Revision: 1, Image: "example.com/captured@sha256:abc"},
			spec:     sysSpec,
			want:     false,
		},
		{
			name: "prefix environment does not require captured system image",
			env: &workspacesv1alpha1.WorkspaceEnvironment{
				Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
					Scope: workspacesv1alpha1.EnvironmentScopePrefix,
				},
			},
			revision: &workspacesv1alpha1.EnvironmentRevision{Revision: 1},
			spec:     sysSpec,
			want:     false,
		},
		{
			name: "windows home environment does not require captured system image",
			env: &workspacesv1alpha1.WorkspaceEnvironment{
				Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
					OS: corev1.Windows,
				},
			},
			revision: &workspacesv1alpha1.EnvironmentRevision{Revision: 1},
			spec:     sysSpec,
			want:     false,
		},
		{
			name:     "nil spec changes no system files",
			env:      &workspacesv1alpha1.WorkspaceEnvironment{},
			revision: nil,
			spec:     nil,
			want:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, NeedsCapturedSystemImage(tt.env, tt.revision, tt.spec))
		})
	}
}

func TestResolvePrefixMaterialization(t *testing.T) {
	t.Parallel()

	const (
		prefixClaimName = "ws-env-py"
		prefixImageV3   = "registry.example.com/envs/py:3"
	)

	envSpecRef := &workspacesv1alpha1.LocalReference{Name: "py-rev-1"}

	tests := []struct {
		name       string
		pinned     workspacesv1alpha1.PinnedEnvironment
		revision   workspacesv1alpha1.EnvironmentRevision
		os         corev1.OSName
		claimName  string
		wantReason string
		wantPinned workspacesv1alpha1.PinnedEnvironment
	}{
		{
			name: "prefers Clone when revision has a volume claim",
			pinned: workspacesv1alpha1.PinnedEnvironment{
				Name:     "py",
				Revision: 2,
			},
			revision: workspacesv1alpha1.EnvironmentRevision{
				Revision:        2,
				VolumeClaimName: "py-rev-2",
				Image:           "registry.example.com/envs/py:2",
				EnvSpecRef:      envSpecRef,
			},
			os:        corev1.Linux,
			claimName: prefixClaimName,
			wantPinned: workspacesv1alpha1.PinnedEnvironment{
				Name:            "py",
				Revision:        2,
				Materialization: workspacesv1alpha1.EnvironmentMaterializationClone,
				VolumeClaimName: prefixClaimName,
			},
		},
		{
			name: "selects Image on Linux when only image and EnvSpec exist",
			pinned: workspacesv1alpha1.PinnedEnvironment{
				Name:     "py",
				Revision: 3,
			},
			revision: workspacesv1alpha1.EnvironmentRevision{
				Revision:   3,
				Image:      prefixImageV3,
				EnvSpecRef: envSpecRef,
			},
			os:        corev1.Linux,
			claimName: prefixClaimName,
			wantPinned: workspacesv1alpha1.PinnedEnvironment{
				Name:            "py",
				Revision:        3,
				Materialization: workspacesv1alpha1.EnvironmentMaterializationImage,
				Image:           prefixImageV3,
			},
		},
		{
			name: "falls back to Replay on Windows even when image is set",
			pinned: workspacesv1alpha1.PinnedEnvironment{
				Name:     "py",
				Revision: 3,
			},
			revision: workspacesv1alpha1.EnvironmentRevision{
				Revision:   3,
				Image:      prefixImageV3,
				EnvSpecRef: envSpecRef,
			},
			os:        corev1.Windows,
			claimName: prefixClaimName,
			wantPinned: workspacesv1alpha1.PinnedEnvironment{
				Name:            "py",
				Revision:        3,
				Materialization: workspacesv1alpha1.EnvironmentMaterializationReplay,
				VolumeClaimName: prefixClaimName,
			},
		},
		{
			name: "keeps already-pinned materialization unchanged",
			pinned: workspacesv1alpha1.PinnedEnvironment{
				Name:            "py",
				Revision:        2,
				Materialization: workspacesv1alpha1.EnvironmentMaterializationReplay,
				VolumeClaimName: "existing-claim",
			},
			revision: workspacesv1alpha1.EnvironmentRevision{
				Revision:        2,
				VolumeClaimName: "py-rev-2",
			},
			os:        corev1.Linux,
			claimName: prefixClaimName,
			wantPinned: workspacesv1alpha1.PinnedEnvironment{
				Name:            "py",
				Revision:        2,
				Materialization: workspacesv1alpha1.EnvironmentMaterializationReplay,
				VolumeClaimName: "existing-claim",
			},
		},
		{
			name: "rejects revision without volume, usable image, or EnvSpec",
			pinned: workspacesv1alpha1.PinnedEnvironment{
				Name:     "py",
				Revision: 4,
			},
			revision: workspacesv1alpha1.EnvironmentRevision{
				Revision: 4,
				Image:    "registry.example.com/envs/py:4",
			},
			os:         corev1.Windows,
			claimName:  prefixClaimName,
			wantReason: ReasonEnvironmentNotReady,
			wantPinned: workspacesv1alpha1.PinnedEnvironment{
				Name:     "py",
				Revision: 4,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			pinned := tt.pinned
			reason, message := ResolvePrefixMaterialization(&pinned, tt.revision, tt.os, tt.claimName)
			assert.Equal(t, tt.wantReason, reason)
			if tt.wantReason != "" {
				assert.Contains(t, message, tt.pinned.Name)
			} else {
				assert.Empty(t, message)
			}

			assert.Equal(t, tt.wantPinned, pinned)
		})
	}
}

func TestNewEnvironmentReplayConfig(t *testing.T) {
	t.Parallel()

	spec := &envspec.EnvSpec{
		Platform: envspec.PlatformSpec{
			Arch: envspec.ArchARM64,
		},
	}
	prefix := PrefixEnvironment{
		Pinned: workspacesv1alpha1.PinnedEnvironment{
			Name:            "py",
			Materialization: workspacesv1alpha1.EnvironmentMaterializationReplay,
		},
		EnvSpec: spec,
	}

	t.Run("renders Linux replay builder config", func(t *testing.T) {
		t.Parallel()

		rt, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
		require.NoError(t, err)

		cfg := NewEnvironmentReplayConfig(prefix, rt)
		assert.Same(t, spec, cfg.EnvSpec)
		assert.Equal(t, envspec.PlatformSpec{
			OS:   envspec.OS(corev1.Linux),
			Arch: envspec.ArchARM64,
		}, cfg.Platform)
		assert.Equal(t, builder.ApplyPartUser, cfg.Only)
		assert.Equal(t, "/tmp/rc-env/py", cfg.HomeDir)
		assert.Equal(t, "/opt/rc/envs/py/"+builder.ToolDataDirName, cfg.ToolDataDir)
	})

	t.Run("renders Windows replay builder config with platform mount paths", func(t *testing.T) {
		t.Parallel()

		rt, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Windows})
		require.NoError(t, err)

		cfg := NewEnvironmentReplayConfig(prefix, rt)
		assert.Equal(t, envspec.PlatformSpec{
			OS:   envspec.OS(corev1.Windows),
			Arch: envspec.ArchARM64,
		}, cfg.Platform)
		assert.Equal(t, builder.ApplyPartUser, cfg.Only)
		assert.Equal(t, rt.MountPath("/tmp/rc-env/py"), cfg.HomeDir)
		assert.Equal(t, rt.MountPath("/opt/rc/envs/py/"+builder.ToolDataDirName), cfg.ToolDataDir)
	})
}
