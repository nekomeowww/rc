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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

const (
	testPlannerNamespace = "team"
	testPlannerMountName = "repo"
	testPlannerEnvA      = "env-a"
)

func TestPlanRejection(t *testing.T) {
	t.Parallel()

	t.Run("permanent rejection implements error and unwraps", func(t *testing.T) {
		t.Parallel()

		rej := permanentRejection("StorageRequired", "A blank Workspace requires spec.storage")
		assert.Equal(t, "StorageRequired: A blank Workspace requires spec.storage", rej.Error())
		assert.False(t, rej.Retryable)

		wrapped := fmt.Errorf("plan failed: %w", rej)
		got, ok := asPlanRejection(wrapped)
		require.True(t, ok)
		assert.Equal(t, rej, got)
	})

	t.Run("retryable rejection sets Retryable true", func(t *testing.T) {
		t.Parallel()

		rej := retryableRejection("EnvironmentNotFound", "Referenced WorkspaceEnvironment does not exist")
		assert.True(t, rej.Retryable)
		assert.Equal(t, "EnvironmentNotFound", rej.Reason)
	})

	t.Run("empty message formats as reason only", func(t *testing.T) {
		t.Parallel()

		rej := permanentRejection("CustomReason", "")
		assert.Equal(t, "CustomReason", rej.Error())
	})

	t.Run("non-rejection error does not match", func(t *testing.T) {
		t.Parallel()

		got, ok := asPlanRejection(stderrors.New("transient transport error"))
		assert.False(t, ok)
		assert.Nil(t, got)
	})
}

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

	darwin := platformCapabilities(rcplatform.Darwin)
	assert.False(t, darwin.SupportsEnvironments)
	assert.False(t, darwin.SupportsMounts)
	assert.False(t, darwin.SupportsProjections)
	assert.False(t, darwin.SupportsServices)
	assert.False(t, darwin.SupportsPVC)
	assert.False(t, darwin.SupportsHotMounts)
	assert.False(t, darwin.SupportsLXCFS)
	assert.False(t, darwin.DefaultAutomountSAToken)
}

