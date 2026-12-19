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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

const (
	testPlannerNamespace = "team"
	testPlannerMountName = "repo"
	testPlannerEnvA      = "env-a"
)

func TestPlanWorkspacePlatform(t *testing.T) {
	t.Parallel()

	basePolicy := WorkspaceReconciler{
		DarwinRunnerImage:   "example.com/runner:darwin",
		DarwinWorkspaceRoot: "/var/lib/rc/darwin",
		LXCFSDir:            "/var/lib/lxcfs",
		RCKubeImage:         "example.com/rc-kube:latest",
		EnvToolsImage:       "example.com/envtools:latest",
	}

	t.Run("resolves linux platform with lxcfs and helper images", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "planner-dev",
			Namespace: testPlannerNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS: corev1.Linux,
			},
		}

		resolved, err := workspaceobj.PlanPlatform(ws, basePolicy.staticManagerConfig(ws))
		require.NoError(t, err)
		assert.Equal(t, corev1.Linux, resolved.Runtime.OS())
		assert.Equal(t, "/var/lib/lxcfs", resolved.LXCFSDir)
		assert.Equal(t, "example.com/rc-kube:latest", resolved.RCKubeImage)
		assert.Equal(t, "example.com/envtools:latest", resolved.EnvToolsImage)
	})

	t.Run("rejects unsupported OS", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS: "plan9",
			},
		}

		_, err := workspaceobj.PlanPlatform(ws, basePolicy.staticManagerConfig(ws))
		rej, ok := workspaceobj.AsPlanRejection(err)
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

		_, err := workspaceobj.PlanPlatform(ws, basePolicy.staticManagerConfig(ws))
		rej, ok := workspaceobj.AsPlanRejection(err)
		require.True(t, ok)
		assert.Equal(t, "OSPlacementConflict", rej.Reason)
		assert.False(t, rej.Retryable)
	})

	darwinCases := []struct {
		name           string
		spec           workspacesv1alpha1.WorkspaceSpec
		policyOverride func(*WorkspaceReconciler)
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
			policyOverride: func(p *WorkspaceReconciler) {
				p.DarwinWorkspaceRoot = ""
			},
			wantReason: "DarwinWorkspaceRootRequired",
		},
		{
			name: "rejects darwin without image",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS: rcplatform.Darwin,
			},
			policyOverride: func(p *WorkspaceReconciler) {
				p.DarwinRunnerImage = ""
			},
			wantReason: workspaceobj.ReasonImageRequired,
		},
	}

	for _, tc := range darwinCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			policy := WorkspaceReconciler{
				DarwinWorkspaceRoot: basePolicy.DarwinWorkspaceRoot,
				DarwinRunnerImage:   basePolicy.DarwinRunnerImage,
			}
			if tc.policyOverride != nil {
				tc.policyOverride(&policy)
			}

			ws := &workspacesv1alpha1.Workspace{
				Name:      "planner-mac",
				Namespace: testPlannerNamespace,
				Spec:      tc.spec,
			}

			_, err := workspaceobj.PlanPlatform(ws, policy.staticManagerConfig(ws))
			rej, ok := workspaceobj.AsPlanRejection(err)
			require.True(t, ok)
			assert.Equal(t, tc.wantReason, rej.Reason)
			assert.False(t, rej.Retryable)
		})
	}

	t.Run("resolves valid darwin workspace with host path and default image", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "mac",
			Namespace: testPlannerNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS: rcplatform.Darwin,
			},
		}

		resolved, err := workspaceobj.PlanPlatform(ws, basePolicy.staticManagerConfig(ws))
		require.NoError(t, err)
		assert.Equal(t, "/var/lib/rc/darwin/team/mac", resolved.HomeHostPath)
		assert.Equal(t, "example.com/runner:darwin", resolved.Image)
		assert.Equal(t, "example.com/runner:darwin", resolved.DesiredImage)
	})
}

func TestPlanBlankWorkspace(t *testing.T) {
	t.Parallel()

	policy := WorkspaceReconciler{
		WindowsRunnerImage: "example.com/runner:windows",
	}

	storage := &workspacesv1alpha1.PersistentStorageSpec{
		Size: resource.MustParse("10Gi"),
	}

	t.Run("rejects blank workspace without storage", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{}
		resolved := &workspaceobj.ResolvedWorkspace{}

		err := workspaceobj.PlanBlankWorkspace(ws, resolved)
		rej, ok := workspaceobj.AsPlanRejection(err)
		require.True(t, ok)
		assert.Equal(t, "StorageRequired", rej.Reason)
		assert.False(t, rej.Retryable)
	})

	t.Run("preserves existing runtime image alongside the desired image", func(t *testing.T) {
		t.Parallel()

		winPlatform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Windows})
		require.NoError(t, err)

		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS:      corev1.Windows,
				Storage: storage,
			},
		}
		resolved := &workspaceobj.ResolvedWorkspace{
			Runtime:       winPlatform,
			ManagerConfig: policy.staticManagerConfig(ws),
			Image:         "example.com/runner:pinned",
		}

		require.NoError(t, workspaceobj.PlanBlankWorkspace(ws, resolved))
		assert.Equal(t, "example.com/runner:windows", resolved.DesiredImage)
		assert.Equal(t, "example.com/runner:pinned", resolved.Image)
	})
}
