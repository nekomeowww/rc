package audit

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

func TestPartialVisibilityIsUnknown(t *testing.T) {
	t.Parallel()

	base := fixtureClient(t, terminalRecord("done"), &repositoriesv1alpha1.Worktree{ObjectMeta: fixtureMeta("idle")})
	kube := interceptor.NewClient(base, interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		if _, ok := list.(*workspacesv1alpha1.WorkspaceList); ok {
			return apierrors.NewForbidden(schema.GroupResource{Resource: "workspaces"}, "", assert.AnError)
		}

		return c.List(ctx, list, opts...)
	}})
	report := scanReport(t, kube)
	assert.False(t, report.Inventory.Complete)
	requireFinding(t, report, "VisibilityUnknown")

	for _, finding := range report.Findings {
		assert.NotEqual(t, "UnreferencedWorktree", finding.Code)
	}
}

func TestWorktreeSafetyExcludesRecentExecLocksHoldersAndMounts(t *testing.T) {
	t.Parallel()

	worktree := &repositoriesv1alpha1.Worktree{ObjectMeta: fixtureMeta(testWorktree)}

	for name, related := range map[string]client.Object{
		"workspace-mount": &workspacesv1alpha1.Workspace{ObjectMeta: fixtureMeta(testWorkspaceName), Spec: workspacesv1alpha1.WorkspaceSpec{Mounts: []workspacesv1alpha1.WorkspaceMount{{Name: testWorktree, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: testWorktree}}}}},
		"active-exec":     &repositoriesv1alpha1.WorktreeExec{ObjectMeta: fixtureMeta("exec"), Spec: repositoriesv1alpha1.WorktreeExecSpec{WorktreeRef: repositoriesv1alpha1.WorktreeReference{Name: testWorktree}}},
		"recent-exec":     &repositoriesv1alpha1.WorktreeExec{ObjectMeta: fixtureMeta("exec"), Spec: repositoriesv1alpha1.WorktreeExecSpec{WorktreeRef: repositoriesv1alpha1.WorktreeReference{Name: testWorktree}}, Status: repositoriesv1alpha1.WorktreeExecStatus{CompletedAt: new(metav1.NewTime(auditNow)), Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.WorktreeExecConditionSucceeded, Status: metav1.ConditionFalse, LastTransitionTime: metav1.NewTime(auditNow)}}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			report := scanReport(t, fixtureClient(t, worktree.DeepCopy(), related))
			for _, finding := range report.Findings {
				assert.NotEqual(t, "UnreferencedWorktree", finding.Code)
			}
		})
	}
	// The controller's published hold set and InUse condition replace Lease parsing.
	for name, status := range map[string]repositoriesv1alpha1.WorktreeStatus{
		"in-use":  {Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.WorktreeConditionInUse, Status: metav1.ConditionTrue, Reason: string(repositoriesv1alpha1.WorktreeReasonPodConsumer)}}},
		"used-by": {UsedBy: []repositoriesv1alpha1.UsageReference{{Kind: worktreeExecKind, Name: "writer", UID: "writer-uid", Mode: "write"}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			held := worktree.DeepCopy()
			held.Status = status

			report := scanReport(t, fixtureClient(t, held))
			for _, finding := range report.Findings {
				assert.NotEqual(t, "UnreferencedWorktree", finding.Code)
			}
		})
	}
}

func TestStaleProvisioningEventCannotDiagnoseReplacementPVC(t *testing.T) {
	t.Parallel()

	pvc := &corev1.PersistentVolumeClaim{ObjectMeta: fixtureMeta("pending"), Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending}}
	event := &corev1.Event{ObjectMeta: fixtureMeta("event"), Reason: "ProvisioningFailed", InvolvedObject: corev1.ObjectReference{APIVersion: "v1", Kind: pvcKind, Namespace: testNamespace, Name: pvc.Name, UID: "previous-uid"}}

	report := scanReport(t, fixtureClient(t, pvc, event))
	for _, finding := range report.Findings {
		assert.NotEqual(t, "ProvisioningFailure", finding.Code)
	}
}

