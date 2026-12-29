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
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/internal/rcctl/cli"
	workspaceclient "github.com/nekomeowww/rc/internal/rcctl/client/workspaces"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	clioutput "github.com/nekomeowww/rc/pkg/output"
)

const (
	testWorkspaceNamespace      = "development"
	testWorkspaceName           = "dev"
	testPersonalAgentCredential = "codex-personal"
	testTeamAgentCredential     = "codex-team"
	testWorkspaceCredential     = "github-ssh"
	testMountSource             = "source"
	testWorkspaceUID            = "workspace-uid"
	testWorktreeUID             = "worktree-uid"
	testWorktreeReadyReason     = "WorktreeReady"
	testWorkspaceReadyReason    = "WorkspaceReady"
	testReadyWorktreeName       = "ready"
	testReadyPVCName            = "ready-pvc"
)

func TestSetWorkspaceCredentialReferences(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, configsv1alpha1.AddToScheme(scheme), "register config API types")
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&configsv1alpha1.AgentCredential{Name: testPersonalAgentCredential, Namespace: testWorkspaceNamespace},
		&configsv1alpha1.AgentCredential{Name: testTeamAgentCredential, Namespace: testWorkspaceNamespace},
		&configsv1alpha1.Credential{Name: testWorkspaceCredential, Namespace: testWorkspaceNamespace},
	).Build()
	workspace := &workspacesv1alpha1.Workspace{Name: testWorkspaceName, Namespace: testWorkspaceNamespace}

	err := setWorkspaceCredentialReferences(
		context.Background(), kubeClient, workspace,
		[]string{testPersonalAgentCredential, testTeamAgentCredential}, []string{testWorkspaceCredential},
	)
	require.NoError(t, err, "attach existing credentials to a Workspace")

	assert.Equal(t, []workspacesv1alpha1.LocalReference{{Name: testPersonalAgentCredential}, {Name: testTeamAgentCredential}}, workspace.Spec.AgentCredentialRefs, "preserve AgentCredential order")
	assert.Equal(t, []workspacesv1alpha1.LocalReference{{Name: testWorkspaceCredential}}, workspace.Spec.CredentialRefs, "attach generic Credentials")
}

func TestSetWorkspaceCredentialReferencesRejectsMissingResource(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, configsv1alpha1.AddToScheme(scheme), "register config API types")
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).Build()

	t.Run("AgentCredential", func(t *testing.T) {
		t.Parallel()

		workspace := &workspacesv1alpha1.Workspace{Name: testWorkspaceName, Namespace: testWorkspaceNamespace}
		err := setWorkspaceCredentialReferences(context.Background(), kubeClient, workspace, []string{"missing"}, nil)

		require.Error(t, err, "reject a missing AgentCredential")
		require.ErrorContains(t, err, `get AgentCredential "missing"`, "identify the missing AgentCredential")
		assert.Empty(t, workspace.Spec.AgentCredentialRefs, "do not partially attach AgentCredentials")
	})

	t.Run("Credential", func(t *testing.T) {
		t.Parallel()

		workspace := &workspacesv1alpha1.Workspace{Name: testWorkspaceName, Namespace: testWorkspaceNamespace}
		err := setWorkspaceCredentialReferences(context.Background(), kubeClient, workspace, nil, []string{"missing"})

		require.Error(t, err, "reject a missing Credential")
		require.ErrorContains(t, err, `get Credential "missing"`, "identify the missing Credential")
		assert.Empty(t, workspace.Spec.CredentialRefs, "do not partially attach Credentials")
	})
}

func TestWorkspaceListItemsSortsByName(t *testing.T) {
	t.Parallel()

	items := workspaceListItems([]workspacesv1alpha1.Workspace{
		{Name: "zeta"},
		{Name: "alpha"},
	})

	require.Len(t, items, 2, "retain every Workspace")
	assert.Equal(t, "alpha", items[0].Name, "sort inventory by name")
	assert.Equal(t, "zeta", items[1].Name, "retain the second sorted Workspace")
}

func TestWorkspaceDetailShowsRetentionPolicy(t *testing.T) {
	t.Parallel()

	workspace := &workspacesv1alpha1.Workspace{
		Spec: workspacesv1alpha1.WorkspaceSpec{RetentionPolicy: workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit},
	}

	fields := workspaceDetailFields(workspace)

	assert.Contains(t, fields, clioutput.Field{Name: "Retention policy", Value: string(workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit)}, "expose automatic cleanup semantics")
}

func TestWorkspaceDetailShowsPublishedLifecycle(t *testing.T) {
	t.Parallel()

	deleteAt := metav1.NewTime(time.Date(2026, time.October, 7, 12, 0, 0, 0, time.UTC))
	workspace := &workspacesv1alpha1.Workspace{Status: workspacesv1alpha1.WorkspaceStatus{
		Lifecycle: &workspacesv1alpha1.WorkspaceLifecycleStatus{DeleteAt: &deleteAt, ActiveExecutions: 2},
	}}

	fields := workspaceDetailFields(workspace)

	assert.Contains(t, fields, clioutput.Field{Name: "Active executions", Value: int32(2)}, "show the controller's active count")
	assert.Contains(t, fields, clioutput.Field{Name: "Delete at", Value: clioutput.Timestamp(deleteAt)}, "show the published deadline")
	assert.Contains(t, fields, clioutput.Field{Name: "Idle suspend at", Value: "-"}, "show an absent deadline")
}

func TestWorkspaceCreateNPMRegistryWritesWorkspaceEnvironment(t *testing.T) {
	t.Parallel()

	workspace := &workspacesv1alpha1.Workspace{}

	err := applyWorkspaceNPMRegistry(workspace, "http://verdaccio.rc-system.svc.cluster.local:4873")
	require.NoError(t, err, "apply a valid npm registry")
	assert.Equal(t, []corev1.EnvVar{
		{Name: "NPM_CONFIG_REGISTRY", Value: "http://verdaccio.rc-system.svc.cluster.local:4873/"},
		{Name: "COREPACK_NPM_REGISTRY", Value: "http://verdaccio.rc-system.svc.cluster.local:4873"},
	}, workspace.Spec.Env, "store registry defaults in Workspace spec.env")

	command := newCreateCommand(kubeconfig.NewFlags())
	require.NotNil(t, command.Flag("npm-registry"), "workspace create exposes the convenience flag")
}

func TestWorkspaceDetailShowsEnvironmentVariableNames(t *testing.T) {
	t.Parallel()

	workspace := &workspacesv1alpha1.Workspace{Spec: workspacesv1alpha1.WorkspaceSpec{Env: []corev1.EnvVar{
		{Name: "NPM_CONFIG_REGISTRY", Value: "https://registry.example.com/"},
		{Name: "FROM_SECRET", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{Key: "value"}}},
	}}}

	fields := workspaceDetailFields(workspace)

	assert.Contains(t, fields, clioutput.Field{Name: "Environment variables", Value: "NPM_CONFIG_REGISTRY, FROM_SECRET"}, "show names without exposing values")
}

func TestWorkspaceDetailListsEnvironmentsAndPinnedRevisions(t *testing.T) {
	t.Parallel()

	workspace := &workspacesv1alpha1.Workspace{
		Spec: workspacesv1alpha1.WorkspaceSpec{Environments: []workspacesv1alpha1.WorkspaceEnvironmentReference{
			{Name: "ubuntu-dev"},
			{Name: "py", Default: true},
		}},
		Status: workspacesv1alpha1.WorkspaceStatus{Environments: []workspacesv1alpha1.PinnedEnvironment{{
			Name:            "ubuntu-dev",
			Revision:        4,
			Materialization: workspacesv1alpha1.EnvironmentMaterializationClone,
		}}},
	}

	fields := workspaceDetailFields(workspace)

	assert.Contains(t, fields, clioutput.Field{Name: "Environments", Value: "ubuntu-dev, py (default)"}, "list entries and mark the default")
	assert.Contains(t, fields, clioutput.Field{Name: "Pinned environments", Value: "ubuntu-dev@4 (Clone)"}, "show each pinned revision and how it was materialized")
	assert.Contains(t, workspaceDetailFields(&workspacesv1alpha1.Workspace{}), clioutput.Field{Name: "Environments", Value: "-"})
}

const testServicesField = "Services"

func TestWorkspaceDetailListsServices(t *testing.T) {
	t.Parallel()

	workspace := &workspacesv1alpha1.Workspace{Spec: workspacesv1alpha1.WorkspaceSpec{Services: []workspacesv1alpha1.WorkspaceService{
		{
			Name:    "agent",
			Command: []string{"device-agent", "serve"},
			Env: []corev1.EnvVar{
				{Name: "TOKEN", Value: "must-not-appear"},
			},
		},
		{
			Name:    "proxy",
			Command: []string{"proxy"},
		},
	}}}

	assert.Contains(t, workspaceDetailFields(workspace), clioutput.Field{Name: testServicesField, Value: "agent (device-agent serve), proxy (proxy)"}, "list names and commands without env values")
	assert.Contains(t, workspaceDetailFields(&workspacesv1alpha1.Workspace{}), clioutput.Field{Name: testServicesField, Value: "-"})
}

