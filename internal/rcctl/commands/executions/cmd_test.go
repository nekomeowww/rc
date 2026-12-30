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

package executions

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceclient "github.com/nekomeowww/rc/internal/rcctl/client/workspaces"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
)

const testAgentCommand = "codex"
const testTaskArgument = "task"
const testNameFlag = "--name"
const testRetainFlag = "--retain"
const testRemoveFlag = "--rm"
const testDevelopmentName = "dev"
const testEnvironmentValue = "value"
const testCwdFlag = "--cwd"
const testLsLongFlag = "-la"
const testWorkspaceRepoDir = "/workspace/repo"

func TestRunCommandStopsParsingRcctlFlagsAtCommand(t *testing.T) {
	t.Parallel()

	command := newRunCommand(kubeconfig.NewFlags(), true)
	require.NoError(t, command.ParseFlags([]string{testNameFlag, testDevelopmentName, testAgentCommand, "--dangerously-bypass-approvals-and-sandbox", testTaskArgument}))
	require.Equal(t, testDevelopmentName, command.Flag("name").Value.String())
	require.Equal(t, []string{testAgentCommand, "--dangerously-bypass-approvals-and-sandbox", testTaskArgument}, command.Flags().Args())
}

func TestRunCommandAcceptsOptionalSeparator(t *testing.T) {
	t.Parallel()

	command := newRunCommand(kubeconfig.NewFlags(), true)
	require.NoError(t, command.ParseFlags([]string{testNameFlag, testDevelopmentName, "--", testAgentCommand, testTaskArgument}))
	require.Equal(t, []string{testAgentCommand, testTaskArgument}, command.Flags().Args())
}

func TestRunCommandAcceptsDetachFlag(t *testing.T) {
	t.Parallel()

	command := newRunCommand(kubeconfig.NewFlags(), true)
	require.NoError(t, command.ParseFlags([]string{"-d", testNameFlag, testDevelopmentName, "--", testAgentCommand, testTaskArgument}))

	detach := command.Flag("detach")
	require.NotNil(t, detach)
	assert.Equal(t, "d", detach.Shorthand)
	assert.Equal(t, "true", detach.Value.String())
}

func TestExecCommandAcceptsDetachFlag(t *testing.T) {
	t.Parallel()

	command := newRunCommand(kubeconfig.NewFlags(), false)
	err := command.ParseFlags([]string{"--detach", testDevelopmentName, "--", testAgentCommand, testTaskArgument})
	require.NoError(t, err)

	detach := command.Flag("detach")
	require.NotNil(t, detach)
	assert.Equal(t, "d", detach.Shorthand)
	assert.Equal(t, "true", detach.Value.String())
}

func TestRunAndExecCommandsExposeNPMRegistry(t *testing.T) {
	t.Parallel()

	for _, tty := range []bool{true, false} {
		command := newRunCommand(kubeconfig.NewFlags(), tty)
		require.NotNil(t, command.Flag("npm-registry"), "run and exec share the registry flag")
	}
}

func TestNPMRegistryRoutingMatchesWorkspaceLifetime(t *testing.T) {
	t.Parallel()

	registry := []corev1.EnvVar{
		{Name: workspaceclient.NPMRegistryEnvironmentName, Value: "https://registry.example.com/"},
		{Name: workspaceclient.CorepackRegistryEnvironmentName, Value: "https://registry.example.com"},
	}

	t.Run("ExistingWorkspace", func(t *testing.T) {
		t.Parallel()

		request := new(workspaceclient.RunRequest)
		processEnvironment := map[string]string{"OTHER": testEnvironmentValue}

		routeNPMRegistryEnvironment(false, request, processEnvironment, registry)

		assert.Empty(t, request.Env, "do not mutate an existing Workspace")
		assert.Equal(t, "https://registry.example.com/", processEnvironment[workspaceclient.NPMRegistryEnvironmentName], "set npm for this WorkspaceExec")
		assert.Equal(t, "https://registry.example.com", processEnvironment[workspaceclient.CorepackRegistryEnvironmentName], "set Corepack for this WorkspaceExec")
	})
	t.Run("TemporaryWorkspace", func(t *testing.T) {
		t.Parallel()

		request := new(workspaceclient.RunRequest)
		processEnvironment := map[string]string{
			workspaceclient.NPMRegistryEnvironmentName:      "caller-npm",
			workspaceclient.CorepackRegistryEnvironmentName: "caller-corepack",
			"npm_config_registry":                           "case-distinct",
			"OTHER":                                         testEnvironmentValue,
		}

		routeNPMRegistryEnvironment(true, request, processEnvironment, registry)

		assert.Equal(t, registry, request.Env, "put defaults on the temporary Workspace")
		assert.NotContains(t, processEnvironment, workspaceclient.NPMRegistryEnvironmentName, "do not shadow the temporary Workspace npm default")
		assert.NotContains(t, processEnvironment, workspaceclient.CorepackRegistryEnvironmentName, "do not shadow the temporary Workspace Corepack default")
		assert.Equal(t, "case-distinct", processEnvironment["npm_config_registry"], "leave case-only variants for existing Windows conflict detection")
		assert.Equal(t, testEnvironmentValue, processEnvironment["OTHER"], "preserve unrelated process environment")
	})
}

