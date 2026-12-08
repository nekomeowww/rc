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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/domain/workspaces/execution"
)

const (
	activationTestNode            = "node"
	activationTestFirstHome       = "home-a"
	activationTestSecondHome      = "home-b"
	activationTestCondaVariable   = "CONDA_PREFIX"
	activationTestPixiEnvironment = "/opt/rc/envs/py/.pixi/envs/default"
)

// activationTestPrefix is where the runtime under test mounts a Prefix
// environment.
func activationTestPrefix(environment string) string {
	return "/opt/rc/envs/" + environment
}

const (
	activationTestHookName   = "aliases"
	activationTestHookScript = "alias ll='ls -l'"
)

// activationTestPinnedRevision is the revision that testWorkspace pins. testEnvironment
// gives it the activation under test, and gives the newer current revision an
// activation that must never be used.
const activationTestPinnedRevision = 2

func activationTestEnvironment(name string, scope workspacesv1alpha1.EnvironmentScope, activation *workspacesv1alpha1.EnvironmentActivation, hooks ...workspacesv1alpha1.EnvironmentShellHook) workspacesv1alpha1.WorkspaceEnvironment {
	current := &workspacesv1alpha1.EnvironmentActivation{PathPrepend: []string{"/current/bin"}}

	return workspacesv1alpha1.WorkspaceEnvironment{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			Scope:      scope,
			ShellHooks: hooks,
		},
		Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
			CurrentRevision: activationTestPinnedRevision + 1,
			Revisions: []workspacesv1alpha1.EnvironmentRevision{
				{
					Revision:   activationTestPinnedRevision + 1,
					Activation: current,
				},
				{
					Revision:   activationTestPinnedRevision,
					Activation: activation,
				},
			},
			Activation: current,
		},
	}
}

func activationTestWorkspace(references []workspacesv1alpha1.WorkspaceEnvironmentReference, pinned ...string) *workspacesv1alpha1.Workspace {
	workspace := &workspacesv1alpha1.Workspace{Spec: workspacesv1alpha1.WorkspaceSpec{Environments: references}}
	for _, name := range pinned {
		workspace.Status.Environments = append(workspace.Status.Environments, workspacesv1alpha1.PinnedEnvironment{
			Name:     name,
			Revision: activationTestPinnedRevision,
		})
	}

	return workspace
}

func TestBuildRuntimeActivation(t *testing.T) {
	t.Parallel()
	workspace := activationTestWorkspace(
		[]workspacesv1alpha1.WorkspaceEnvironmentReference{
			{Name: "ubuntu-dev"},
			{Name: "py", Default: true},
			{Name: activationTestNode},
			{Name: "unpinned"},
		},
		activationTestNode,
		"py",
		"ubuntu-dev",
	)
	environments := []workspacesv1alpha1.WorkspaceEnvironment{
		activationTestEnvironment(activationTestNode, workspacesv1alpha1.EnvironmentScopePrefix, nil),
		activationTestEnvironment("py", workspacesv1alpha1.EnvironmentScopePrefix,
			&workspacesv1alpha1.EnvironmentActivation{
				Env: []workspacesv1alpha1.EnvironmentVariable{
					{
						Name:  activationTestCondaVariable,
						Value: activationTestPixiEnvironment,
					},
				},
				PathPrepend: []string{
					"/opt/rc/envs/py/.pixi/envs/default/bin",
					"/opt/company/bin",
				},
				ShellHooks: []workspacesv1alpha1.EnvironmentActivationShellHook{
					{Path: "/opt/rc/envs/py/.rc/hooks/pixi.sh"},
					{
						Name:   activationTestHookName,
						Script: activationTestHookScript,
					},
				},
			},
			// The current spec changed the hook after the pinned revision
			// recorded it.
			workspacesv1alpha1.EnvironmentShellHook{
				Name:   activationTestHookName,
				Script: "alias ll='ls -la'",
			},
		),
		activationTestEnvironment("ubuntu-dev", "", &workspacesv1alpha1.EnvironmentActivation{
			PathPrepend: []string{"/home/user/.local/bin"},
		}),
	}

	activation, err := buildRuntimeActivation(workspace, environments, activationTestPrefix)
	require.NoError(t, err)

	assert.Equal(t, processruntime.RuntimeActivation{
		Home: processruntime.Activation{PathPrepend: []string{"/home/user/.local/bin"}},
		Environments: []processruntime.EnvironmentActivation{
			{
				Name:   "py",
				Prefix: activationTestPrefix("py"),
				Activation: processruntime.Activation{
					Env: []processruntime.ActivationVariable{
						{
							Name:  activationTestCondaVariable,
							Value: activationTestPixiEnvironment,
						},
					},
					PathPrepend: []string{
						"/opt/rc/envs/py/.pixi/envs/default/bin",
						"/opt/company/bin",
					},
					ShellHooks: []processruntime.ActivationShellHook{
						{Path: "/opt/rc/envs/py/.rc/hooks/pixi.sh"},
						{
							Name:   activationTestHookName,
							Script: activationTestHookScript,
						},
					},
				},
			},
			{
				Name:   activationTestNode,
				Prefix: activationTestPrefix(activationTestNode),
			},
		},
		Default: "py",
	}, activation)
}