func TestWorkspaceListTableUsesHumanAgeAndWideMetadata(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.September, 3, 12, 0, 0, 0, time.UTC)
	table := workspaceListTable([]workspacesv1alpha1.Workspace{{
		Name: testWorkspaceName, CreationTimestamp: metav1.NewTime(now.Add(-2 * time.Hour)),
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState:    workspacesv1alpha1.WorkspaceDesiredStateRunning,
			RetentionPolicy: workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit,
		},
	}}, now)

	require.Len(t, table.Rows, 1, "create one row per Workspace")
	assert.Equal(t, "120m", table.Rows[0][7], "use a compact Kubernetes-style age")
	assert.Equal(t, workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit, table.Rows[0][3], "show effective retention")
	assert.True(t, table.Columns[3].Wide, "keep retention metadata in wide output")
}

func TestWorkspaceListAndGetCommandsExposeOutputFormats(t *testing.T) {
	t.Parallel()

	listCommand := newListCommand(kubeconfig.NewFlags())
	getCommand := newGetCommand(kubeconfig.NewFlags())

	assert.Contains(t, listCommand.Aliases, "ls", "offer the conventional list alias")
	require.NotNil(t, listCommand.Flag("output"), "list accepts an output format")
	require.NotNil(t, getCommand.Flag("output"), "get accepts a structured output format")
	require.NoError(t, getCommand.Args(getCommand, []string{testWorkspaceName}), "get accepts exactly one Workspace name")
	require.Error(t, getCommand.Args(getCommand, nil), "get requires a Workspace name")
}

func TestWorkspaceMountRepositoryAcceptsRepeatedAndCommaSeparatedAccessModes(t *testing.T) {
	t.Parallel()

	mountCommand := newMountCommand(kubeconfig.NewFlags())
	repositoryCommand, _, err := mountCommand.Find([]string{"repo"})
	require.NoError(t, err, "find the Repository mount command")
	require.NoError(t, repositoryCommand.ParseFlags([]string{
		"--access-mode", "ReadWriteOnce,ReadOnlyMany",
		"--access-mode", "ReadWriteMany,ReadWriteOncePod",
	}), "parse repeated and comma-separated access modes")

	values, err := repositoryCommand.Flags().GetStringSlice("access-mode")
	require.NoError(t, err, "read parsed access modes")

	modes, err := cli.ParseAccessModes(values)
	require.NoError(t, err, "validate every supported access mode")
	assert.Equal(t, []corev1.PersistentVolumeAccessMode{
		corev1.ReadWriteOnce,
		corev1.ReadOnlyMany,
		corev1.ReadWriteMany,
		corev1.ReadWriteOncePod,
	}, modes, "preserve repeated and comma-separated access mode order")
}

func TestGeneratedWorkspaceWorktreeAccessModes(t *testing.T) {
	t.Parallel()

	workspace := &workspacesv1alpha1.Workspace{Name: testWorkspaceName, Namespace: testWorkspaceNamespace}
	repository := &repositoriesv1alpha1.Repository{
		Name: "rc", Namespace: testWorkspaceNamespace,
	}

	t.Run("ReadWriteOnce", func(t *testing.T) {
		t.Parallel()

		worktree := generatedWorkspaceWorktree(workspace, repository, "rc", []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce})

		require.NotNil(t, worktree.Spec.Storage, "create a storage override for an explicit access mode")
		assert.Equal(t, []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, worktree.Spec.Storage.AccessModes, "request a single-node writable child PVC")
		assert.Empty(t, worktree.Spec.Storage.StorageClassName, "inherit the Repository StorageClass")
		assert.Nil(t, worktree.Spec.Storage.Size, "inherit the Repository size")
	})

	t.Run("Multiple", func(t *testing.T) {
		t.Parallel()

		modes := []corev1.PersistentVolumeAccessMode{corev1.ReadOnlyMany, corev1.ReadWriteMany}
		worktree := generatedWorkspaceWorktree(workspace, repository, "rc", modes)

		require.NotNil(t, worktree.Spec.Storage, "create a storage override for explicit access modes")
		assert.Equal(t, modes, worktree.Spec.Storage.AccessModes, "write every requested access mode to the generated Worktree")
	})

	t.Run("InheritSourceAccessModes", func(t *testing.T) {
		t.Parallel()

		worktree := generatedWorkspaceWorktree(workspace, repository, "rc", nil)

		assert.Nil(t, worktree.Spec.Storage, "omit the override so the Worktree controller plans from the actual source PVC")
	})
}

func TestWorkspaceMountRepositoryRejectsInvalidAccessMode(t *testing.T) {
	t.Parallel()

	cmd := newMountCommand(kubeconfig.NewFlags())

	err := mountRepository(cmd, kubeconfig.NewFlags(), "rc", mountOptions{accessModes: []string{"SingleNodeWriter"}})

	require.Error(t, err, "reject an unsupported access mode")
	assert.EqualError(t, err, `unsupported --access-mode "SingleNodeWriter"`)
}

func TestApplyWorkspaceMountValidatesConflictsBeforeStoppingProcesses(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	scheme := runtime.NewScheme()
	requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")

	workspace := &workspacesv1alpha1.Workspace{
		Name: testWorkspaceName, Namespace: testWorkspaceNamespace,
		Spec: workspacesv1alpha1.WorkspaceSpec{Mounts: []workspacesv1alpha1.WorkspaceMount{{
			Name: testMountSource, Path: testMountSource, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: testMountSource},
		}}},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace).Build()
	stopCalls := 0

	_, err := applyWorkspaceMounts(context.Background(), kubeClient, types.NamespacedName{
		Name: workspace.Name, Namespace: workspace.Namespace,
	}, []workspacesv1alpha1.WorkspaceMount{{
		Name: testMountSource, Path: "other", WorktreeRef: &workspacesv1alpha1.LocalReference{Name: "other"},
	}}, func(context.Context, *workspacesv1alpha1.Workspace) ([]string, error) {
		stopCalls++
		return []string{"process"}, nil
	})

	requirements.Error(err, "reject a duplicate mount name")
	require.ErrorContains(t, err, "already exists", "identify the mount conflict")
	assertions.Zero(stopCalls, "do not stop processes before validation succeeds")

	persisted := new(workspacesv1alpha1.Workspace)
	requirements.NoError(kubeClient.Get(context.Background(), types.NamespacedName{
		Name: workspace.Name, Namespace: workspace.Namespace,
	}, persisted), "read Workspace after rejected mount")
	assertions.Len(persisted.Spec.Mounts, 1, "leave Workspace topology unchanged")
}

func TestWorkspaceReadyForGenerationRejectsStaleReadyCondition(t *testing.T) {
	t.Parallel()

	workspace := &workspacesv1alpha1.Workspace{
		Generation: 2,
		Status: workspacesv1alpha1.WorkspaceStatus{
			ObservedGeneration: 1,
			Conditions: []metav1.Condition{
				{
					Type:               workspacesv1alpha1.WorkspaceConditionReady,
					Status:             metav1.ConditionTrue,
					ObservedGeneration: 1,
					Reason:             testWorkspaceReadyReason,
				},
			},
		},
	}

	assert.NotEqual(t, workspaceclient.ReadinessReady, workspaceclient.ClassifyReadiness(workspace, 2).State, "reject Ready=True from the previous topology")
	workspace.Status.ObservedGeneration = 2
	assert.NotEqual(t, workspaceclient.ReadinessReady, workspaceclient.ClassifyReadiness(workspace, 2).State, "also require the Ready condition to observe the topology")
	workspace.Status.Conditions[0].ObservedGeneration = 2
	assert.Equal(t, workspaceclient.ReadinessReady, workspaceclient.ClassifyReadiness(workspace, 2).State, "accept Ready=True for the requested topology")
}

func TestApplyWorktreeMountValidatesWorktreeBeforeStoppingProcesses(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	scheme := runtime.NewScheme()
	requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")
	requirements.NoError(repositoriesv1alpha1.AddToScheme(scheme), "register Repository API types")

	workspace := &workspacesv1alpha1.Workspace{Name: testWorkspaceName, Namespace: testWorkspaceNamespace}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace).Build()
	stopCalls := 0

	_, err := applyWorktreeMounts(context.Background(), kubeClient, workspace, workspace.Namespace, []string{testMissingWorktree}, mountOptions{},
		func(context.Context, *workspacesv1alpha1.Workspace) ([]string, error) {
			stopCalls++
			return []string{"process"}, nil
		})

	requirements.Error(err, "reject a missing Worktree")
	require.ErrorContains(t, err, "get Worktree", "identify Worktree lookup failure")
	assertions.Zero(stopCalls, "do not stop processes before Worktree validation succeeds")
}

func TestApplyWorkspaceMountValidatesPathBeforeStoppingProcesses(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")

	workspace := &workspacesv1alpha1.Workspace{Name: testWorkspaceName, Namespace: testWorkspaceNamespace}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace).Build()
	stopCalls := 0

	_, err := applyWorkspaceMounts(context.Background(), kubeClient, types.NamespacedName{Name: workspace.Name, Namespace: workspace.Namespace},
		[]workspacesv1alpha1.WorkspaceMount{{Name: "invalid", Path: "/absolute", WorktreeRef: &workspacesv1alpha1.LocalReference{Name: "tree"}}},
		func(context.Context, *workspacesv1alpha1.Workspace) ([]string, error) {
			stopCalls++
			return nil, nil
		})

	require.Error(t, err, "reject an invalid mount path")
	assert.Zero(t, stopCalls, "do not stop processes before path validation succeeds")
}