func TestLongUnhealthyAndLargeStorageAreEvidenceNotDeletePermission(t *testing.T) {
	t.Parallel()

	worktree := &repositoriesv1alpha1.Worktree{ObjectMeta: fixtureMeta(testWorktree), Status: repositoriesv1alpha1.WorktreeStatus{Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionFalse, Reason: "BootstrapFailed", LastTransitionTime: metav1.NewTime(auditNow.Add(-time.Hour))}}}}
	pvc := &corev1.PersistentVolumeClaim{ObjectMeta: fixtureMeta(testWorktree), Spec: corev1.PersistentVolumeClaimSpec{Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("200Gi")}}}}
	report := scanReport(t, fixtureClient(t, worktree, pvc))

	codes := make([]string, 0, len(report.Findings))

	for _, finding := range report.Findings {
		codes = append(codes, finding.Code)
	}

	assert.Contains(t, codes, "LongUnhealthy")
	assert.Contains(t, codes, "LargeStorageRequest")

	bootstrapFinding := requireFinding(t, report, "WorktreeBootstrapFailed")
	assert.Contains(t, bootstrapFinding.Message, "rcctl worktree retry "+testWorktree)
}

func TestDataResourcesStayInDoctorOnly(t *testing.T) {
	t.Parallel()

	workspace := &workspacesv1alpha1.Workspace{ObjectMeta: fixtureMeta(testWorkspaceName), Spec: workspacesv1alpha1.WorkspaceSpec{OS: "darwin"}}
	worktree := &repositoriesv1alpha1.Worktree{ObjectMeta: fixtureMeta(testWorktree), Status: repositoriesv1alpha1.WorktreeStatus{VolumeClaimName: testWorktree, Conditions: []metav1.Condition{
		{Type: repositoriesv1alpha1.WorktreeConditionVolumeReady, Status: metav1.ConditionFalse, Reason: string(repositoriesv1alpha1.WorktreeReasonVolumeClaimConflict), Message: "PVC is controlled by another object", LastTransitionTime: metav1.NewTime(auditNow)},
	}}}
	pvc := &corev1.PersistentVolumeClaim{ObjectMeta: fixtureMeta(testWorktree), Spec: corev1.PersistentVolumeClaimSpec{Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("40Gi")}}}}
	kube := fixtureClient(t, workspace, worktree, pvc)
	report := scanReport(t, kube)
	conflict := requireFinding(t, report, "PVCConflict")
	assert.Equal(t, worktree.Name, conflict.Resource.Name)
	assert.Contains(t, conflict.Message, string(repositoriesv1alpha1.WorktreeReasonVolumeClaimConflict))
	require.Len(t, conflict.Related, 1)
	assert.Equal(t, pvc.Name, conflict.Related[0].Name)
	assert.EqualValues(t, 40*1024*1024*1024, report.Summary.PVCRequestedBytes)
}

func readyWorkspaceWithMissingDependencies() *workspacesv1alpha1.Workspace {
	return &workspacesv1alpha1.Workspace{
		ObjectMeta: fixtureMeta("stale-ready"),
		Spec:       workspacesv1alpha1.WorkspaceSpec{DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning},
		Status: workspacesv1alpha1.WorkspaceStatus{
			PodName: "lost-runtime", HomeVolumeClaimName: "lost-home",
			Conditions: []metav1.Condition{{Type: workspacesv1alpha1.WorkspaceConditionReady, Status: metav1.ConditionTrue}},
		},
	}
}