func TestBuildRuntimeActivationRejectsInconsistentInputs(t *testing.T) {
	t.Parallel()
	for _, testCase := range []struct {
		name         string
		workspace    *workspacesv1alpha1.Workspace
		environments []workspacesv1alpha1.WorkspaceEnvironment
		message      string
	}{
		{
			name:      "MissingPinnedEnvironment",
			workspace: activationTestWorkspace([]workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: "py"}}, "py"),
			message:   "pinned WorkspaceEnvironment py was not provided",
		},
		{
			name: "TwoHomeEnvironments",
			workspace: activationTestWorkspace(
				[]workspacesv1alpha1.WorkspaceEnvironmentReference{
					{Name: activationTestFirstHome},
					{Name: activationTestSecondHome},
				},
				activationTestFirstHome,
				activationTestSecondHome,
			),
			environments: []workspacesv1alpha1.WorkspaceEnvironment{
				activationTestEnvironment(activationTestFirstHome, workspacesv1alpha1.EnvironmentScopeHome, nil),
				activationTestEnvironment(activationTestSecondHome, workspacesv1alpha1.EnvironmentScopeHome, nil),
			},
			message: "WorkspaceEnvironments home-a and home-b are both Home environments",
		},
		{
			name:      "CollectedPinnedRevision",
			workspace: activationTestWorkspace([]workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: "py"}}, "py"),
			environments: []workspacesv1alpha1.WorkspaceEnvironment{
				func() workspacesv1alpha1.WorkspaceEnvironment {
					environment := activationTestEnvironment("py", workspacesv1alpha1.EnvironmentScopePrefix, nil)
					environment.Status.Revisions = environment.Status.Revisions[:1]
					return environment
				}(),
			},
			message: "WorkspaceEnvironment py: pinned revision 2 is not in status.revisions; it is missing or was collected",
		},
		{
			name: "UnpinnedRevision",
			workspace: &workspacesv1alpha1.Workspace{
				Spec:   workspacesv1alpha1.WorkspaceSpec{Environments: []workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: "py"}}},
				Status: workspacesv1alpha1.WorkspaceStatus{Environments: []workspacesv1alpha1.PinnedEnvironment{{Name: "py"}}},
			},
			environments: []workspacesv1alpha1.WorkspaceEnvironment{
				activationTestEnvironment("py", workspacesv1alpha1.EnvironmentScopePrefix, nil),
			},
			message: "pinned revision 0 is not in status.revisions",
		},
		{
			name:      "InlineHookWithoutScript",
			workspace: activationTestWorkspace([]workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: "py"}}, "py"),
			environments: []workspacesv1alpha1.WorkspaceEnvironment{
				activationTestEnvironment("py", workspacesv1alpha1.EnvironmentScopePrefix, &workspacesv1alpha1.EnvironmentActivation{
					ShellHooks: []workspacesv1alpha1.EnvironmentActivationShellHook{{Name: activationTestHookName}},
				}, workspacesv1alpha1.EnvironmentShellHook{
					Name:   activationTestHookName,
					Script: activationTestHookScript,
				}),
			},
			message: "activation shell hook " + activationTestHookName + " has no script",
		},
		{
			name:      "InvalidVariableName",
			workspace: activationTestWorkspace([]workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: "py"}}, "py"),
			environments: []workspacesv1alpha1.WorkspaceEnvironment{
				activationTestEnvironment("py", workspacesv1alpha1.EnvironmentScopePrefix, &workspacesv1alpha1.EnvironmentActivation{
					Env: []workspacesv1alpha1.EnvironmentVariable{{Name: "NOT-A-NAME"}},
				}),
			},
			message: `activation variable "NOT-A-NAME" is not a shell identifier`,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			_, err := buildRuntimeActivation(testCase.workspace, testCase.environments, func(string) string { return "" })
			require.Error(t, err)
			assert.Contains(t, err.Error(), testCase.message)
		})
	}
}
