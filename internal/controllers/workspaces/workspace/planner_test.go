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

package workspacectrl

import (
	stderrors "errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	testPlannerNamespace = "team"
	testPlannerMountName = "repo"
	testPlannerEnvA      = "env-a"
)

func TestPlanWorkspacePlatform(t *testing.T) {
	t.Parallel()

	baseMutate := func(cfg *managerconfig.ManagerConfig) {
		cfg.Runtime.DarwinRunnerImage = "example.com/runner:darwin"
		cfg.Runtime.DarwinWorkspaceRoot = "/var/lib/rc/darwin"
		cfg.Runtime.LXCFSDir = "/var/lib/lxcfs"
		cfg.Runtime.RCKubeImage = "example.com/rc-kube:latest"
		cfg.Runtime.EnvToolsImage = "example.com/envtools:latest"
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

		resolved, err := workspaceobj.PlanPlatform(ws, newTestWorkspaceManagerConfig(t, ws, baseMutate))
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

		_, err := workspaceobj.PlanPlatform(ws, newTestWorkspaceManagerConfig(t, ws, baseMutate))
		rej, ok := stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, "UnsupportedOS", rej.Reason)
		assert.Zero(t, rej.RequeueAfter)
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

		_, err := workspaceobj.PlanPlatform(ws, newTestWorkspaceManagerConfig(t, ws, baseMutate))
		rej, ok := stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, "OSPlacementConflict", rej.Reason)
		assert.Zero(t, rej.RequeueAfter)
	})

	darwinCases := []struct {
		name           string
		spec           workspacesv1alpha1.WorkspaceSpec
		policyOverride func(*managerconfig.ManagerConfig)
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
			policyOverride: func(cfg *managerconfig.ManagerConfig) {
				cfg.Runtime.DarwinWorkspaceRoot = ""
			},
			wantReason: "DarwinWorkspaceRootRequired",
		},
		{
			name: "rejects darwin without image",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS: rcplatform.Darwin,
			},
			policyOverride: func(cfg *managerconfig.ManagerConfig) {
				cfg.Runtime.DarwinRunnerImage = ""
			},
			wantReason: workspaceobj.ReasonImageRequired,
		},
	}

	for _, tc := range darwinCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ws := &workspacesv1alpha1.Workspace{
				Name:      "planner-mac",
				Namespace: testPlannerNamespace,
				Spec:      tc.spec,
			}

			cfg := newTestWorkspaceManagerConfig(t, ws, baseMutate, tc.policyOverride)
			_, err := workspaceobj.PlanPlatform(ws, cfg)
			rej, ok := stderrors.AsType[*reconcilex.ConditionError](err)
			require.True(t, ok)
			assert.Equal(t, tc.wantReason, rej.Reason)
			assert.Zero(t, rej.RequeueAfter)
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

		resolved, err := workspaceobj.PlanPlatform(ws, newTestWorkspaceManagerConfig(t, ws, baseMutate))
		require.NoError(t, err)
		assert.Equal(t, "/var/lib/rc/darwin/team/mac", resolved.HomeHostPath)
		assert.Equal(t, "example.com/runner:darwin", resolved.Image)
		assert.Equal(t, "example.com/runner:darwin", resolved.DesiredImage)
	})

	hypervTolerations := []corev1.Toleration{
		{
			Key:      rcplatform.VirtualKubeletProviderKey,
			Value:    rcplatform.HyperVVirtualKubeletProvider,
			Operator: corev1.TolerationOpEqual,
			Effect:   corev1.TaintEffectNoSchedule,
		},
	}

	hypervCases := []struct {
		name           string
		spec           workspacesv1alpha1.WorkspaceSpec
		policyOverride func(*managerconfig.ManagerConfig)
		wantReason     string
	}{
		{
			name: "rejects hyper-v environment",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS:          corev1.Windows,
				Tolerations: hypervTolerations,
				Environments: []workspacesv1alpha1.WorkspaceEnvironmentReference{
					{Name: "env"},
				},
			},
			wantReason: "UnsupportedHyperVEnvironment",
		},
		{
			name: "rejects hyper-v mounts",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS:          corev1.Windows,
				Tolerations: hypervTolerations,
				Mounts: []workspacesv1alpha1.WorkspaceMount{
					{Name: testPlannerMountName, Path: testPlannerMountName},
				},
			},
			wantReason: "UnsupportedHyperVMount",
		},
		{
			name: "rejects hyper-v configmap projection",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS:          corev1.Windows,
				Tolerations: hypervTolerations,
				ConfigMapRefs: []workspacesv1alpha1.LocalReference{
					{Name: "cm"},
				},
			},
			wantReason: "UnsupportedHyperVProjection",
		},
		{
			name: "rejects hyper-v secret projection",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS:          corev1.Windows,
				Tolerations: hypervTolerations,
				SecretRefs: []workspacesv1alpha1.LocalReference{
					{Name: "sec"},
				},
			},
			wantReason: "UnsupportedHyperVProjection",
		},
		{
			name: "rejects hyper-v without image",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS:          corev1.Windows,
				Tolerations: hypervTolerations,
			},
			policyOverride: func(cfg *managerconfig.ManagerConfig) {
				cfg.Runtime.WindowsRunnerImage = ""
			},
			wantReason: workspaceobj.ReasonImageRequired,
		},
	}

	for _, tc := range hypervCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ws := &workspacesv1alpha1.Workspace{
				Name:      "planner-hyperv",
				Namespace: testPlannerNamespace,
				Spec:      tc.spec,
			}

			cfg := newTestWorkspaceManagerConfig(t, ws, baseMutate, tc.policyOverride)
			_, err := workspaceobj.PlanPlatform(ws, cfg)
			rej, ok := stderrors.AsType[*reconcilex.ConditionError](err)
			require.True(t, ok)
			assert.Equal(t, tc.wantReason, rej.Reason)
			assert.Zero(t, rej.RequeueAfter)
		})
	}

	t.Run("resolves valid hyper-v vm workspace without storage and allows services", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "win-desktop",
			Namespace: testPlannerNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS:          corev1.Windows,
				Image:       "hyperv/win11:base",
				Tolerations: hypervTolerations,
				Services: []workspacesv1alpha1.WorkspaceService{
					{Name: "agent"},
				},
			},
		}

		resolved, err := workspaceobj.PlanPlatform(ws, newTestWorkspaceManagerConfig(t, ws, baseMutate))
		require.NoError(t, err)
		assert.True(t, resolved.Runtime.IsHyperVVM())
		assert.Equal(t, "hyperv/win11:base", resolved.Image)
		assert.Equal(t, "hyperv/win11:base", resolved.DesiredImage)
		assert.Empty(t, resolved.HomeClaimName)
	})
}

func TestPlanBlankWorkspace(t *testing.T) {
	t.Parallel()

	storage := &workspacesv1alpha1.PersistentStorageSpec{
		Size: resource.MustParse("10Gi"),
	}

	t.Run("rejects blank workspace without storage", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{}
		resolved := &workspaceobj.ResolvedWorkspace{}

		err := workspaceobj.PlanBlankWorkspace(ws, resolved)
		rej, ok := stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, "StorageRequired", rej.Reason)
		assert.Zero(t, rej.RequeueAfter)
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
			Runtime: winPlatform,
			ManagerConfig: newTestWorkspaceManagerConfig(t, ws, func(cfg *managerconfig.ManagerConfig) {
				cfg.Runtime.WindowsRunnerImage = "example.com/runner:windows"
			}),
			Image: "example.com/runner:pinned",
		}

		require.NoError(t, workspaceobj.PlanBlankWorkspace(ws, resolved))
		assert.Equal(t, "example.com/runner:windows", resolved.DesiredImage)
		assert.Equal(t, "example.com/runner:pinned", resolved.Image)
	})
}