func TestValidateWorkspaceMountRejectsInvalidPaths(t *testing.T) {
	t.Parallel()

	workspace := &workspacesv1alpha1.Workspace{
		Name:      testWorkspaceName,
		Namespace: testWorkspaceNamespace,
	}

	const mountWorktree = "mount-tree"

	for _, badPath := range []string{
		"",
		".",
		"..",
		"../escape",
		`..\..\escape`,
		`a\b`,
		"/absolute",
		"C:escape",
		"C:/escape",
		"a\x00b",
	} {
		err := validateWorkspaceMount(workspace, workspacesv1alpha1.WorkspaceMount{
			Name: "invalid",
			Path: badPath,
			WorktreeRef: &workspacesv1alpha1.LocalReference{
				Name: mountWorktree,
			},
		})
		require.Error(t, err, "path %q", badPath)
	}

	require.NoError(t, validateWorkspaceMount(workspace, workspacesv1alpha1.WorkspaceMount{
		Name: "valid",
		Path: "repos/api",
		WorktreeRef: &workspacesv1alpha1.LocalReference{
			Name: mountWorktree,
		},
	}))
}

func TestApplyWorktreeMountValidatesReadyBeforeStoppingProcesses(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme), "register Repository API types")

	workspace := &workspacesv1alpha1.Workspace{Name: testWorkspaceName, Namespace: testWorkspaceNamespace, UID: testWorkspaceUID}
	worktree := &repositoriesv1alpha1.Worktree{Name: "not-ready", Namespace: testWorkspaceNamespace}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace, worktree).Build()
	stopCalls := 0

	_, err := applyWorktreeMounts(context.Background(), kubeClient, workspace, workspace.Namespace, []string{worktree.Name}, mountOptions{},
		func(context.Context, *workspacesv1alpha1.Workspace) ([]string, error) {
			stopCalls++
			return nil, nil
		})

	require.Error(t, err, "reject a Worktree without a ready child volume")
	require.ErrorContains(t, err, "is not Ready", "identify Worktree readiness")
	assert.Zero(t, stopCalls, "do not stop processes before Worktree readiness validation succeeds")
}

func TestApplyWorktreeMountWithActiveWriterPersistsIntentAndReportsWriter(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme), "register Repository API types")
	require.NoError(t, coordinationv1.AddToScheme(scheme), "register coordination API types")

	workspace := &workspacesv1alpha1.Workspace{Name: testWorkspaceName, Namespace: testWorkspaceNamespace, UID: testWorkspaceUID}
	worktree := &repositoriesv1alpha1.Worktree{
		Name: "in-use", Namespace: testWorkspaceNamespace, UID: testWorktreeUID, Generation: 1,
		Status: repositoriesv1alpha1.WorktreeStatus{ObservedGeneration: 1, VolumeClaimName: "in-use-pvc", Conditions: []metav1.Condition{{
			Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue, ObservedGeneration: 1, Reason: testWorktreeReadyReason,
		}}},
	}
	writer := holdset.Holder{Kind: worktreeobj.KindWorktreeExec, Name: "other-writer", UID: "other-writer-uid", Mode: worktreeobj.Write}
	require.NoError(t, holdset.Encode(worktree, worktreeobj.HoldersAnnotation, holdset.State{Holders: []holdset.Holder{writer}}))
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace, worktree).Build()

	result, err := applyWorktreeMounts(context.Background(), kubeClient, workspace, workspace.Namespace, []string{worktree.Name}, mountOptions{},
		func(context.Context, *workspacesv1alpha1.Workspace) ([]string, error) {
			return nil, nil
		})

	// Admission is asynchronous: the Workspace controller reports the conflict
	// as Ready=False WorktreeInUse and mounts once the writer releases it.
	require.NoError(t, err)
	assert.Equal(t, []string{"WorktreeExec/other-writer"}, result.writers, "identify the active writer for the hint")

	persisted := new(workspacesv1alpha1.Workspace)
	require.NoError(t, kubeClient.Get(context.Background(), client.ObjectKeyFromObject(workspace), persisted))
	require.Len(t, persisted.Spec.Mounts, 1, "persist mount intent")

	leases := new(coordinationv1.LeaseList)
	require.NoError(t, kubeClient.List(context.Background(), leases))
	assert.Empty(t, leases.Items, "rcctl takes no reservation")
}

func TestApplyWorktreeMountRejectsStaleReadyBeforeStoppingProcesses(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme), "register Repository API types")

	workspace := &workspacesv1alpha1.Workspace{Name: testWorkspaceName, Namespace: testWorkspaceNamespace, UID: testWorkspaceUID}
	worktree := &repositoriesv1alpha1.Worktree{
		Name: "stale-ready", Namespace: testWorkspaceNamespace, UID: testWorktreeUID, Generation: 2,
		Status: repositoriesv1alpha1.WorktreeStatus{ObservedGeneration: 1, VolumeClaimName: "stale-pvc", Conditions: []metav1.Condition{{
			Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue, ObservedGeneration: 1, Reason: testWorktreeReadyReason,
		}}},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace, worktree).Build()
	stopCalls := 0

	_, err := applyWorktreeMounts(context.Background(), kubeClient, workspace, workspace.Namespace, []string{worktree.Name}, mountOptions{},
		func(context.Context, *workspacesv1alpha1.Workspace) ([]string, error) {
			stopCalls++
			return nil, nil
		})

	require.Error(t, err, "reject Ready=True from an older Worktree generation")
	require.ErrorContains(t, err, "is not Ready", "identify stale Worktree readiness")
	assert.Zero(t, stopCalls, "do not stop processes for stale Worktree status")
}

func TestApplyWorkspaceMountPreservesPartiallyStoppedProcesses(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme), "register Repository API types")
	require.NoError(t, coordinationv1.AddToScheme(scheme), "register coordination API types")

	workspace := &workspacesv1alpha1.Workspace{Name: testWorkspaceName, Namespace: testWorkspaceNamespace, UID: testWorkspaceUID, Spec: workspacesv1alpha1.WorkspaceSpec{OS: corev1.Windows}}
	worktree := &repositoriesv1alpha1.Worktree{
		Name: testReadyWorktreeName, Namespace: testWorkspaceNamespace, UID: testWorktreeUID,
		Status: repositoriesv1alpha1.WorktreeStatus{VolumeClaimName: testReadyPVCName, Conditions: []metav1.Condition{{
			Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue, Reason: testWorktreeReadyReason,
		}}},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace, worktree).Build()
	stopErr := errors.New("second process could not stop")

	result, err := applyWorkspaceMounts(context.Background(), kubeClient, types.NamespacedName{Name: workspace.Name, Namespace: workspace.Namespace},
		[]workspacesv1alpha1.WorkspaceMount{{Name: testReadyWorktreeName, Path: testReadyWorktreeName, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name}}},
		func(context.Context, *workspacesv1alpha1.Workspace) ([]string, error) {
			return []string{"first-process"}, stopErr
		})

	require.ErrorIs(t, err, stopErr)
	assert.Equal(t, []string{"first-process"}, result.stoppedProcesses, "preserve successful stops for caller reporting")

	persisted := new(workspacesv1alpha1.Workspace)
	require.NoError(t, kubeClient.Get(context.Background(), client.ObjectKeyFromObject(workspace), persisted))
	assert.Empty(t, persisted.Spec.Mounts, "roll back topology when process shutdown is incomplete")
}

func TestApplyWorkspaceMountPersistsIntentBeforeStoppingProcesses(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme), "register Repository API types")
	require.NoError(t, coordinationv1.AddToScheme(scheme), "register coordination API types")

	workspace := &workspacesv1alpha1.Workspace{Name: testWorkspaceName, Namespace: testWorkspaceNamespace, UID: testWorkspaceUID}
	worktree := &repositoriesv1alpha1.Worktree{
		Name: testReadyWorktreeName, Namespace: testWorkspaceNamespace, UID: testWorktreeUID,
		Status: repositoriesv1alpha1.WorktreeStatus{VolumeClaimName: testReadyPVCName, Conditions: []metav1.Condition{{
			Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue, Reason: testWorktreeReadyReason,
		}}},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace, worktree).Build()
	mount := workspacesv1alpha1.WorkspaceMount{Name: worktree.Name, Path: worktree.Name, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name}}

	_, err := applyWorkspaceMounts(context.Background(), kubeClient, client.ObjectKeyFromObject(workspace), []workspacesv1alpha1.WorkspaceMount{mount},
		func(ctx context.Context, current *workspacesv1alpha1.Workspace) ([]string, error) {
			leases := new(coordinationv1.LeaseList)
			require.NoError(t, kubeClient.List(ctx, leases))
			assert.Empty(t, leases.Items, "rcctl takes no reservation; the controller admits the writer")

			persisted := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted))
			assert.Equal(t, []workspacesv1alpha1.WorkspaceMount{mount}, persisted.Spec.Mounts, "persist topology intent before stopping processes")

			return nil, nil
		})

	require.NoError(t, err)
}

func TestApplyHotWorktreeMountDoesNotStopProcesses(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
	require.NoError(t, coordinationv1.AddToScheme(scheme))

	workspace := &workspacesv1alpha1.Workspace{
		Name: testWorkspaceName, Namespace: testWorkspaceNamespace, UID: testWorkspaceUID,
	}
	worktree := &repositoriesv1alpha1.Worktree{
		Name: testReadyWorktreeName, Namespace: testWorkspaceNamespace, UID: testWorktreeUID,
		Status: repositoriesv1alpha1.WorktreeStatus{VolumeClaimName: testReadyPVCName, Conditions: []metav1.Condition{{
			Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue, Reason: testWorktreeReadyReason,
		}}},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace, worktree).Build()
	mount := workspacesv1alpha1.WorkspaceMount{Name: worktree.Name, Path: worktree.Name, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name}}
	stopCalls := 0
	result, err := applyWorkspaceMounts(context.Background(), kubeClient, client.ObjectKeyFromObject(workspace), []workspacesv1alpha1.WorkspaceMount{mount},
		func(context.Context, *workspacesv1alpha1.Workspace) ([]string, error) {
			stopCalls++
			return nil, nil
		})
	require.NoError(t, err)
	assert.Zero(t, stopCalls, "hot mounting keeps running WorkspaceExecs")
	assert.Equal(t, []workspacesv1alpha1.WorkspaceMount{mount}, result.workspace.Spec.Mounts)
}