func TestPlanWorkspacePlatform(t *testing.T) {
	t.Parallel()

	basePolicy := workspaceControllerPolicy{
		RunnerImage:         "example.com/runner:linux",
		WindowsRunnerImage:  "example.com/runner:windows",
		DarwinRunnerImage:   "example.com/runner:darwin",
		DarwinWorkspaceRoot: "/var/lib/rc/darwin",
		LXCFSDir:            "/var/lib/lxcfs",
		RCKubeImage:         "example.com/rc-kube:latest",
		EnvToolsImage:       "example.com/envtools:latest",
	}

	t.Run("resolves linux platform with lxcfs and helper images", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "planner-dev",
				Namespace: testPlannerNamespace,
			},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS: corev1.Linux,
			},
		}

		resolved, err := planWorkspacePlatform(ws, basePolicy)
		require.NoError(t, err)
		assert.Equal(t, corev1.Linux, resolved.runtime.OS())
		assert.Equal(t, "/var/lib/lxcfs", resolved.lxcfsDir)
		assert.Equal(t, "example.com/rc-kube:latest", resolved.rcKubeImage)
		assert.Equal(t, "example.com/envtools:latest", resolved.envToolsImage)
	})

	t.Run("rejects unsupported OS", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS: "plan9",
			},
		}

		_, err := planWorkspacePlatform(ws, basePolicy)
		rej, ok := asPlanRejection(err)
		require.True(t, ok)
		assert.Equal(t, "UnsupportedOS", rej.Reason)
		assert.False(t, rej.Retryable)
	})

	t.Run("rejects OS placement conflict", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS: corev1.Linux,
				NodeSelector: map[string]string{
					corev1.LabelOSStable: string(corev1.Windows),
				},
			},
		}

		_, err := planWorkspacePlatform(ws, basePolicy)
		rej, ok := asPlanRejection(err)
		require.True(t, ok)
		assert.Equal(t, "OSPlacementConflict", rej.Reason)
		assert.False(t, rej.Retryable)
	})

	darwinCases := []struct {
		name           string
		spec           workspacesv1alpha1.WorkspaceSpec
		policyOverride func(*workspaceControllerPolicy)
		wantReason     string
	}{
		{
			name: "rejects darwin environments",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS: rcplatform.Darwin,
				Environments: []workspacesv1alpha1.WorkspaceEnvironmentReference{
					{Name: "py"},
				},
			},
			wantReason: "UnsupportedDarwinEnvironment",
		},
		{
			name: "rejects darwin mounts",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS: rcplatform.Darwin,
				Mounts: []workspacesv1alpha1.WorkspaceMount{
					{Name: testPlannerMountName, Path: testPlannerMountName},
				},
			},
			wantReason: "UnsupportedDarwinMount",
		},
		{
			name: "rejects darwin configmap projection",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS: rcplatform.Darwin,
				ConfigMapRefs: []workspacesv1alpha1.LocalReference{
					{Name: "cfg"},
				},
			},
			wantReason: "UnsupportedDarwinProjection",
		},
		{
			name: "rejects darwin secret projection",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS: rcplatform.Darwin,
				SecretRefs: []workspacesv1alpha1.LocalReference{
					{Name: "sec"},
				},
			},
			wantReason: "UnsupportedDarwinProjection",
		},
		{
			name: "rejects darwin services",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS: rcplatform.Darwin,
				Services: []workspacesv1alpha1.WorkspaceService{
					{Name: "web"},
				},
			},
			wantReason: "UnsupportedDarwinServices",
		},
		{
			name: "rejects darwin without workspace root",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS: rcplatform.Darwin,
			},
			policyOverride: func(p *workspaceControllerPolicy) {
				p.DarwinWorkspaceRoot = ""
			},
			wantReason: "DarwinWorkspaceRootRequired",
		},
		{
			name: "rejects darwin without image",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS: rcplatform.Darwin,
			},
			policyOverride: func(p *workspaceControllerPolicy) {
				p.DarwinRunnerImage = ""
			},
			wantReason: reasonImageRequired,
		},
	}

	for _, tc := range darwinCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			policy := basePolicy
			if tc.policyOverride != nil {
				tc.policyOverride(&policy)
			}

			ws := &workspacesv1alpha1.Workspace{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "planner-mac",
					Namespace: testPlannerNamespace,
				},
				Spec: tc.spec,
			}

			_, err := planWorkspacePlatform(ws, policy)
			rej, ok := asPlanRejection(err)
			require.True(t, ok)
			assert.Equal(t, tc.wantReason, rej.Reason)
			assert.False(t, rej.Retryable)
		})
	}

	t.Run("resolves valid darwin workspace with host path and default image", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "mac",
				Namespace: testPlannerNamespace,
			},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS: rcplatform.Darwin,
			},
		}

		resolved, err := planWorkspacePlatform(ws, basePolicy)
		require.NoError(t, err)
		assert.Equal(t, "/var/lib/rc/darwin/team/mac", resolved.homeHostPath)
		assert.Equal(t, "example.com/runner:darwin", resolved.image)
		assert.Equal(t, "example.com/runner:darwin", resolved.desiredImage)
	})
}

func TestPlanBlankWorkspace(t *testing.T) {
	t.Parallel()

	policy := workspaceControllerPolicy{
		RunnerImage:        "example.com/runner:linux",
		WindowsRunnerImage: "example.com/runner:windows",
	}

	storage := &workspacesv1alpha1.PersistentStorageSpec{
		Size: resource.MustParse("10Gi"),
	}

	t.Run("rejects blank workspace without storage", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{}
		resolved := &resolvedWorkspace{}

		err := planBlankWorkspace(ws, resolved, policy)
		rej, ok := asPlanRejection(err)
		require.True(t, ok)
		assert.Equal(t, "StorageRequired", rej.Reason)
		assert.False(t, rej.Retryable)
	})

	t.Run("defaults image per OS and preserves existing runtime image", func(t *testing.T) {
		t.Parallel()

		winPlatform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Windows})
		require.NoError(t, err)

		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS:      corev1.Windows,
				Storage: storage,
			},
		}
		resolved := &resolvedWorkspace{
			runtime: winPlatform,
			image:   "example.com/runner:pinned",
		}

		require.NoError(t, planBlankWorkspace(ws, resolved, policy))
		assert.Equal(t, "example.com/runner:windows", resolved.desiredImage)
		assert.Equal(t, "example.com/runner:pinned", resolved.image)
	})
}