func TestMissingRuntimeAndStorageOverrideStaleReady(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE: only existing targets entered the graph. A status reference
	// resolving to nothing was silently skipped, so stale Ready yielded no finding.
	// Missing is justified only by a successful list of the target kind and scope.
	workspace := readyWorkspaceWithMissingDependencies()
	report, err := Scan(t.Context(), fixtureClient(t, workspace), testNamespace, DefaultPolicy(), auditNow)
	require.NoError(t, err)
	require.True(t, report.Inventory.Complete)

	for _, expected := range []struct{ code, kind, name string }{
		{missingRuntimeCode, podKind, workspace.Status.PodName},
		{missingStorageCode, pvcKind, workspace.Status.HomeVolumeClaimName},
	} {
		t.Run(expected.code, func(t *testing.T) {
			t.Parallel()

			finding := requireFinding(t, report, expected.code)
			assert.Equal(t, "warning", finding.Severity)
			assert.Equal(t, workspace.Name, finding.Resource.Name)
			require.Len(t, finding.Related, 1)
			assert.Equal(t, expected.kind, finding.Related[0].Kind)
			assert.Equal(t, expected.name, finding.Related[0].Name)
			assert.Equal(t, testNamespace, finding.Related[0].Namespace)
		})
	}
}

func TestMissingDependenciesRemainUnknownWhenRBACHidesTargetKind(t *testing.T) {
	t.Parallel()

	base := fixtureClient(t, readyWorkspaceWithMissingDependencies())
	kube := interceptor.NewClient(base, interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		switch list.(type) {
		case *corev1.PodList, *corev1.PersistentVolumeClaimList:
			return apierrors.NewForbidden(schema.GroupResource{Resource: "fixture"}, "", assert.AnError)
		default:
			return c.List(ctx, list, opts...)
		}
	}})
	report, err := Scan(t.Context(), kube, testNamespace, DefaultPolicy(), auditNow)
	require.NoError(t, err)
	assert.False(t, report.Inventory.Complete)
	assert.Equal(t, severityUnknown, requireFinding(t, report, "RuntimeUnknown").Severity)
	assert.Equal(t, severityUnknown, requireFinding(t, report, "StorageUnknown").Severity)

	for _, finding := range report.Findings {
		assert.NotEqual(t, missingRuntimeCode, finding.Code)
		assert.NotEqual(t, missingStorageCode, finding.Code)
	}
}

func TestUnrelatedRBACFailureDoesNotHideConfirmedMissingDependencies(t *testing.T) {
	t.Parallel()

	base := fixtureClient(t, readyWorkspaceWithMissingDependencies())
	kube := interceptor.NewClient(base, interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		if _, ok := list.(*corev1.EventList); ok {
			return assert.AnError
		}

		return c.List(ctx, list, opts...)
	}})
	report, err := Scan(t.Context(), kube, testNamespace, DefaultPolicy(), auditNow)
	require.NoError(t, err)
	assert.False(t, report.Inventory.Complete)
	requireFinding(t, report, missingRuntimeCode)
	requireFinding(t, report, missingStorageCode)
}

func TestMissingDependencyCannotBeSatisfiedByAnotherNamespace(t *testing.T) {
	t.Parallel()

	workspace := readyWorkspaceWithMissingDependencies()
	pod := &corev1.Pod{Name: workspace.Status.PodName, Namespace: "other"}
	pvc := &corev1.PersistentVolumeClaim{Name: workspace.Status.HomeVolumeClaimName, Namespace: "other"}
	report, err := Scan(t.Context(), fixtureClient(t, workspace, pod, pvc), "", DefaultPolicy(), auditNow)
	require.NoError(t, err)
	requireFinding(t, report, missingRuntimeCode)
	requireFinding(t, report, missingStorageCode)
}

func TestExistingDependenciesAreNotReportedMissing(t *testing.T) {
	t.Parallel()

	workspace := readyWorkspaceWithMissingDependencies()
	pod := &corev1.Pod{Name: workspace.Status.PodName, Namespace: testNamespace}
	pvc := &corev1.PersistentVolumeClaim{Name: workspace.Status.HomeVolumeClaimName, Namespace: testNamespace}
	report, err := Scan(t.Context(), fixtureClient(t, workspace, pod, pvc), testNamespace, DefaultPolicy(), auditNow)
	require.NoError(t, err)

	for _, finding := range report.Findings {
		assert.NotContains(t, []string{missingRuntimeCode, missingStorageCode, "RuntimeUnknown", "StorageUnknown"}, finding.Code)
	}
}