func TestWaitEndsWithPendingMountWhenWorktreeIsInUse(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	workspace := &workspacesv1alpha1.Workspace{
		Name: testWorkspaceName, Namespace: testWorkspaceNamespace, UID: testWorkspaceUID, Generation: 3,
		Status: workspacesv1alpha1.WorkspaceStatus{ObservedGeneration: 3, Conditions: []metav1.Condition{{
			Type: workspacesv1alpha1.WorkspaceConditionReady, Status: metav1.ConditionFalse, ObservedGeneration: 3,
			Reason: reasonWorktreeInUse, Message: "Worktree code is held for writing by WorktreeExec/build",
		}}},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace).Build()

	err := waitWorkspaceGenerationReady(t.Context(), kubeClient, workspace, 3, nil)

	// The mount is accepted; its admission waits for the other writer.
	var inUse *worktreeInUseError

	require.ErrorAs(t, err, &inUse)
	assert.Contains(t, inUse.message, "WorktreeExec/build")
}

func TestWaitFailsFastWhenAdmissionRejectsWorkspace(t *testing.T) {
	t.Parallel()

	const quota = `Workspace runtime Pod was rejected by the API server: pods "dev" is forbidden: exceeded quota: compute`

	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	workspace := &workspacesv1alpha1.Workspace{
		Name:       testWorkspaceName,
		Namespace:  testWorkspaceNamespace,
		UID:        testWorkspaceUID,
		Generation: 3,
		Status: workspacesv1alpha1.WorkspaceStatus{
			ObservedGeneration: 3,
			Conditions: []metav1.Condition{{
				Type:               workspacesv1alpha1.WorkspaceConditionReady,
				Status:             metav1.ConditionFalse,
				ObservedGeneration: 3,
				Reason:             workspacesv1alpha1.WorkspaceReasonAdmissionRejected,
				Message:            quota,
			}},
		},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace).Build()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	err := waitWorkspaceGenerationReady(ctx, kubeClient, workspace, 3, nil)

	require.Error(t, err)
	require.NotErrorIs(t, err, context.DeadlineExceeded, "the wait ends at once instead of waiting silently")
	require.ErrorContains(t, err, "exceeded quota: compute")
	assert.ErrorContains(t, err, "rc keeps retrying")
}

func TestWorkspaceDetailShowsRuntimePodMetadataAndPriority(t *testing.T) {
	t.Parallel()

	workspace := &workspacesv1alpha1.Workspace{Spec: workspacesv1alpha1.WorkspaceSpec{
		PriorityClassName: "workspace-high",
		PodMetadata: &workspacesv1alpha1.WorkspacePodMetadata{
			Labels: map[string]string{
				"example.com/tenant": "team-a",
				"billing":            "enabled",
			},
			Annotations: map[string]string{"karpenter.sh/do-not-disrupt": "true"},
		},
	}}

	fields := workspaceDetailFields(workspace)

	assert.Contains(t, fields, clioutput.Field{Name: "Priority class", Value: "workspace-high"})
	assert.Contains(t, fields, clioutput.Field{Name: "Pod labels", Value: "billing=enabled, example.com/tenant=team-a"}, "sort labels by key")
	assert.Contains(t, fields, clioutput.Field{Name: "Pod annotations", Value: "karpenter.sh/do-not-disrupt=true"})
	assert.Equal(t, "-", podMetadataSummary(nil), "show absent metadata")

	command := newCreateCommand(kubeconfig.NewFlags())
	for _, flagName := range []string{"pod-label", "pod-annotation", "priority-class"} {
		assert.NotNil(t, command.Flag(flagName), "workspace create exposes --%s", flagName)
	}
}

func TestWorkspaceCreateRejectsInvalidLabelsAndComputeBeforeConnecting(t *testing.T) {
	t.Parallel()

	for name, arguments := range map[string][]string{
		"reserved label":    {"--label", "workspaces.rc.ayaka.io/workspace=other"},
		"invalid cpu":       {"--cpu", "fast"},
		"limit below cpu":   {"--cpu", "2", "--cpu-limit", "1"},
		"invalid memory":    {"--memory", "0"},
		"label without key": {"-l", "=value"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			command := newCreateCommand(kubeconfig.NewFlags())
			command.SetArgs(append([]string{testWorkspaceName}, arguments...))
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)

			err := command.Execute()

			require.Error(t, err)
			assert.NotContains(t, err.Error(), "unknown", "register the flag")
			assert.Regexp(t, `--(label|cpu|memory)|cpu limit`, err.Error(), "fail on the flag, not on the cluster connection")
		})
	}
}

func TestWorkspaceCreateRejectsUnsupportedHyperVFlagsBeforeConnecting(t *testing.T) {
	t.Parallel()

	baseArgs := []string{
		testWorkspaceName,
		"--os",
		"windows",
		"--node-selector",
		"virtual-kubelet.io/provider=hyperv",
	}

	cases := map[string]struct {
		extraArgs []string
		wantMatch string
	}{
		"environment flag": {
			extraArgs: []string{"--env", "dev"},
			wantMatch: `hyper-v VM Workspaces do not support --env`,
		},
		"size flag": {
			extraArgs: []string{"--size", "20Gi"},
			wantMatch: `hyper-v VM Workspaces use differencing VHDX storage`,
		},
		"storage-class flag": {
			extraArgs: []string{"--storage-class", "smb-sc"},
			wantMatch: `hyper-v VM Workspaces use differencing VHDX storage`,
		},
		"docker flag": {
			extraArgs: []string{"--docker"},
			wantMatch: `hyper-v VM Workspaces do not support --docker`,
		},
		"warm-pool flag": {
			extraArgs: []string{"--warm-pool", "pool"},
			wantMatch: `hyper-v VM Workspaces do not support --warm-pool`,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			command := newCreateCommand(kubeconfig.NewFlags())
			command.SetArgs(append(append([]string{}, baseArgs...), tc.extraArgs...))
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)

			err := command.Execute()

			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantMatch)
		})
	}
}

// conflictOnFirstWorkspaceUpdate changes the stored Workspace before the
// first Update reaches the fake API server, the way a controller writing a
// finalizer or an annotation between rcctl's read and write does, so that
// Update fails with a real optimistic-concurrency conflict.
func conflictOnFirstWorkspaceUpdate(t *testing.T, label string) (interceptor.Funcs, *int) {
	t.Helper()

	updates := 0

	return interceptor.Funcs{Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
		if _, ok := obj.(*workspacesv1alpha1.Workspace); ok {
			updates++
			if updates == 1 {
				concurrent := new(workspacesv1alpha1.Workspace)
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(obj), concurrent), "read Workspace for the concurrent writer")
				concurrent.Labels = map[string]string{label: "true"}
				require.NoError(t, c.Update(ctx, concurrent), "write Workspace as the concurrent writer")
			}
		}

		return c.Update(ctx, obj, opts...)
	}}, &updates
}

func TestApplyWorkspaceMountRetriesUpdateConflicts(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	scheme := runtime.NewScheme()
	requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")
	requirements.NoError(repositoriesv1alpha1.AddToScheme(scheme), "register Repository API types")

	workspace := &workspacesv1alpha1.Workspace{Name: testWorkspaceName, Namespace: testWorkspaceNamespace, UID: testWorkspaceUID}
	worktree := &repositoriesv1alpha1.Worktree{
		Name: testReadyWorktreeName, Namespace: testWorkspaceNamespace, UID: testWorktreeUID,
		Status: repositoriesv1alpha1.WorktreeStatus{VolumeClaimName: testReadyPVCName, Conditions: []metav1.Condition{{
			Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue, Reason: testWorktreeReadyReason,
		}}},
	}
	funcs, updates := conflictOnFirstWorkspaceUpdate(t, "concurrent")
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace, worktree).WithInterceptorFuncs(funcs).Build()
	mount := workspacesv1alpha1.WorkspaceMount{Name: worktree.Name, Path: worktree.Name, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name}}

	result, err := applyWorkspaceMounts(t.Context(), kubeClient, client.ObjectKeyFromObject(workspace), []workspacesv1alpha1.WorkspaceMount{mount},
		func(context.Context, *workspacesv1alpha1.Workspace) ([]string, error) {
			return nil, nil
		})

	requirements.NoError(err, "retry the mount after an update conflict")
	assertions.Equal(2, *updates, "write the Workspace again after the conflict")

	persisted := new(workspacesv1alpha1.Workspace)
	requirements.NoError(kubeClient.Get(t.Context(), client.ObjectKeyFromObject(workspace), persisted), "read Workspace after mount")
	assertions.Equal([]workspacesv1alpha1.WorkspaceMount{mount}, persisted.Spec.Mounts, "persist the mount")
	assertions.Equal("true", persisted.Labels["concurrent"], "keep the concurrent writer's change")
	assertions.Equal(persisted.Generation, result.workspace.Generation, "wait for the generation that holds the mount")
}

