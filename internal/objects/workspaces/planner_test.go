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
	stderrors "errors"
	"testing"

	"github.com/nekomeowww/rc/pkg/cfval"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
)

const (
	testPlannerNamespace = "team"
	testPlannerMountName = "repo"
	testPlannerEnvA      = "env-a"
)

func TestPlatformCapabilities(t *testing.T) {
	t.Parallel()

	linux := platformCapabilities(corev1.Linux)
	assert.True(t, linux.SupportsEnvironments)
	assert.True(t, linux.SupportsMounts)
	assert.True(t, linux.SupportsProjections)
	assert.True(t, linux.SupportsServices)
	assert.True(t, linux.SupportsPVC)
	assert.True(t, linux.SupportsHotMounts)
	assert.True(t, linux.SupportsLXCFS)
	assert.True(t, linux.DefaultAutomountSAToken)

	windows := platformCapabilities(corev1.Windows)
	assert.True(t, windows.SupportsEnvironments)
	assert.True(t, windows.SupportsPVC)
	assert.False(t, windows.SupportsHotMounts)
	assert.False(t, windows.SupportsLXCFS)
	assert.True(t, windows.DefaultAutomountSAToken)

	darwin := platformCapabilities(podspec.Darwin)
	assert.False(t, darwin.SupportsEnvironments)
	assert.False(t, darwin.SupportsMounts)
	assert.False(t, darwin.SupportsProjections)
	assert.False(t, darwin.SupportsServices)
	assert.False(t, darwin.SupportsPVC)
	assert.False(t, darwin.SupportsHotMounts)
	assert.False(t, darwin.SupportsLXCFS)
	assert.False(t, darwin.DefaultAutomountSAToken)
}

func TestPlanHomeEnvironmentMatch(t *testing.T) {
	t.Parallel()

	t.Run("rejects mismatched home environment annotation", func(t *testing.T) {
		t.Parallel()

		home := &corev1.PersistentVolumeClaim{
			Name: "workspace-dev-home",
			Annotations: map[string]string{
				workspaceEnvironmentAnnotation: testPlannerEnvA,
			},
		}
		resolved := &ResolvedWorkspace{
			Environment: "env-b",
		}

		err := PlanHomeEnvironmentMatch(home, resolved)
		rej, ok := stderrors.AsType[*conditions.BlockedError](err)
		require.True(t, ok)
		assert.Equal(t, ReasonHomeEnvironmentChanged, rej.Reason)
	})

	t.Run("allows matching home environment annotation", func(t *testing.T) {
		t.Parallel()

		home := &corev1.PersistentVolumeClaim{
			Name: "workspace-dev-home",
			Annotations: map[string]string{
				workspaceEnvironmentAnnotation: testPlannerEnvA,
			},
		}
		resolved := &ResolvedWorkspace{
			Environment: testPlannerEnvA,
		}

		require.NoError(t, PlanHomeEnvironmentMatch(home, resolved))
	})
}

func TestPlanMountConstraints(t *testing.T) {
	t.Parallel()

	t.Run("rejects reserved LXCFS mount name when LXCFS is enabled", func(t *testing.T) {
		t.Parallel()

		mounts := []workspacesv1alpha1.WorkspaceMount{
			{
				Name: podspec.LXCFSVolumePrefix + "proc",
				Path: testPlannerMountName,
			},
		}

		err := PlanMountConstraints(mounts, corev1.Linux, "/var/lib/lxcfs")
		rej, ok := stderrors.AsType[*conditions.BlockedError](err)
		require.True(t, ok)
		assert.Equal(t, "ReservedMountName", rej.Reason)
	})

	t.Run("rejects overlapping hot mount paths on linux", func(t *testing.T) {
		t.Parallel()

		mounts := []workspacesv1alpha1.WorkspaceMount{
			{
				Name:        "a",
				Path:        "src",
				WorktreeRef: &workspacesv1alpha1.LocalReference{Name: "wt-a"},
			},
			{
				Name:        "b",
				Path:        "src/nested",
				WorktreeRef: &workspacesv1alpha1.LocalReference{Name: "wt-b"},
			},
		}

		err := PlanMountConstraints(mounts, corev1.Linux, "")
		rej, ok := stderrors.AsType[*conditions.BlockedError](err)
		require.True(t, ok)
		assert.Equal(t, "OverlappingMountPaths", rej.Reason)
	})
}