func condition(kind string, status metav1.ConditionStatus, reason, message string, age time.Duration) metav1.Condition {
	return metav1.Condition{Type: kind, Status: status, Reason: reason, Message: message, LastTransitionTime: metav1.NewTime(auditNow.Add(-age))}
}

func findings(report Report, code string) []Finding {
	result := []Finding{}

	for _, finding := range report.Findings {
		if finding.Code == code {
			result = append(result, finding)
		}
	}

	return result
}

func TestCompletionTimeIsReadFromStatus(t *testing.T) {
	t.Parallel()

	succeeded := []metav1.Condition{condition(repositoriesv1alpha1.WorktreeExecConditionSucceeded, metav1.ConditionTrue, "Succeeded", "", time.Hour)}
	completed := metav1.NewTime(auditNow.Add(-2 * time.Hour))
	dated := &repositoriesv1alpha1.WorktreeExec{ObjectMeta: fixtureMeta("dated"), Status: repositoriesv1alpha1.WorktreeExecStatus{CompletedAt: &completed, Conditions: succeeded}}
	undated := &repositoriesv1alpha1.RepositoryExec{ObjectMeta: fixtureMeta("undated"), Status: repositoriesv1alpha1.RepositoryExecStatus{Conditions: succeeded}}
	report := scanReport(t, fixtureClient(t, dated, undated))

	byName := map[string]Resource{}

	for _, r := range report.Inventory.Resources {
		byName[r.Name] = r
	}

	require.NotNil(t, byName[dated.Name].CompletedAt)
	assert.True(t, completed.Equal(byName[dated.Name].CompletedAt), "completedAt, not the Succeeded transition time")
	assert.True(t, byName[undated.Name].Terminal)
	assert.Nil(t, byName[undated.Name].CompletedAt, "a missing completedAt stays undated rather than guessed")
}

func TestStorageNameIsNeverGuessedFromObjectName(t *testing.T) {
	t.Parallel()

	// A PVC that happens to share the Workspace name must not be adopted as its
	// storage, and an unpublished name must not become MissingStorage.
	workspace := &workspacesv1alpha1.Workspace{ObjectMeta: fixtureMeta(testWorkspaceName)}
	darwin := &workspacesv1alpha1.Workspace{ObjectMeta: fixtureMeta("mac"), Spec: workspacesv1alpha1.WorkspaceSpec{OS: "darwin"}}
	hyperv := &workspacesv1alpha1.Workspace{
		ObjectMeta: fixtureMeta("win-vm"),
		Spec: workspacesv1alpha1.WorkspaceSpec{
			OS: corev1.Windows,
			NodeSelector: map[string]string{
				"virtual-kubelet.io/provider": "hyperv",
			},
		},
	}
	repository := &repositoriesv1alpha1.Repository{ObjectMeta: fixtureMeta("repo")}
	lookalike := &corev1.PersistentVolumeClaim{ObjectMeta: fixtureMeta(testWorkspaceName)}
	report := scanReport(t, fixtureClient(t, workspace, darwin, hyperv, repository, lookalike))
	assert.Empty(t, findings(report, missingStorageCode))
	assert.Empty(t, findings(report, "PVCConflict"))
	unpublished := findings(report, "StorageUnpublished")

	names := make([]string, 0, len(unpublished))

	for _, finding := range unpublished {
		assert.Equal(t, severityUnknown, finding.Severity)
		names = append(names, finding.Resource.Name)
	}

	assert.ElementsMatch(t, []string{workspace.Name, repository.Name}, names, "Darwin and Hyper-V VM Workspaces publish no PVC")

	for _, r := range report.Inventory.Resources {
		if r.Kind == workspaceKind {
			for _, ref := range r.References {
				assert.NotEqual(t, pvcRelation, ref.Relation)
			}
		}
	}
}