func TestRemoveWorkspaceMountRetriesUpdateConflicts(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	scheme := runtime.NewScheme()
	requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")

	const keptName = "kept"

	kept := workspacesv1alpha1.WorkspaceMount{Name: keptName, Path: keptName, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: keptName}}
	workspace := &workspacesv1alpha1.Workspace{
		Name: testWorkspaceName, Namespace: testWorkspaceNamespace,
		Spec: workspacesv1alpha1.WorkspaceSpec{Mounts: []workspacesv1alpha1.WorkspaceMount{
			{Name: testMountSource, Path: testMountSource, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: testMountSource}},
			kept,
		}},
	}
	funcs, updates := conflictOnFirstWorkspaceUpdate(t, "concurrent")
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace).WithInterceptorFuncs(funcs).Build()

	updated, err := removeWorkspaceMounts(t.Context(), kubeClient, client.ObjectKeyFromObject(workspace), testMountSource)

	requirements.NoError(err, "retry the unmount after an update conflict")
	assertions.Equal(2, *updates, "write the Workspace again after the conflict")
	assertions.Equal([]workspacesv1alpha1.WorkspaceMount{kept}, updated.Spec.Mounts, "return the Workspace without the mount")

	persisted := new(workspacesv1alpha1.Workspace)
	requirements.NoError(kubeClient.Get(t.Context(), client.ObjectKeyFromObject(workspace), persisted), "read Workspace after unmount")
	assertions.Equal([]workspacesv1alpha1.WorkspaceMount{kept}, persisted.Spec.Mounts, "persist the remaining mounts")
	assertions.Equal("true", persisted.Labels["concurrent"], "keep the concurrent writer's change")

	_, err = removeWorkspaceMounts(t.Context(), kubeClient, client.ObjectKeyFromObject(workspace), testMountSource)
	assertions.ErrorContains(err, `has no mount "source"`, "report a mount that is already gone")
}

// unschedulableTestWorkspace publishes RuntimeReady=False Unschedulable, as
// the controller does, with Ready copying it. Tests that end the wait set the
// first condition, Ready, to True.
func unschedulableTestWorkspace(message string) *workspacesv1alpha1.Workspace {
	return &workspacesv1alpha1.Workspace{
		Name: testWorkspaceName, Namespace: testWorkspaceNamespace, UID: testWorkspaceUID, Generation: 1,
		Status: workspacesv1alpha1.WorkspaceStatus{ObservedGeneration: 1, Conditions: []metav1.Condition{
			{
				Type: workspacesv1alpha1.WorkspaceConditionReady, Status: metav1.ConditionFalse, ObservedGeneration: 1,
				Reason: workspacesv1alpha1.WorkspaceReasonUnschedulable, Message: message,
			},
			{
				Type: workspacesv1alpha1.WorkspaceConditionRuntimeReady, Status: metav1.ConditionFalse, ObservedGeneration: 1,
				Reason: workspacesv1alpha1.WorkspaceReasonUnschedulable, Message: message,
			},
		}},
	}
}

const testSchedulerMessage = "Workspace runtime Pod cannot be scheduled: 0/3 nodes are available: 3 Insufficient example.com/gpu."

// An autoscaling cluster reports every new GPU Pod as Unschedulable until a
// node joins, so the wait warns once and keeps going.
func TestWaitWarnsOnceAndKeepsWaitingWhileTheRuntimePodCannotBeScheduled(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	workspace := unschedulableTestWorkspace(testSchedulerMessage)
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace).WithStatusSubresource(workspace).Build()
	warnings := make(chan string, 8)
	done := make(chan error, 1)

	go func() {
		done <- waitWorkspaceGenerationReady(t.Context(), kubeClient, workspace, 1, func(message string) { warnings <- message })
	}()

	select {
	case warning := <-warnings:
		assert.Contains(t, warning, "Insufficient example.com/gpu", "carry the scheduler's explanation")
		assert.Contains(t, warning, "keeps waiting", "say that the wait goes on")
	case <-time.After(5 * time.Second):
		t.Fatal("no warning while the runtime Pod cannot be scheduled")
	}

	time.Sleep(time.Second) // Several polls see the same condition.

	select {
	case err := <-done:
		t.Fatalf("the wait ended while the runtime Pod was unschedulable: %v", err)
	default:
	}

	current := new(workspacesv1alpha1.Workspace)
	require.NoError(t, kubeClient.Get(t.Context(), client.ObjectKeyFromObject(workspace), current))
	current.Status.Conditions[0].Status = metav1.ConditionTrue
	current.Status.Conditions[0].Reason = testWorkspaceReadyReason
	require.NoError(t, kubeClient.Status().Update(t.Context(), current))

	select {
	case err := <-done:
		require.NoError(t, err, "end the wait once a node runs the Pod")
	case <-time.After(5 * time.Second):
		t.Fatal("the wait did not end after the Workspace became Ready")
	}

	assert.Empty(t, warnings, "warn only once")
}

// A tie or conflict between RuntimeDefinitions does not clear by waiting, so
// the wait ends with the RuntimeResolved reason and message.
func TestWaitEndsWhenTheRuntimeCannotBeResolved(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	const tie = `RuntimeDefinitions "alpha", "beta" select this workload at the same priority 10; exactly one must have the highest priority`

	workspace := &workspacesv1alpha1.Workspace{
		Name: testWorkspaceName, Namespace: testWorkspaceNamespace, UID: testWorkspaceUID, Generation: 1,
		Status: workspacesv1alpha1.WorkspaceStatus{ObservedGeneration: 1, Conditions: []metav1.Condition{
			{Type: workspacesv1alpha1.WorkspaceConditionReady, Status: metav1.ConditionFalse, ObservedGeneration: 1, Reason: "RuntimeDefinitionTie", Message: tie},
			{Type: workspacesv1alpha1.WorkspaceConditionRuntimeResolved, Status: metav1.ConditionFalse, ObservedGeneration: 1, Reason: "RuntimeDefinitionTie", Message: tie},
		}},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace).Build()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	err := waitWorkspaceGenerationReady(ctx, kubeClient, workspace, 1, nil)
	require.Error(t, err)
	require.NoError(t, ctx.Err(), "end the wait before the deadline")
	assert.Contains(t, err.Error(), `workspace "dev" runtime cannot be resolved for generation 1: RuntimeDefinitionTie: `+tie)
}

func TestWaitThatEndsWhileUnschedulableReportsTheSchedulerMessage(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	workspace := unschedulableTestWorkspace(testSchedulerMessage)
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace).Build()

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	err := waitWorkspaceGenerationReady(ctx, kubeClient, workspace, 1, nil)

	require.ErrorIs(t, err, context.DeadlineExceeded, "wait until the command's own deadline")
	require.ErrorContains(t, err, "Insufficient example.com/gpu", "fail with the scheduler's explanation")
	assert.NotContains(t, err.Error(), "runtime failed", "an unschedulable Pod has not failed")
}

func TestParseWorkspaceVolumeMode(t *testing.T) {
	t.Parallel()

	mode, err := parseWorkspaceVolumeMode("")
	require.NoError(t, err)
	assert.Nil(t, mode)

	mode, err = parseWorkspaceVolumeMode("block")
	require.NoError(t, err)
	require.NotNil(t, mode)
	assert.Equal(t, corev1.PersistentVolumeBlock, *mode)

	mode, err = parseWorkspaceVolumeMode("Filesystem")
	require.NoError(t, err)
	require.NotNil(t, mode)
	assert.Equal(t, corev1.PersistentVolumeFilesystem, *mode)

	_, err = parseWorkspaceVolumeMode("raw")
	require.Error(t, err)
	assert.ErrorContains(t, err, "must be Filesystem or Block")
}

func TestCreateCommandFlagsIncludeDockerWarmPoolAndVolumeMode(t *testing.T) {
	t.Parallel()

	cmd := newCreateCommand(&kubeconfig.Flags{})

	for _, flagName := range []string{
		"docker",
		"warm-pool",
		"volume-mode",
		"runtime-class",
		"resource-claim",
	} {
		assert.NotNil(t, cmd.Flags().Lookup(flagName), "expected flag --%s on workspace create", flagName)
	}
}

// ROOT CAUSE:
//
// workspaceReadinessTransient (now workspaces.ReadinessTransient) omitted DockerVolumeProvisioning and Restoring,
// so `rcctl workspace create --wait` (and start --wait) aborted with
// "runtime failed" as soon as the controller set Ready=False while an ephemeral
// or persistent Docker PVC was binding or an archived Home volume was restoring.
//
// Treating both reasons as transient keeps the wait polling until the Workspace
// becomes Ready.
func TestWorkspaceReadinessTransientReasons(t *testing.T) {
	t.Parallel()

	for _, reason := range []string{"DockerVolumeProvisioning", "Restoring", "Provisioning", "Starting"} {
		assert.True(t, workspaceclient.ReadinessTransient(reason), "expected %q to be transient", reason)
	}

	assert.False(t, workspaceclient.ReadinessTransient("DockerUnavailable"))
}