func TestNPMRegistryRoutingWithoutFlagLeavesEnvironmentUnchanged(t *testing.T) {
	t.Parallel()

	request := &workspaceclient.RunRequest{Env: []corev1.EnvVar{{Name: "WORKSPACE_DEFAULT", Value: testEnvironmentValue}}}
	processEnvironment := map[string]string{workspaceclient.NPMRegistryEnvironmentName: "caller-value"}

	routeNPMRegistryEnvironment(true, request, processEnvironment, nil)

	assert.Equal(t, []corev1.EnvVar{{Name: "WORKSPACE_DEFAULT", Value: testEnvironmentValue}}, request.Env, "preserve the request when the flag is absent")
	assert.Equal(t, map[string]string{workspaceclient.NPMRegistryEnvironmentName: "caller-value"}, processEnvironment, "preserve process environment when the flag is absent")
}

func TestRunCleanupFlagsAreExplicit(t *testing.T) {
	t.Parallel()

	command := newRunCommand(kubeconfig.NewFlags(), true)
	remove := command.Flag("rm")
	require.NotNil(t, remove)
	assert.Equal(t, "false", remove.DefValue, "--rm is an explicit override; runner resolves name and --retain defaults")
	assert.Nil(t, command.Flag("temporary"))
	assert.Nil(t, command.Flag("workspace"), "run always creates a new Workspace")
}

func TestExecRejectsWorkspaceCreationFlags(t *testing.T) {
	t.Parallel()

	for _, flag := range []string{"image", "size", "storage-class", "rm", "retain", "name", "temporary", "idle-timeout", "delete-after-suspended"} {
		t.Run(flag, func(t *testing.T) {
			t.Parallel()

			command := newRunCommand(kubeconfig.NewFlags(), false)
			err := command.ParseFlags([]string{"--" + flag, "value"})
			require.Error(t, err, "exec cannot provision a Workspace")
		})
	}
}

func TestRuntimePodFlagsOnlyCreateWorkspaces(t *testing.T) {
	t.Parallel()

	for _, flag := range []string{"pod-label", "pod-annotation", "priority-class"} {
		t.Run(flag, func(t *testing.T) {
			t.Parallel()
			assert.NotNil(t, newRunCommand(kubeconfig.NewFlags(), true).Flag(flag), "run exposes --%s for its new Workspace", flag)
			assert.Nil(t, newRunCommand(kubeconfig.NewFlags(), false).Flag(flag), "exec cannot change an existing runtime Pod")
		})
	}
}

func TestExecPreservesCommandArguments(t *testing.T) {
	t.Parallel()

	command := newRunCommand(kubeconfig.NewFlags(), false)
	require.NoError(t, command.ParseFlags([]string{"-it", testDevelopmentName, "--", "sh", "-c", "echo hello"}))
	assert.Equal(t, []string{testDevelopmentName, "--", "sh", "-c", "echo hello"}, command.Flags().Args())
	assert.Equal(t, "true", command.Flag("interactive").Value.String())
	assert.Equal(t, "true", command.Flag("tty").Value.String())
}

func TestExecRejectsMissingCommandBeforeConnecting(t *testing.T) {
	t.Parallel()

	command := newRunCommand(kubeconfig.NewFlags(), false)
	command.SetArgs([]string{testDevelopmentName, "--"})
	require.EqualError(t, command.Execute(), "exec requires WORKSPACE and COMMAND")
}

func TestProcessListItemsFiltersAndSortsOldestFirst(t *testing.T) {
	t.Parallel()

	processes := []workspaceclient.InventoryProcess{
		inventoryProcess("codex-new", "Running", nil, "codex"),
		inventoryProcess("process-old", "Running", nil, "codex"),
		inventoryProcess("process-filtered", "Running", nil, "shell"),
	}

	items := processListItems(processes, listOptions{agent: testAgentCommand, all: true})

	require.Len(t, items, 2, "retain only the selected agent type")
	assert.Equal(t, "codex-new", items[0].ID, "keep the inventory order")
	assert.Equal(t, "process-old", items[1].ID)
}