// The Workspace controller publishes runtime failures on RuntimeReady; Ready
// copies the first unhealthy condition, which may be another one.
func TestPublishedStorageAndRuntimeReasonsBecomeFindings(t *testing.T) {
	t.Parallel()

	lost := &workspacesv1alpha1.Workspace{ObjectMeta: fixtureMeta("lost"), Status: workspacesv1alpha1.WorkspaceStatus{HomeVolumeClaimName: "lost-home", PodName: "lost-runtime", Conditions: []metav1.Condition{
		condition(workspacesv1alpha1.ConditionStorageReady, metav1.ConditionFalse, workspacesv1alpha1.ReasonVolumeClaimLost, "home PVC is missing", time.Minute),
		condition(workspacesv1alpha1.WorkspaceConditionRuntimeReady, metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonRuntimeMissing, "replacing runtime Pod", time.Minute),
		condition(workspacesv1alpha1.WorkspaceConditionReady, metav1.ConditionFalse, workspacesv1alpha1.ReasonVolumeClaimLost, "home PVC is missing", time.Minute),
	}}}
	terminal := &workspacesv1alpha1.Workspace{ObjectMeta: fixtureMeta("terminal"), Status: workspacesv1alpha1.WorkspaceStatus{HomeVolumeClaimName: "terminal-home", PodName: "terminal-runtime", Conditions: []metav1.Condition{
		condition(workspacesv1alpha1.ConditionStorageReady, metav1.ConditionTrue, workspacesv1alpha1.ReasonVolumeClaimBound, "", time.Hour),
		condition(workspacesv1alpha1.WorkspaceConditionRuntimeReady, metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonRuntimeTerminal, "Pod terminal-runtime phase=Failed: Evicted", time.Minute),
		condition(workspacesv1alpha1.WorkspaceConditionReady, metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonRuntimeTerminal, "Pod terminal-runtime phase=Failed: Evicted", time.Minute),
	}}}
	environment := &workspacesv1alpha1.WorkspaceEnvironment{ObjectMeta: fixtureMeta("env"), Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{CurrentVolumeClaimName: "env-current", Conditions: []metav1.Condition{
		condition(workspacesv1alpha1.ConditionStorageReady, metav1.ConditionFalse, workspacesv1alpha1.ReasonVolumeClaimConflict, "PVC is controlled by another object", time.Minute),
	}}}
	objects := []client.Object{lost, terminal, environment,
		&corev1.PersistentVolumeClaim{ObjectMeta: fixtureMeta("terminal-home")},
		&corev1.Pod{ObjectMeta: fixtureMeta("terminal-runtime"), Status: corev1.PodStatus{Phase: corev1.PodFailed}},
		&corev1.PersistentVolumeClaim{ObjectMeta: fixtureMeta("env-current")},
	}
	report := scanReport(t, fixtureClient(t, objects...))

	missing := findings(report, missingStorageCode)
	require.Len(t, missing, 1, "the published reason and the existence check report once")
	assert.Equal(t, lost.Name, missing[0].Resource.Name)
	assert.Contains(t, missing[0].Message, "home PVC is missing")

	runtime := findings(report, missingRuntimeCode)
	require.Len(t, runtime, 1)
	assert.Contains(t, runtime[0].Message, workspacesv1alpha1.WorkspaceReasonRuntimeMissing)

	terminated := requireFinding(t, report, "TerminalRuntimePod")
	assert.Equal(t, terminal.Name, terminated.Resource.Name)
	assert.Contains(t, terminated.Message, "phase=Failed")
	require.Len(t, terminated.Related, 1)
	assert.Equal(t, "terminal-runtime", terminated.Related[0].Name)

	conflict := requireFinding(t, report, "PVCConflict")
	assert.Equal(t, environment.Name, conflict.Resource.Name)
	assert.Equal(t, "warning", conflict.Severity)
}

