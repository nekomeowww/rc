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

package workspace

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
)

func TestResolveDependenciesServiceAccount(t *testing.T) {
	t.Parallel()

	scheme := workspacetest.NewScheme(t)
	kube := fake.NewClientBuilder().WithScheme(scheme).Build()

	tests := []struct {
		name          string
		configYAML    string
		workspace     *workspacesv1alpha1.Workspace
		wantSA        string
		wantAutomount bool
	}{
		{
			name: "LinuxDefaultsTrueWhenUnset",
			workspace: &workspacesv1alpha1.Workspace{
				Name:      "ws-default",
				Namespace: testObjNamespace,
			},
			wantSA:        workspaceobj.DefaultWorkspaceServiceAccount,
			wantAutomount: true,
		},
		{
			name: "ClusterDefaultFalseDisablesAutomountOnLinux",
			configYAML: `
defaults:
  workspace:
    automountServiceAccountToken: false
`,
			workspace: &workspacesv1alpha1.Workspace{
				Name:      "ws-cluster-false",
				Namespace: testObjNamespace,
			},
			wantSA:        "",
			wantAutomount: false,
		},
		{
			name: "ConditionalRuleOverridesClusterDefault",
			configYAML: `
defaults:
  workspace:
    automountServiceAccountToken: false
  rules:
    - name: enable-ops
      matchNamespaces: ["ops-*"]
      workspace:
        automountServiceAccountToken: true
`,
			workspace: &workspacesv1alpha1.Workspace{
				Name:      "ws-ops",
				Namespace: "ops-staging",
			},
			wantSA:        workspaceobj.DefaultWorkspaceServiceAccount,
			wantAutomount: true,
		},
		{
			name: "ExplicitWorkspaceSpecOverridesClusterDefault",
			configYAML: `
defaults:
  workspace:
    automountServiceAccountToken: false
`,
			workspace: &workspacesv1alpha1.Workspace{
				Name:      "ws-explicit",
				Namespace: testObjNamespace,
				Spec: workspacesv1alpha1.WorkspaceSpec{
					AutomountServiceAccountToken: new(true),
					ServiceAccountName:           "custom-sa",
				},
			},
			wantSA:        "custom-sa",
			wantAutomount: true,
		},
		{
			name: "ClusterDefaultTrueDoesNotEnableAutomountOnDarwin",
			configYAML: `
runtime:
  darwinRunnerImage: registry.example.com/rc/runner-darwin:test
  darwinWorkspaceRoot: /var/lib/rc/workspaces
defaults:
  workspace:
    automountServiceAccountToken: true
`,
			workspace: &workspacesv1alpha1.Workspace{
				Name:      "ws-darwin",
				Namespace: testObjNamespace,
				Spec: workspacesv1alpha1.WorkspaceSpec{
					OS: podspec.Darwin,
				},
			},
			wantSA:        "",
			wantAutomount: false,
		},
		{
			name: "ClusterDefaultTrueDoesNotEnableAutomountOnHyperV",
			configYAML: `
runtime:
  windowsRunnerImage: registry.example.com/rc/runner-windows:test
defaults:
  workspace:
    automountServiceAccountToken: true
`,
			workspace: &workspacesv1alpha1.Workspace{
				Name:      "ws-hyperv",
				Namespace: testObjNamespace,
				Spec: workspacesv1alpha1.WorkspaceSpec{
					OS: corev1.Windows,
					NodeSelector: map[string]string{
						podspec.VirtualKubeletProviderKey: podspec.HyperVVirtualKubeletProvider,
					},
				},
			},
			wantSA:        "",
			wantAutomount: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var rawYAML []byte
			if tc.configYAML != "" {
				rawYAML = []byte(tc.configYAML)
			}

			store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, rawYAML, "test")
			require.NoError(t, err)

			target, err := store.ResolveForWorkspace(t.Context(), tc.workspace, nil)
			require.NoError(t, err)

			cfg := workspaceobj.ReconcileHomeConfig(target, archiveobj.Config{})
			plan, err := workspaceobj.PlanPlatform(tc.workspace, cfg)
			require.NoError(t, err)

			ws := New(tc.workspace)
			ws.Plan = plan

			require.NoError(t, ws.ResolveDependencies(t.Context(), kube))
			assert.Equal(t, tc.wantSA, ws.Plan.ServiceAccount)
			assert.Equal(t, tc.wantAutomount, ws.Plan.AutomountSAToken)
		})
	}
}