func TestPlanWorkspaceMountPath(t *testing.T) {
	t.Parallel()

	valid, err := PlanMountPath(workspacesv1alpha1.WorkspaceMount{
		Name: testPlannerMountName,
		Path: "code/app",
	})
	require.NoError(t, err)
	assert.Equal(t, "code/app", valid)

	for _, bad := range []string{".", "..", "../escape", "/abs", `win\path`, "c:drive"} {
		t.Run("rejects "+bad, func(t *testing.T) {
			t.Parallel()

			_, err := PlanMountPath(workspacesv1alpha1.WorkspaceMount{
				Name: "bad",
				Path: bad,
			})
			rej, ok := stderrors.AsType[*conditions.BlockedError](err)
			require.True(t, ok)
			assert.Equal(t, "InvalidMountPath", rej.Reason)
		})
	}
}

func TestPlanWorkspaceServiceAccount(t *testing.T) {
	t.Parallel()

	linuxRuntime, err := podspec.Resolve(podspec.Target{OS: corev1.Linux})
	require.NoError(t, err)
	windowsRuntime, err := podspec.Resolve(podspec.Target{OS: corev1.Windows})
	require.NoError(t, err)
	darwinRuntime, err := podspec.Resolve(podspec.Target{OS: podspec.Darwin})
	require.NoError(t, err)
	hypervRuntime, err := podspec.Resolve(podspec.Target{
		OS: corev1.Windows,
		Placement: podspec.Placement{
			NodeSelector: map[string]string{
				podspec.VirtualKubeletProviderKey: podspec.HyperVVirtualKubeletProvider,
			},
		},
	})
	require.NoError(t, err)

	t.Run("defaults to rc-workspace with automount on linux when unset", func(t *testing.T) {
		t.Parallel()

		sa, automount := PlanServiceAccount(&workspacesv1alpha1.Workspace{}, linuxRuntime, cfval.Field[bool]{})
		assert.Equal(t, DefaultWorkspaceServiceAccount, sa)
		assert.True(t, automount)
	})

	t.Run("defaults to rc-workspace with automount on native windows when unset", func(t *testing.T) {
		t.Parallel()

		sa, automount := PlanServiceAccount(&workspacesv1alpha1.Workspace{}, windowsRuntime, cfval.Field[bool]{})
		assert.Equal(t, DefaultWorkspaceServiceAccount, sa)
		assert.True(t, automount)
	})

	t.Run("honors cluster default false on linux and native windows", func(t *testing.T) {
		t.Parallel()

		sa, automount := PlanServiceAccount(&workspacesv1alpha1.Workspace{}, linuxRuntime, cfval.Default(false))
		assert.Empty(t, sa)
		assert.False(t, automount)

		sa, automount = PlanServiceAccount(&workspacesv1alpha1.Workspace{}, windowsRuntime, cfval.Default(false))
		assert.Empty(t, sa)
		assert.False(t, automount)
	})

	t.Run("explicit workspace true overrides cluster default false", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				AutomountServiceAccountToken: new(true),
				ServiceAccountName:           "custom-sa",
			},
		}

		sa, automount := PlanServiceAccount(ws, linuxRuntime, cfval.Default(false))
		assert.Equal(t, "custom-sa", sa)
		assert.True(t, automount)
	})

	t.Run("explicit workspace false overrides cluster default true", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				AutomountServiceAccountToken: new(false),
			},
		}

		sa, automount := PlanServiceAccount(ws, linuxRuntime, cfval.Default(true))
		assert.Empty(t, sa)
		assert.False(t, automount)
	})

	t.Run("defaults to disabled automount on darwin even with cluster default true", func(t *testing.T) {
		t.Parallel()

		sa, automount := PlanServiceAccount(&workspacesv1alpha1.Workspace{}, darwinRuntime, cfval.Field[bool]{})
		assert.Empty(t, sa)
		assert.False(t, automount)

		sa, automount = PlanServiceAccount(&workspacesv1alpha1.Workspace{}, darwinRuntime, cfval.Default(true))
		assert.Empty(t, sa)
		assert.False(t, automount)
	})

	t.Run("defaults to disabled automount on hyper-v vm even with cluster default true", func(t *testing.T) {
		t.Parallel()

		sa, automount := PlanServiceAccount(&workspacesv1alpha1.Workspace{}, hypervRuntime, cfval.Field[bool]{})
		assert.Empty(t, sa)
		assert.False(t, automount)

		sa, automount = PlanServiceAccount(&workspacesv1alpha1.Workspace{}, hypervRuntime, cfval.Default(true))
		assert.Empty(t, sa)
		assert.False(t, automount)
	})

	t.Run("honors explicit automount true on darwin and hyper-v vm with custom service account", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				AutomountServiceAccountToken: new(true),
				ServiceAccountName:           "custom-sa",
			},
		}

		sa, automount := PlanServiceAccount(ws, darwinRuntime, cfval.Field[bool]{})
		assert.Equal(t, "custom-sa", sa)
		assert.True(t, automount)

		sa, automount = PlanServiceAccount(ws, hypervRuntime, cfval.Field[bool]{})
		assert.Equal(t, "custom-sa", sa)
		assert.True(t, automount)
	})
}