// ROOT CAUSE:
//
// workspaceReadinessTransient (now workspaces.ReadinessTransient) omitted HotMountCleanup, so `rcctl workspace unmount`
// aborted with "runtime failed" as soon as the controller entered the transitional
// HotMountCleanup phase while detaching a hot-mounted volume.
//
// Treating HotMountCleanup as transient keeps waitWorkspaceGenerationReady polling
// until the Workspace transitions back to Ready=True.
func TestWaitWorkspaceGenerationReady(t *testing.T) {
	t.Parallel()

	t.Run("treats HotMountCleanup as transient and waits until Ready", func(t *testing.T) {
		t.Parallel()

		assert.True(t, workspaceclient.ReadinessTransient("HotMountCleanup"), "expected HotMountCleanup to be transient")

		scheme := runtime.NewScheme()
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

		workspace := &workspacesv1alpha1.Workspace{
			Name:       testWorkspaceName,
			Namespace:  testWorkspaceNamespace,
			UID:        testWorkspaceUID,
			Generation: 2,
			Status: workspacesv1alpha1.WorkspaceStatus{
				ObservedGeneration: 2,
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceConditionReady,
						Status:             metav1.ConditionFalse,
						ObservedGeneration: 2,
						Reason:             "HotMountCleanup",
						Message:            "detaching hot-mounted volume",
					},
				},
			},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace).WithStatusSubresource(workspace).Build()
		done := make(chan error, 1)

		go func() {
			done <- waitWorkspaceGenerationReady(t.Context(), kubeClient, workspace, 2, nil)
		}()

		time.Sleep(300 * time.Millisecond)

		select {
		case err := <-done:
			require.FailNowf(t, "unexpected early exit", "waitWorkspaceGenerationReady failed during transient HotMountCleanup: %v", err)
		default:
		}

		current := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(t.Context(), client.ObjectKeyFromObject(workspace), current))
		current.Status.Conditions[0].Status = metav1.ConditionTrue
		current.Status.Conditions[0].Reason = testWorkspaceReadyReason
		require.NoError(t, kubeClient.Status().Update(t.Context(), current))

		select {
		case err := <-done:
			require.NoError(t, err, "wait should succeed once Workspace becomes Ready")
		case <-time.After(5 * time.Second):
			require.FailNow(t, "wait did not complete after Workspace became Ready")
		}
	})
}

// ROOT CAUSE:
//
// finishTopologyChange unconditionally returned fmt.Errorf("fprintf: %w", err)
// whenever waitWorkspaceGenerationReady failed, which both wrapped terminal
// readiness errors with a misleading "fprintf:" prefix and returned
// "fprintf: %!w(<nil>)" when fmt.Fprintf succeeded for a WorktreeInUse notice.
//
// The fix checks the fmt.Fprintf error separately for WorktreeInUse (returning
// nil on success) and returns non-WorktreeInUse wait errors directly.
func TestFinishTopologyChange(t *testing.T) {
	t.Parallel()

	t.Run("returns raw wait error without fprintf prefix on terminal failure", func(t *testing.T) {
		t.Parallel()

		scheme := runtime.NewScheme()
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

		workspace := &workspacesv1alpha1.Workspace{
			Name:       testWorkspaceName,
			Namespace:  testWorkspaceNamespace,
			UID:        testWorkspaceUID,
			Generation: 2,
			Status: workspacesv1alpha1.WorkspaceStatus{
				ObservedGeneration: 2,
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceConditionReady,
						Status:             metav1.ConditionFalse,
						ObservedGeneration: 2,
						Reason:             "RuntimeFailed",
						Message:            "pod crashed",
					},
				},
			},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace).Build()

		var stderr bytes.Buffer

		cmd := &cobra.Command{}
		cmd.SetContext(t.Context())
		cmd.SetErr(&stderr)

		err := finishTopologyChange(cmd, kubeClient, workspaceMountResult{workspace: workspace}, false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), `workspace "dev" runtime failed for generation 2: pod crashed`)
		assert.NotContains(t, err.Error(), "fprintf:")
	})

	t.Run("prints WorktreeInUse message and returns nil", func(t *testing.T) {
		t.Parallel()

		scheme := runtime.NewScheme()
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

		workspace := &workspacesv1alpha1.Workspace{
			Name:       testWorkspaceName,
			Namespace:  testWorkspaceNamespace,
			UID:        testWorkspaceUID,
			Generation: 2,
			Status: workspacesv1alpha1.WorkspaceStatus{
				ObservedGeneration: 2,
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceConditionReady,
						Status:             metav1.ConditionFalse,
						ObservedGeneration: 2,
						Reason:             reasonWorktreeInUse,
						Message:            "Worktree code is held for writing by WorktreeExec/build",
					},
				},
			},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace).Build()

		var stderr bytes.Buffer

		cmd := &cobra.Command{}
		cmd.SetContext(t.Context())
		cmd.SetErr(&stderr)

		err := finishTopologyChange(cmd, kubeClient, workspaceMountResult{workspace: workspace}, false)
		require.NoError(t, err)
		assert.Contains(t, stderr.String(), "workspace/dev topology updated; Worktree code is held for writing by WorktreeExec/build (check: rcctl workspace get dev)\n")
	})
}

func TestApplyDeferredWorktreeMount(t *testing.T) {
	t.Parallel()

	for _, scenario := range []struct {
		name             string
		owner            string
		readOnly         bool
		volumeGeneration int64
		wantError        bool
	}{
		{name: "initializes in owner Workspace", owner: testWorkspaceName, volumeGeneration: 2},
		{name: "rejects another Workspace", owner: "foreign-workspace", volumeGeneration: 2, wantError: true},
		{name: "rejects read-only initialization", owner: testWorkspaceName, readOnly: true, volumeGeneration: 2, wantError: true},
		{name: "rejects stale volume readiness", owner: testWorkspaceName, volumeGeneration: 1, wantError: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()

			scheme := runtime.NewScheme()
			require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))
			require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
			require.NoError(t, coordinationv1.AddToScheme(scheme))

			workspace := &workspacesv1alpha1.Workspace{Name: testWorkspaceName, Namespace: testWorkspaceNamespace, UID: testWorkspaceUID}
			worktree := &repositoriesv1alpha1.Worktree{
				Name: "deferred", Namespace: testWorkspaceNamespace, UID: testWorktreeUID, Generation: 2,
				Labels: map[string]string{worktreeobj.GeneratedForLabel: scenario.owner},
				Spec:   repositoriesv1alpha1.WorktreeSpec{Branch: "feature"},
				Status: repositoriesv1alpha1.WorktreeStatus{ObservedGeneration: 2, VolumeClaimName: "child", Conditions: []metav1.Condition{{
					Type: repositoriesv1alpha1.WorktreeConditionVolumeReady, Status: metav1.ConditionTrue, ObservedGeneration: scenario.volumeGeneration, Reason: "VolumeReady",
				}}},
			}
			kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace, worktree).Build()
			stopCalls := 0

			_, err := applyWorktreeMounts(context.Background(), kubeClient, workspace, workspace.Namespace, []string{worktree.Name}, mountOptions{readOnly: scenario.readOnly},
				func(context.Context, *workspacesv1alpha1.Workspace) ([]string, error) { stopCalls++; return nil, nil })
			if scenario.wantError {
				require.Error(t, err)
				require.Zero(t, stopCalls)

				return
			}
			// Ready depends on mounting this clone in the consuming Workspace.
			// Requiring Ready here prevents the initializer from ever running.
			require.NoError(t, err)
			require.Equal(t, 1, stopCalls)
		})
	}
}

var updateGolden = flag.Bool("update", false, "Rewrite the golden files of the get tests")

var getTestTime = metav1.NewTime(time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC))

func assertGolden(t *testing.T, name string, actual []byte) {
	t.Helper()

	golden := filepath.Join("testdata", name)
	if *updateGolden {
		require.NoError(t, os.MkdirAll(filepath.Dir(golden), 0o755))
		require.NoError(t, os.WriteFile(golden, actual, 0o644))
	}

	want, err := os.ReadFile(golden)
	require.NoError(t, err)
	assert.Equal(t, string(want), string(actual))
}

func getTestCondition(condition, status metav1.ConditionStatus, reason, message string) metav1.Condition {
	return metav1.Condition{Type: string(condition), Status: status, Reason: reason, Message: message, ObservedGeneration: 2, LastTransitionTime: getTestTime}
}

func getTestWorkspace() *workspacesv1alpha1.Workspace {
	return &workspacesv1alpha1.Workspace{
		Name:              "dev",
		Namespace:         "team-a",
		Generation:        2,
		CreationTimestamp: getTestTime,
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			Image:        "registry.example.com/rc/runner:v2",
		},
		Status: workspacesv1alpha1.WorkspaceStatus{
			ObservedGeneration: 2,
			PodName:            "dev-runtime",
			RuntimeImage:       "registry.example.com/rc/runner:v1",
			Runtime: &runtimedef.ResolvedRuntime{
				Definition:   &runtimedef.AppliedDefinition{Name: "sysbox", Generation: 4},
				Fingerprint:  "5f3a9c2e7b1d4a6f8e0c2b4d6f8a0c2e4b6d8f0a2c4e6b8d0f2a4c6e8b0d2f4a",
				Features:     []runtimedef.EnabledFeature{{Name: runtimedef.FeatureDocker, Mode: string(runtimedef.DockerModeUnprivileged)}},
				FeatureGates: []string{"docker.allowUnsafeDefaultRuntime"},
				Skipped:      []runtimedef.SkippedDefinition{{Name: "canary", Reason: "RuntimeDefinition generation 2 has not been validated yet"}},
			},
		},
	}
}