func inventoryProcess(id, phase string, exitCode *int32, agent string) workspaceclient.InventoryProcess {
	return workspaceclient.InventoryProcess{
		Target: workspaceclient.InventoryTarget{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: testDevelopmentName},
		ID:     id, Phase: phase, ExitCode: exitCode,
		Agent: agent,
	}
}

func TestProcessListAndGetCommandsExposeOutputFormats(t *testing.T) {
	t.Parallel()

	listCommand := newListCommand(kubeconfig.NewFlags())
	getCommand := newInspectCommand(kubeconfig.NewFlags())

	assert.Equal(t, "ps", listCommand.Name())
	require.NotNil(t, listCommand.Flag("output"), "list accepts an output format")
	require.NotNil(t, getCommand.Flag("output"), "get accepts a structured output format")
	require.NoError(t, getCommand.Args(getCommand, []string{"process-id"}), "get accepts exactly one process ID")
	require.Error(t, getCommand.Args(getCommand, nil), "get requires a process ID")
}

func TestSelectAgentCredentialsKeepsMixedWorkspaceSetAndSelectsCompatibleCredential(t *testing.T) {
	t.Parallel()

	const (
		customAgent      = "custom-agent"
		customCredential = "custom-credential"
	)

	scheme := runtime.NewScheme()
	require.NoError(t, configsv1alpha1.AddToScheme(scheme), "register config API types")
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&configsv1alpha1.AgentCredential{
			Name: customCredential, Namespace: testDevelopmentName,
			Spec: configsv1alpha1.AgentCredentialSpec{Agent: configsv1alpha1.AgentType(customAgent)},
		},
		&configsv1alpha1.AgentCredential{
			Name: testAgentCommand, Namespace: testDevelopmentName,
			Spec: configsv1alpha1.AgentCredentialSpec{Agent: configsv1alpha1.AgentTypeCodex},
		},
	).Build()

	names, selected, selectedType, err := selectAgentCredentials(
		context.Background(), kubeClient, testDevelopmentName, customAgent, []string{testAgentCommand, customCredential}, true,
	)
	require.NoError(t, err)
	assert.Equal(t, []string{testAgentCommand, customCredential}, names, "retain every explicitly granted Workspace credential")
	assert.Equal(t, customCredential, selected, "select the first credential compatible with the process command")
	assert.Equal(t, customAgent, selectedType, "derive the selected process credential type")
}

func TestSelectAgentCredentialsUsesExplicitCredentialForOrdinaryCommand(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, configsv1alpha1.AddToScheme(scheme), "register config API types")
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&configsv1alpha1.AgentCredential{
		Name: testAgentCommand, Namespace: testDevelopmentName,
		Spec: configsv1alpha1.AgentCredentialSpec{Agent: configsv1alpha1.AgentTypeCodex},
	}).Build()

	names, selected, selectedType, err := selectAgentCredentials(
		context.Background(), kubeClient, testDevelopmentName, "", []string{testAgentCommand}, true,
	)
	require.NoError(t, err)
	assert.Equal(t, []string{testAgentCommand}, names, "grant the explicitly selected credential to the Workspace")
	assert.Equal(t, testAgentCommand, selected, "attach the explicit credential to an ordinary process")
	assert.Equal(t, string(configsv1alpha1.AgentTypeCodex), selectedType, "derive process configuration from the credential")
}

func TestProcessListFiltersPhase(t *testing.T) {
	t.Parallel()

	zero := int32(0)
	processes := []workspaceclient.InventoryProcess{
		inventoryProcess("running", "Running", nil, ""),
		inventoryProcess("completed", "Exited", &zero, ""),
		inventoryProcess("stopped", "Stopped", nil, ""),
	}

	cases := map[string]struct {
		options listOptions
		want    []string
	}{
		"RunningByDefault": {listOptions{}, []string{"running"}},
		"All":              {listOptions{all: true}, []string{"running", "completed", "stopped"}},
		"ExplicitPhase":    {listOptions{phase: "succeeded"}, []string{"completed"}},
		"IDPrefix":         {listOptions{all: true, idPrefix: "sto"}, []string{"stopped"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ids := []string{}
			for _, process := range processListItems(processes, tc.options) {
				ids = append(ids, process.ID)
			}

			assert.Equal(t, tc.want, ids)
		})
	}
}