func TestPlanDesiredState(t *testing.T) {
	t.Parallel()

	assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, PlanDesiredState(workspacesv1alpha1.WorkspaceSpec{}))
	assert.Equal(
		t,
		workspacesv1alpha1.WorkspaceDesiredStateSuspended,
		PlanDesiredState(workspacesv1alpha1.WorkspaceSpec{DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended}),
	)
}

func TestHotWorktreePathsCannotOverlap(t *testing.T) {
	t.Parallel()

	mounts := []workspacesv1alpha1.WorkspaceMount{
		{Name: "code", Path: "code", WorktreeRef: &workspacesv1alpha1.LocalReference{Name: "first"}},
		{Name: "nested", Path: "code/nested", WorktreeRef: &workspacesv1alpha1.LocalReference{Name: "second"}},
	}
	reason, _ := validateHotMountPaths(mounts)
	assert.Equal(t, "OverlappingMountPaths", reason)
}

func TestVolumeBackedPrefixes(t *testing.T) {
	t.Parallel()

	t.Run("returns clone and replay prefixes while skipping image prefixes", func(t *testing.T) {
		t.Parallel()

		resolved := &ResolvedWorkspace{
			Prefixes: []PrefixEnvironment{
				{
					Pinned: workspacesv1alpha1.PinnedEnvironment{
						Name:            "clone-env",
						Materialization: workspacesv1alpha1.EnvironmentMaterializationClone,
					},
				},
				{
					Pinned: workspacesv1alpha1.PinnedEnvironment{
						Name:            "image-env",
						Materialization: workspacesv1alpha1.EnvironmentMaterializationImage,
					},
				},
				{
					Pinned: workspacesv1alpha1.PinnedEnvironment{
						Name:            "replay-env",
						Materialization: workspacesv1alpha1.EnvironmentMaterializationReplay,
					},
				},
			},
		}

		names := lo.Map(resolved.VolumeBackedPrefixes(), func(prefix PrefixEnvironment, _ int) string {
			return prefix.Pinned.Name
		})

		assert.Equal(t, []string{"clone-env", "replay-env"}, names)
	})

	t.Run("returns nil for nil receiver", func(t *testing.T) {
		t.Parallel()

		var resolved *ResolvedWorkspace
		assert.Nil(t, resolved.VolumeBackedPrefixes())
	})
}