func TestWorkspaceDetails(t *testing.T) {
	t.Parallel()

	t.Run("shows the Resolved Runtime of a running Workspace whose pinned definition advanced", func(t *testing.T) {
		t.Parallel()

		workspace := getTestWorkspace()
		workspace.Status.Conditions = []metav1.Condition{
			getTestCondition(workspacesv1alpha1.WorkspaceConditionReady, metav1.ConditionTrue, "WorkspaceReady", "Workspace is ready"),
			getTestCondition(workspacesv1alpha1.WorkspaceConditionRuntimeResolved, metav1.ConditionTrue, "Resolved", "Workspace runtime resolves to RuntimeDefinition sysbox"),
			getTestCondition(workspacesv1alpha1.WorkspaceConditionOutdated, metav1.ConditionTrue, workspacesv1alpha1.WorkspaceReasonRuntimeDefinitionAdvanced,
				"Workspace runtime Pod runs an older runtime plan than RuntimeDefinition sysbox; the Pod keeps running until it is recreated for another reason"),
		}

		output := new(bytes.Buffer)
		require.NoError(t, (&clioutput.Options{}).PrintDetails(output, workspace, nil, workspaceDetailFields(workspace)))

		assertGolden(t, "get-runtime-resolved.golden", output.Bytes())
	})

	t.Run("shows a Workspace on Hold that keeps its recorded runtime", func(t *testing.T) {
		t.Parallel()

		workspace := getTestWorkspace()
		workspace.Status.Conditions = []metav1.Condition{
			getTestCondition(workspacesv1alpha1.WorkspaceConditionReady, metav1.ConditionTrue, "WorkspaceReady", "Workspace is ready"),
			getTestCondition(workspacesv1alpha1.WorkspaceConditionRuntimeResolved, metav1.ConditionFalse, "RuntimeDefinitionTie",
				`RuntimeDefinitions "sysbox", "sysbox-v2" select this workload at the same priority 10; exactly one must have the highest priority`),
			getTestCondition(workspacesv1alpha1.WorkspaceConditionOutdated, metav1.ConditionFalse, "Current", "Workspace uses its desired image"),
		}

		output := new(bytes.Buffer)
		require.NoError(t, (&clioutput.Options{}).PrintDetails(output, workspace, nil, workspaceDetailFields(workspace)))

		assertGolden(t, "get-runtime-hold.golden", output.Bytes())
	})
}

const (
	testAPIWorktree     = "api-wt"
	testWebWorktree     = "web-wt"
	testMissingWorktree = "absent-wt"
	testMountPath       = "code"
	testAPIPath         = "api"
)

func newMultiMountClient(t *testing.T, worktreeNames ...string) (client.Client, *workspacesv1alpha1.Workspace) {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
	require.NoError(t, coordinationv1.AddToScheme(scheme))

	workspace := &workspacesv1alpha1.Workspace{Name: testWorkspaceName, Namespace: testWorkspaceNamespace, UID: testWorkspaceUID}
	objects := make([]client.Object, 0, 1+len(worktreeNames))

	objects = append(objects, workspace)

	for _, name := range worktreeNames {
		objects = append(objects, &repositoriesv1alpha1.Worktree{
			Name: name, Namespace: testWorkspaceNamespace, UID: types.UID(name + "-uid"),
			Status: repositoriesv1alpha1.WorktreeStatus{VolumeClaimName: name + "-pvc", Conditions: []metav1.Condition{{
				Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue, Reason: testWorktreeReadyReason,
			}}},
		})
	}

	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build(), workspace
}

func TestApplyWorktreeMountsAddsEveryWorktreeInOneUpdate(t *testing.T) {
	t.Parallel()
	kubeClient, workspace := newMultiMountClient(t, testAPIWorktree, testWebWorktree)
	stopCalls := 0

	result, err := applyWorktreeMounts(context.Background(), kubeClient, workspace, workspace.Namespace, []string{testAPIWorktree + "=" + testAPIPath, testWebWorktree}, mountOptions{},
		func(context.Context, *workspacesv1alpha1.Workspace) ([]string, error) { stopCalls++; return nil, nil })

	require.NoError(t, err)
	assert.Zero(t, stopCalls, "hot mounting ready Worktrees keeps running processes")

	persisted := new(workspacesv1alpha1.Workspace)
	require.NoError(t, kubeClient.Get(context.Background(), client.ObjectKeyFromObject(workspace), persisted))
	assert.Equal(t, []workspacesv1alpha1.WorkspaceMount{
		{
			Name:        testAPIWorktree,
			Path:        testAPIPath,
			WorktreeRef: &workspacesv1alpha1.LocalReference{Name: testAPIWorktree},
		},
		{
			Name:        testWebWorktree,
			Path:        testWebWorktree,
			WorktreeRef: &workspacesv1alpha1.LocalReference{Name: testWebWorktree},
		},
	}, persisted.Spec.Mounts, "take the path after = and default the rest to the Worktree name")
	assert.Equal(t, persisted.ResourceVersion, result.workspace.ResourceVersion, "wait for the generation of the single update")
}

func TestApplyWorktreeMountsLeavesTopologyUnchangedWhenOneWorktreeFails(t *testing.T) {
	t.Parallel()
	kubeClient, workspace := newMultiMountClient(t, testAPIWorktree)

	_, err := applyWorktreeMounts(context.Background(), kubeClient, workspace, workspace.Namespace, []string{testAPIWorktree, testMissingWorktree}, mountOptions{},
		func(context.Context, *workspacesv1alpha1.Workspace) ([]string, error) { return nil, nil })

	require.ErrorContains(t, err, testMissingWorktree)

	persisted := new(workspacesv1alpha1.Workspace)
	require.NoError(t, kubeClient.Get(context.Background(), client.ObjectKeyFromObject(workspace), persisted))
	assert.Empty(t, persisted.Spec.Mounts, "mount all Worktrees or none")
}

func TestApplyWorktreeMountsRejectsConflictingArguments(t *testing.T) {
	t.Parallel()

	for name, scenario := range map[string]struct {
		selectors []string
		options   mountOptions
		want      string
	}{
		"name with several Worktrees": {selectors: []string{testAPIWorktree, testWebWorktree}, options: mountOptions{name: testMountPath}, want: "--name"},
		"path with several Worktrees": {selectors: []string{testAPIWorktree, testWebWorktree}, options: mountOptions{path: testMountPath}, want: "--path"},
		"path flag and inline path":   {selectors: []string{testAPIWorktree + "=" + testAPIPath}, options: mountOptions{path: testMountPath}, want: "--path"},
		"same Worktree twice":         {selectors: []string{testAPIWorktree + "=a", testAPIWorktree + "=b"}, want: "already exists"},
		"same path twice":             {selectors: []string{testAPIWorktree + "=" + testMountPath, testWebWorktree + "=" + testMountPath}, want: "already exists"},
		"empty inline path":           {selectors: []string{testAPIWorktree + "="}, want: "empty path"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			kubeClient, workspace := newMultiMountClient(t, testAPIWorktree, testWebWorktree)
			stopCalls := 0

			_, err := applyWorktreeMounts(context.Background(), kubeClient, workspace, workspace.Namespace, scenario.selectors, scenario.options,
				func(context.Context, *workspacesv1alpha1.Workspace) ([]string, error) { stopCalls++; return nil, nil })

			require.ErrorContains(t, err, scenario.want)
			assert.Zero(t, stopCalls)

			persisted := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kubeClient.Get(context.Background(), client.ObjectKeyFromObject(workspace), persisted))
			assert.Empty(t, persisted.Spec.Mounts)
		})
	}
}

func TestMountWorktreeAcceptsSeveralWorktrees(t *testing.T) {
	t.Parallel()

	command := newMountCommand(kubeconfig.NewFlags())
	worktree, _, err := command.Find([]string{"worktree"})
	require.NoError(t, err)

	require.NoError(t, worktree.Args(worktree, []string{testAPIWorktree + "=" + testAPIPath, testWebWorktree}))
	require.Error(t, worktree.Args(worktree, nil), "require at least one Worktree")
}

const (
	ownershipTestRepository  = "repo"
	ownershipTestNamespace   = "test"
	ownershipTestIndependent = "independent"
	ownershipRunRepository   = "run-repo"
	ownershipMountRepository = "mount-repo"
	ownershipMountExisting   = "mount-existing"
	ownershipRunWorktree     = "run-worktree"
)