func TestExecutionCommandsRejectRemovedCredentialAlias(t *testing.T) {
	t.Parallel()

	for _, createWorkspace := range []bool{true, false} {
		cmd := newRunCommand(kubeconfig.NewFlags(), createWorkspace)
		err := cmd.ParseFlags([]string{"--dangerously-include-credentials", "credential"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown flag")
		require.NotNil(t, cmd.Flag("credential"))
	}
}

func TestRunRejectsConflictingRetentionBeforeConnecting(t *testing.T) {
	t.Parallel()

	command := newRunCommand(kubeconfig.NewFlags(), true)
	command.SetArgs([]string{testRemoveFlag, testRetainFlag, "--", testAgentCommand})
	require.ErrorContains(t, command.Execute(), "[rm retain]")
}

func TestRunLifecycleNotice(t *testing.T) {
	t.Parallel()

	workspace := &workspacesv1alpha1.Workspace{Name: testDevelopmentName}
	message := runLifecycleNotice(workspace)
	assert.Contains(t, message, "retention=Retain")
	assert.NotContains(t, message, "Warning", "named retention is a supported default")

	workspace.Spec.RetentionPolicy = workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit
	message = runLifecycleNotice(workspace)
	assert.Contains(t, message, "retention=DeleteAfterProcessesExit")
	assert.Contains(t, message, "owned storage will be deleted 5m")
	assert.Contains(t, message, "--retain to keep")
	assert.NotContains(t, message, "Warning")
}

func TestRunRejectsInvalidLifecycleBeforeConnecting(t *testing.T) {
	t.Parallel()

	command := newRunCommand(kubeconfig.NewFlags(), true)
	command.SetArgs([]string{"--delete-after-suspended=-1h", "--", testAgentCommand})
	require.EqualError(t, command.Execute(), "lifecycle durations must not be negative")
}

func TestRunFlagsToRetentionPolicy(t *testing.T) {
	t.Parallel()

	for _, scenario := range []struct {
		name   string
		flags  []string
		policy workspacesv1alpha1.WorkspaceRetentionPolicy
	}{
		{name: "default"},
		{name: "name does not override policy", flags: []string{testNameFlag, testDevelopmentName}},
		{name: "remove", flags: []string{testRemoveFlag}, policy: workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit},
		{name: "retain", flags: []string{testRetainFlag}, policy: workspacesv1alpha1.WorkspaceRetentionPolicyRetain},
		{name: "retain false uses default", flags: []string{"--retain=false"}},
		{name: "legacy rm false", flags: []string{"--rm=false"}, policy: workspacesv1alpha1.WorkspaceRetentionPolicyRetain},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()

			cmd := &cobra.Command{}
			options := runOptions{createWorkspace: true}
			addRunFlags(cmd, &options)
			require.NoError(t, cmd.ParseFlags(scenario.flags))
			request, err := options.targetRequest(cmd.Flags())
			require.NoError(t, err)
			assert.Equal(t, scenario.policy, request.RetentionPolicy)
		})
	}
}

func TestRunFlagsToWorkspaceClocks(t *testing.T) {
	t.Parallel()

	cmd := &cobra.Command{}
	options := runOptions{createWorkspace: true}
	addRunFlags(cmd, &options)
	require.NoError(t, cmd.ParseFlags([]string{"--idle-timeout=1h", "--delete-after-suspended=24h"}))
	request, err := options.targetRequest(cmd.Flags())
	require.NoError(t, err)
	assert.Equal(t, time.Hour, request.IdleTimeout.Duration)
	assert.Equal(t, 24*time.Hour, request.DeleteAfterSuspended.Duration)
}

func TestWaitWorkspaceReadyFailsFastWhenAdmissionRejectsWorkspace(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	workspace := &workspacesv1alpha1.Workspace{
		Name: testDevelopmentName, Namespace: "default",
		Status: workspacesv1alpha1.WorkspaceStatus{Conditions: []metav1.Condition{{
			Type:    workspacesv1alpha1.WorkspaceConditionReady,
			Status:  metav1.ConditionFalse,
			Reason:  workspacesv1alpha1.WorkspaceReasonAdmissionRejected,
			Message: `Workspace runtime Pod was rejected by the API server: pods "dev" is forbidden: violates PodSecurity "restricted:latest"`,
		}}},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace).Build()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	err := waitWorkspaceReady(ctx, kubeClient, workspace)

	require.Error(t, err)
	require.NotErrorIs(t, err, context.DeadlineExceeded, "the wait ends at once instead of waiting silently")
	assert.ErrorContains(t, err, "violates PodSecurity")
}