func TestReadyStatusIsTrustedForOwnershipButNotExistence(t *testing.T) {
	t.Parallel()

	// The controller judges ownership; doctor only checks that what status names exists.
	workspace := &workspacesv1alpha1.Workspace{ObjectMeta: fixtureMeta(testWorkspaceName), Status: workspacesv1alpha1.WorkspaceStatus{HomeVolumeClaimName: "home", PodName: "runtime", Conditions: []metav1.Condition{
		condition(workspacesv1alpha1.ConditionStorageReady, metav1.ConditionTrue, workspacesv1alpha1.ReasonVolumeClaimBound, "", time.Hour),
		condition(workspacesv1alpha1.WorkspaceConditionReady, metav1.ConditionTrue, "Ready", "", time.Hour),
	}}}
	foreign := &corev1.PersistentVolumeClaim{ObjectMeta: fixtureMeta("home")}
	report := scanReport(t, fixtureClient(t, workspace, foreign))
	assert.Empty(t, findings(report, "PVCConflict"))
	assert.Empty(t, findings(report, missingStorageCode))
	requireFinding(t, report, missingRuntimeCode)
}

func TestDeletionFindingsUseDeletionBlocked(t *testing.T) {
	t.Parallel()

	deleting := func(meta metav1.ObjectMeta, deletingFor time.Duration) metav1.ObjectMeta {
		meta.Finalizers, meta.DeletionTimestamp = []string{"workspaces.rc.ayaka.io/cleanup"}, new(metav1.NewTime(auditNow.Add(-deletingFor)))
		return meta
	}
	blocked := &workspacesv1alpha1.Workspace{ObjectMeta: deleting(fixtureMeta("blocked"), 2*time.Hour), Status: workspacesv1alpha1.WorkspaceStatus{Conditions: []metav1.Condition{
		condition(workspacesv1alpha1.WorkspaceConditionDeletionBlocked, metav1.ConditionTrue, workspacesv1alpha1.WorkspaceReasonWaitingForExecutions, "WorkspaceExec build is running", time.Hour),
	}}}
	recent := &repositoriesv1alpha1.Worktree{ObjectMeta: deleting(fixtureMeta("recent"), 2*time.Hour), Status: repositoriesv1alpha1.WorktreeStatus{Conditions: []metav1.Condition{
		condition(repositoriesv1alpha1.WorktreeConditionDeletionBlocked, metav1.ConditionTrue, repositoriesv1alpha1.DeletionBlockedReasonWaitingForPods, "Pod helper uses the volume", time.Minute),
	}}}
	unpublished := &workspacesv1alpha1.Workspace{ObjectMeta: deleting(fixtureMeta("unpublished"), 2*time.Hour)}
	execution := terminalRecord("exec")
	execution.DeletionTimestamp = new(metav1.NewTime(auditNow.Add(-2 * time.Hour)))
	report := scanReport(t, fixtureClient(t, blocked, recent, unpublished, execution))

	byName := map[string]Finding{}

	for _, finding := range append(findings(report, "DeletionBlocker"), findings(report, "DeletionPending")...) {
		byName[finding.Resource.Name] = finding
	}

	assert.Equal(t, "DeletionBlocker", byName[blocked.Name].Code)
	assert.Equal(t, "DeletionBlocked=WaitingForExecutions for 1h0m0s: WorkspaceExec build is running", byName[blocked.Name].Message)
	assert.Equal(t, "DeletionPending", byName[recent.Name].Code, "age counts from the blocker's transition, not deletion start")
	assert.Contains(t, byName[recent.Name].Message, repositoriesv1alpha1.DeletionBlockedReasonWaitingForPods)
	assert.Equal(t, "DeletionBlocker", byName[unpublished.Name].Code)
	assert.Contains(t, byName[unpublished.Name].Message, "DeletionBlocked is not published")
	assert.Contains(t, byName[execution.Name].Message, "finalizers="+workspaceExecFinalizer, "kinds without DeletionBlocked fall back to finalizers")
	assert.NotContains(t, byName[execution.Name].Message, "DeletionBlocked")
}
