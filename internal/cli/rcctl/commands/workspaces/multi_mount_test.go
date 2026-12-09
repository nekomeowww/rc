package workspaces

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/cli/rcctl/kubeconfig"
)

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

	workspace := &workspacesv1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: testWorkspaceName, Namespace: testWorkspaceNamespace, UID: testWorkspaceUID}}
	objects := make([]client.Object, 0, 1+len(worktreeNames))

	objects = append(objects, workspace)

	for _, name := range worktreeNames {
		objects = append(objects, &repositoriesv1alpha1.Worktree{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testWorkspaceNamespace, UID: types.UID(name + "-uid")},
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