func TestRunCommandRuntimeClassAndResourceClaimFlags(t *testing.T) {
	t.Parallel()

	t.Run("exposes --runtime-class and --resource-claim on run", func(t *testing.T) {
		t.Parallel()

		cmd := newRunCommand(kubeconfig.NewFlags(), true)
		require.NoError(t, cmd.ParseFlags([]string{
			"--runtime-class=sysbox-runc",
			"--resource-claim=gpu=vgpu-4g",
			"--resource-claim=name=extra,claim=existing-claim",
			"--",
			testAgentCommand,
			testTaskArgument,
		}))

		assert.Equal(t, "sysbox-runc", cmd.Flag("runtime-class").Value.String())
		require.NotNil(t, cmd.Flag("resource-claim"))
		assert.Equal(t, []string{testAgentCommand, testTaskArgument}, cmd.Flags().Args())
	})

	t.Run("does not expose --runtime-class or --resource-claim on exec", func(t *testing.T) {
		t.Parallel()

		cmd := newRunCommand(kubeconfig.NewFlags(), false)
		assert.Nil(t, cmd.Flags().Lookup("runtime-class"))
		assert.Nil(t, cmd.Flags().Lookup("resource-claim"))
	})
}

func TestExecResolveArgsFlagOrders(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		argv          []string
		wantWorkspace string
		wantCwd       string
		wantCommand   []string
		wantErr       string
	}{
		{
			name:          "flags before workspace with dash",
			argv:          []string{testCwdFlag, testWorkspaceRepoDir, testDevelopmentName, "--", "ls", testLsLongFlag},
			wantWorkspace: testDevelopmentName,
			wantCwd:       testWorkspaceRepoDir,
			wantCommand:   []string{"ls", testLsLongFlag},
		},
		{
			name:          "flags after workspace with dash",
			argv:          []string{testDevelopmentName, testCwdFlag, testWorkspaceRepoDir, "--", "ls", testLsLongFlag},
			wantWorkspace: testDevelopmentName,
			wantCwd:       testWorkspaceRepoDir,
			wantCommand:   []string{"ls", testLsLongFlag},
		},
		{
			name:          "flags after workspace without dash keep remote flags",
			argv:          []string{testDevelopmentName, testCwdFlag, testWorkspaceRepoDir, "ls", testLsLongFlag},
			wantWorkspace: testDevelopmentName,
			wantCwd:       testWorkspaceRepoDir,
			wantCommand:   []string{"ls", testLsLongFlag},
		},
		{
			name:          "no flags without dash keeps remote flags",
			argv:          []string{testDevelopmentName, "ls", testLsLongFlag},
			wantWorkspace: testDevelopmentName,
			wantCommand:   []string{"ls", testLsLongFlag},
		},
		{
			name:          "dash before workspace skips second-stage flag parse",
			argv:          []string{"--", testDevelopmentName, "ls", testLsLongFlag},
			wantWorkspace: testDevelopmentName,
			wantCommand:   []string{"ls", testLsLongFlag},
		},
		{
			name:          "dash allows remote command starting with hyphen",
			argv:          []string{testDevelopmentName, "--", "-bash", "-l"},
			wantWorkspace: testDevelopmentName,
			wantCommand:   []string{"-bash", "-l"},
		},
		{
			name:    "unknown flag after workspace fails fast locally",
			argv:    []string{testDevelopmentName, "--does-not-exist", "--", "ls"},
			wantErr: "unknown flag: --does-not-exist",
		},
		{
			name:    "missing command after flags fails",
			argv:    []string{testDevelopmentName, testCwdFlag, testWorkspaceRepoDir},
			wantErr: "exec requires WORKSPACE and COMMAND",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cmd := newRunCommand(kubeconfig.NewFlags(), false)
			require.NoError(t, cmd.ParseFlags(tc.argv))

			ws, commandArgs, err := resolveExecArgs(cmd, cmd.Flags().Args())
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.wantWorkspace, ws)
			assert.Equal(t, tc.wantCwd, cmd.Flag("cwd").Value.String())
			assert.Equal(t, tc.wantCommand, commandArgs)
		})
	}

	t.Run("help flag after workspace renders help via Execute", func(t *testing.T) {
		t.Parallel()

		cmd := newRunCommand(kubeconfig.NewFlags(), false)
		cmd.SetArgs([]string{testDevelopmentName, "--help"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)

		require.NoError(t, cmd.Execute())
	})
}