// TestGeneratedWorktreeLifecycle covers each source once. The deprecated CLI
// flag has no lifecycle effect. Fake clients do not run GC: owner identity is
// asserted as the GC contract, separately from explicit CLI DELETE requests.
func TestGeneratedWorktreeLifecycle(t *testing.T) {
	t.Parallel()

	for _, source := range []string{ownershipRunRepository, ownershipMountRepository, ownershipMountExisting, ownershipRunWorktree} {
		t.Run(source, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
			require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))
			require.NoError(t, coordinationv1.AddToScheme(scheme))
			require.NoError(t, corev1.AddToScheme(scheme))

			workspace := &workspacesv1alpha1.Workspace{Name: testWorkspaceName, Namespace: ownershipTestNamespace, UID: testWorkspaceUID}
			repo := &repositoriesv1alpha1.Repository{Name: ownershipTestRepository, Namespace: ownershipTestNamespace, Status: repositoriesv1alpha1.RepositoryStatus{Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.RepositoryConditionStorageReady, Status: metav1.ConditionTrue}}}}
			kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(repo).WithInterceptorFuncs(interceptor.Funcs{Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if _, ok := obj.(*workspacesv1alpha1.Workspace); ok {
					obj.SetUID(workspace.UID)
				}

				return c.Create(ctx, obj, opts...)
			}}).Build()

			var worktree *repositoriesv1alpha1.Worktree

			switch source {
			case ownershipRunRepository:
				target, err := (&workspaceclient.Runner{Client: kube}).Prepare(ctx, workspaceclient.RunRequest{Create: true, Namespace: workspace.Namespace, Name: workspace.Name, Repositories: []workspaceclient.MountRequest{{Name: repo.Name}}})
				require.NoError(t, err)

				workspace = target.Workspace
				worktree = new(repositoriesv1alpha1.Worktree)
				require.NoError(t, kube.Get(ctx, client.ObjectKey{Namespace: ownershipTestNamespace, Name: "dev-repo"}, worktree))
			case ownershipMountRepository:
				require.NoError(t, kube.Create(ctx, workspace))
				worktree = generatedWorkspaceWorktree(workspace, repo, repo.Name, nil)
				worktree.Status = repositoriesv1alpha1.WorktreeStatus{VolumeClaimName: worktree.Name, Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue}}}
				require.NoError(t, kube.Create(ctx, worktree))
				_, err := applyWorkspaceMounts(ctx, kube, client.ObjectKeyFromObject(workspace), []workspacesv1alpha1.WorkspaceMount{{Name: ownershipTestRepository, Path: ownershipTestRepository, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name}}}, func(context.Context, *workspacesv1alpha1.Workspace) ([]string, error) { return nil, nil })
				require.NoError(t, err)
				require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(workspace), workspace))
			case ownershipRunWorktree:
				worktree = &repositoriesv1alpha1.Worktree{Name: ownershipTestIndependent, Namespace: ownershipTestNamespace, UID: "independent-uid", Status: repositoriesv1alpha1.WorktreeStatus{Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue}}}}
				require.NoError(t, kube.Create(ctx, worktree))
				target, err := (&workspaceclient.Runner{Client: kube}).Prepare(ctx, workspaceclient.RunRequest{Create: true, Namespace: workspace.Namespace, Name: workspace.Name, Worktrees: []workspaceclient.MountRequest{{Name: worktree.Name}}})
				require.NoError(t, err)

				workspace = target.Workspace

				require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(worktree), worktree))
			case ownershipMountExisting:
				require.NoError(t, kube.Create(ctx, workspace))

				worktree = &repositoriesv1alpha1.Worktree{Name: ownershipTestIndependent, Namespace: ownershipTestNamespace, UID: "independent-uid", Status: repositoriesv1alpha1.WorktreeStatus{VolumeClaimName: ownershipTestIndependent, Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue}}}}
				require.NoError(t, kube.Create(ctx, worktree))
				_, err := applyWorktreeMounts(ctx, kube, workspace, ownershipTestNamespace, []string{worktree.Name}, mountOptions{readOnly: true}, func(context.Context, *workspacesv1alpha1.Workspace) ([]string, error) { return nil, nil })
				require.NoError(t, err)
				require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(workspace), workspace))
				require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(worktree), worktree))
			}

			owned := metav1.IsControlledBy(worktree, workspace)
			// Generated Worktrees from run and mount carry the same UID-based GC
			// contract at creation; labels never drive deletion.
			assert.Equal(t, source == ownershipRunRepository || source == ownershipMountRepository, owned)

			if owned {
				assert.Contains(t, worktree.Finalizers, "repositories.rc.ayaka.io/worktree-delete-protection")
			}

			var output bytes.Buffer

			cmd := &cobra.Command{}
			cmd.SetContext(ctx)
			cmd.SetErr(&output)
			require.NoError(t, deleteWorkspace(cmd, kube, workspace, false, func(context.Context, *workspacesv1alpha1.Workspace) ([]string, error) { return nil, nil }))

			remaining := new(repositoriesv1alpha1.Worktree)
			err := kube.Get(ctx, client.ObjectKeyFromObject(worktree), remaining)
			require.NoError(t, err, "the CLI delegates owned deletion to GC instead of issuing label-based DELETEs")

			if source == ownershipMountExisting || source == ownershipRunWorktree {
				assert.Empty(t, remaining.OwnerReferences)
			}

			if owned {
				assert.Contains(t, output.String(), "cascade delete worktree/"+worktree.Name)
			} else {
				assert.Contains(t, output.String(), "retain worktree/"+worktree.Name)
			}
		})
	}
}

func TestWorkspaceDeletionRetainsLegacyAndReusedNameResources(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	workspace := &workspacesv1alpha1.Workspace{Name: testWorkspaceName, Namespace: ownershipTestNamespace, UID: "new-uid"}
	legacy := &repositoriesv1alpha1.Worktree{Name: "legacy", Namespace: ownershipTestNamespace, Labels: map[string]string{worktreeobj.GeneratedForLabel: workspace.Name}}
	oldOwner := workspace.DeepCopy()
	oldOwner.UID = "old-uid"
	reused := generatedWorkspaceWorktree(oldOwner, &repositoriesv1alpha1.Repository{Name: ownershipTestRepository, Namespace: ownershipTestNamespace}, ownershipTestRepository, nil)
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace, legacy, reused).Build()

	var output bytes.Buffer

	cmd := &cobra.Command{}
	cmd.SetContext(ctx)
	cmd.SetErr(&output)
	require.NoError(t, deleteWorkspace(cmd, kube, workspace, false, func(context.Context, *workspacesv1alpha1.Workspace) ([]string, error) { return nil, nil }))

	for _, resource := range []*repositoriesv1alpha1.Worktree{legacy, reused} {
		current := new(repositoriesv1alpha1.Worktree)
		require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(resource), current))
		assert.True(t, current.DeletionTimestamp.IsZero(), "a name or label never authorizes deletion")
		assert.Contains(t, output.String(), "retain worktree/"+resource.Name)
	}

	assert.NotContains(t, output.String(), "cascade delete worktree/")
}

func TestWorkspaceDeletionRejectsSharedOwnedWorktreeBeforeStopping(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	workspace := &workspacesv1alpha1.Workspace{Name: testWorkspaceName, Namespace: ownershipTestNamespace, UID: "dev-uid"}
	worktree := generatedWorkspaceWorktree(workspace, &repositoriesv1alpha1.Repository{Name: ownershipTestRepository, Namespace: ownershipTestNamespace}, ownershipTestRepository, nil)
	other := &workspacesv1alpha1.Workspace{Name: "consumer", Namespace: ownershipTestNamespace, Spec: workspacesv1alpha1.WorkspaceSpec{Mounts: []workspacesv1alpha1.WorkspaceMount{{Name: "code", ReadOnly: true, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name}}}}}
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace, worktree, other).Build()
	cmd := &cobra.Command{}
	cmd.SetContext(ctx)

	stopped := false
	err := deleteWorkspace(cmd, kube, workspace, false, func(context.Context, *workspacesv1alpha1.Workspace) ([]string, error) {
		stopped = true
		return nil, nil
	})
	require.ErrorContains(t, err, "worktree detach")
	assert.False(t, stopped)
	require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(workspace), workspace))
	assert.True(t, workspace.DeletionTimestamp.IsZero())
}

func TestWorkspaceDeletionWarnsAboutDeprecatedCascadeFlag(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	workspace := &workspacesv1alpha1.Workspace{Name: testWorkspaceName, Namespace: ownershipTestNamespace}
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace).Build()

	var output bytes.Buffer

	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	cmd.SetErr(&output)
	require.NoError(t, deleteWorkspace(cmd, kube, workspace, true, func(context.Context, *workspacesv1alpha1.Workspace) ([]string, error) { return nil, nil }))
	assert.Contains(t, output.String(), "--cascade-created-worktrees is deprecated")
}

func TestWorkspaceDeletionRefreshesResourceVersionAfterStopping(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	workspace := &workspacesv1alpha1.Workspace{Name: testWorkspaceName, Namespace: ownershipTestNamespace, UID: "workspace-uid"}
	kube := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithObjects(workspace).Build()
	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	cmd.SetErr(new(bytes.Buffer))
	require.NoError(t, deleteWorkspace(cmd, kube, workspace, false, func(ctx context.Context, stale *workspacesv1alpha1.Workspace) ([]string, error) {
		current := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(stale), current))
		current.Status.PodName = "stopped-pod"
		require.NoError(t, kube.Status().Update(ctx, current))

		return []string{"exec-1"}, nil
	}))

	current := new(workspacesv1alpha1.Workspace)
	err := kube.Get(t.Context(), client.ObjectKeyFromObject(workspace), current)
	assert.Error(t, err)
}

func TestFinishTopologyChangeSuspendedWorkspace(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	workspace := &workspacesv1alpha1.Workspace{
		Name:       testWorkspaceName,
		Namespace:  ownershipTestNamespace,
		Generation: 3,
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
		},
		Status: workspacesv1alpha1.WorkspaceStatus{
			ObservedGeneration: 3,
			Conditions: []metav1.Condition{{
				Type:               workspacesv1alpha1.WorkspaceConditionReady,
				Status:             metav1.ConditionFalse,
				Reason:             "Suspended",
				Message:            "Workspace runtime is suspended",
				ObservedGeneration: 3,
			}},
		},
	}

	kube := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithObjects(workspace).Build()
	errBuf := new(bytes.Buffer)
	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	cmd.SetErr(errBuf)

	err := finishTopologyChange(cmd, kube, workspaceMountResult{workspace: workspace}, false)
	require.NoError(t, err)
	assert.Contains(t, errBuf.String(), "topology updated (suspended)")
}