func TestPlanHomeEnvironmentMatch(t *testing.T) {
	t.Parallel()

	t.Run("rejects mismatched home environment annotation", func(t *testing.T) {
		t.Parallel()

		home := &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{
				Name: "workspace-dev-home",
				Annotations: map[string]string{
					workspaceEnvironmentAnnotation: testPlannerEnvA,
				},
			},
		}
		resolved := &resolvedWorkspace{
			environment: "env-b",
		}

		err := planHomeEnvironmentMatch(home, resolved)
		rej, ok := asPlanRejection(err)
		require.True(t, ok)
		assert.Equal(t, reasonHomeEnvironmentChanged, rej.Reason)
		assert.False(t, rej.Retryable)
	})

	t.Run("allows matching home environment annotation", func(t *testing.T) {
		t.Parallel()

		home := &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{
				Name: "workspace-dev-home",
				Annotations: map[string]string{
					workspaceEnvironmentAnnotation: testPlannerEnvA,
				},
			},
		}
		resolved := &resolvedWorkspace{
			environment: testPlannerEnvA,
		}

		require.NoError(t, planHomeEnvironmentMatch(home, resolved))
	})
}

func TestPlanMountConstraints(t *testing.T) {
	t.Parallel()

	t.Run("rejects reserved LXCFS mount name when LXCFS is enabled", func(t *testing.T) {
		t.Parallel()

		mounts := []workspacesv1alpha1.WorkspaceMount{
			{
				Name: rcplatform.LXCFSVolumePrefix + "proc",
				Path: testPlannerMountName,
			},
		}

		err := planMountConstraints(mounts, corev1.Linux, "/var/lib/lxcfs")
		rej, ok := asPlanRejection(err)
		require.True(t, ok)
		assert.Equal(t, "ReservedMountName", rej.Reason)
		assert.False(t, rej.Retryable)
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

		err := planMountConstraints(mounts, corev1.Linux, "")
		rej, ok := asPlanRejection(err)
		require.True(t, ok)
		assert.Equal(t, "OverlappingMountPaths", rej.Reason)
		assert.False(t, rej.Retryable)
	})
}

func TestPlanWorkspaceMountPath(t *testing.T) {
	t.Parallel()

	valid, err := planWorkspaceMountPath(workspacesv1alpha1.WorkspaceMount{
		Name: testPlannerMountName,
		Path: "code/app",
	})
	require.NoError(t, err)
	assert.Equal(t, "code/app", valid)

	for _, bad := range []string{".", "..", "../escape", "/abs", `win\path`, "c:drive"} {
		t.Run("rejects "+bad, func(t *testing.T) {
			t.Parallel()

			_, err := planWorkspaceMountPath(workspacesv1alpha1.WorkspaceMount{
				Name: "bad",
				Path: bad,
			})
			rej, ok := asPlanRejection(err)
			require.True(t, ok)
			assert.Equal(t, "InvalidMountPath", rej.Reason)
			assert.False(t, rej.Retryable)
		})
	}
}

func TestPlanWorkspaceServiceAccount(t *testing.T) {
	t.Parallel()

	t.Run("defaults to rc-workspace with automount on linux", func(t *testing.T) {
		t.Parallel()

		sa, automount := planWorkspaceServiceAccount(&workspacesv1alpha1.Workspace{}, corev1.Linux)
		assert.Equal(t, defaultWorkspaceServiceAccount, sa)
		assert.True(t, automount)
	})

	t.Run("defaults to disabled automount on darwin", func(t *testing.T) {
		t.Parallel()

		sa, automount := planWorkspaceServiceAccount(&workspacesv1alpha1.Workspace{}, rcplatform.Darwin)
		assert.Empty(t, sa)
		assert.False(t, automount)
	})

	t.Run("honors explicit automount true on darwin with custom service account", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				AutomountServiceAccountToken: new(true),
				ServiceAccountName:           "custom-sa",
			},
		}

		sa, automount := planWorkspaceServiceAccount(ws, rcplatform.Darwin)
		assert.Equal(t, "custom-sa", sa)
		assert.True(t, automount)
	})
}

func TestPlanDesiredState(t *testing.T) {
	t.Parallel()

	assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, planDesiredState(workspacesv1alpha1.WorkspaceSpec{}))
	assert.Equal(
		t,
		workspacesv1alpha1.WorkspaceDesiredStateSuspended,
		planDesiredState(workspacesv1alpha1.WorkspaceSpec{DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended}),
	)
}
