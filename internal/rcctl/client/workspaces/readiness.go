package workspaces

import (
	"slices"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
)

// ReadinessState is what a wait for a Ready Workspace does next.
type ReadinessState string

const (
	// ReadinessReady: the Workspace is Ready for the generation.
	ReadinessReady ReadinessState = "Ready"
	// ReadinessSuspended: the Workspace desired state is Suspended and the
	// controller has confirmed suspension at or after the generation.
	ReadinessSuspended ReadinessState = "Suspended"
	// ReadinessPending: the controller is still working; keep waiting.
	ReadinessPending ReadinessState = "Pending"
	// ReadinessUnschedulable: the runtime Pod waits for a node. An
	// autoscaling cluster reports every new Pod this way until a node joins,
	// so it is a reason to warn, not to fail.
	ReadinessUnschedulable ReadinessState = "Unschedulable"
	// ReadinessWorktreeInUse: a writable mount waits for another writer to
	// release its Worktree. The mount stays in spec and starts later.
	ReadinessWorktreeInUse ReadinessState = "WorktreeInUse"
	// ReadinessAdmissionRejected: the API server rejected the runtime Pod or
	// Home PVC. The controller keeps retrying.
	ReadinessAdmissionRejected ReadinessState = "AdmissionRejected"
	// ReadinessRuntimeUnresolved: the Workspace cannot be planned, for
	// example because RuntimeDefinitions tie or conflict with it.
	ReadinessRuntimeUnresolved ReadinessState = "RuntimeUnresolved"
	// ReadinessFailed: the Workspace reports a failure that does not clear by
	// waiting.
	ReadinessFailed ReadinessState = "Failed"
)

// Readiness is the state of a Workspace for one generation, and the
// condition that explains it (nil when the controller has published none).
type Readiness struct {
	State     ReadinessState
	Condition *metav1.Condition
}

// planWaitReasons are RuntimeResolved reasons that clear without a spec
// change: the Workspace waits for an Environment to build or bind.
var planWaitReasons = []string{
	workspaceobj.ReasonEnvironmentNotReady,
	workspaceobj.ReasonEnvironmentVolumePending,
}

// transientReasons are Ready reasons of work in progress. Ready copies the
// first counted condition that is not healthy, so these come from
// StorageReady, RuntimeReady, MountsReady, or a need they wait for.
var transientReasons = []string{
	workspaceobj.ReasonProvisioning,
	string(workspacesv1alpha1.WorkspaceReasonDockerVolumeProvisioning),
	string(workspacesv1alpha1.WorkspaceReasonRestoring),
	string(workspacesv1alpha1.WorkspaceReasonVolumeSnapshotFallback),
	workspaceobj.ReasonStarting,
	workspaceobj.ReasonReplacing,
	workspaceobj.ReasonStopping,
	workspaceobj.ReasonMounting,
	workspaceobj.ReasonUnmounting,
	workspaceobj.ReasonHotMountCleanup,
	workspaceobj.ReasonWorktreeNotReady,
	workspaceobj.ReasonRepositoryNotReady,
	workspaceobj.ReasonEnvironmentNotReady,
	workspaceobj.ReasonEnvironmentVolumePending,
	// The controller labeled a referenced Secret and waits for the cache to
	// show the label.
	workspaceobj.ReasonSecretLabeled,
	// The controller reports a missing runtime Pod for one pass before it
	// creates the replacement.
	workspacesv1alpha1.WorkspaceReasonRuntimeMissing,
}

// ReadinessTransient reports whether a Ready reason names work in progress.
func ReadinessTransient(reason string) bool {
	return slices.Contains(transientReasons, reason)
}

// ClassifyReadiness decides what a wait for workspace to be Ready at
// generation does next. It reads conditions only at or after generation, so a
// failure of an older spec never ends a wait for a newer one. A
// RuntimeResolved failure is reported as such, because Ready names it only
// while no runtime Pod runs.
func ClassifyReadiness(workspace *workspacesv1alpha1.Workspace, generation int64) Readiness {
	all := workspace.Status.Conditions
	ready := meta.FindStatusCondition(all, workspacesv1alpha1.WorkspaceConditionReady)

	if conditions.ReadyAtGeneration(all, workspacesv1alpha1.WorkspaceConditionReady, generation, workspace.Status.ObservedGeneration) {
		return Readiness{State: ReadinessReady, Condition: ready}
	}

	if !falseAt(ready, generation) {
		return Readiness{State: ReadinessPending, Condition: ready}
	}

	if resolved := meta.FindStatusCondition(all, workspacesv1alpha1.WorkspaceConditionRuntimeResolved); falseAt(resolved, generation) && !slices.Contains(planWaitReasons, resolved.Reason) {
		return Readiness{State: ReadinessRuntimeUnresolved, Condition: resolved}
	}

	if runtime := meta.FindStatusCondition(all, workspacesv1alpha1.WorkspaceConditionRuntimeReady); falseAt(runtime, generation) && runtime.Reason == workspacesv1alpha1.WorkspaceReasonUnschedulable {
		return Readiness{State: ReadinessUnschedulable, Condition: runtime}
	}

	switch {
	case workspace.Spec.DesiredState == workspacesv1alpha1.WorkspaceDesiredStateSuspended &&
		workspace.Status.ObservedGeneration >= generation &&
		(ready.Reason == workspaceobj.ReasonSuspended || workspaceobj.IsSuspendedArchiveReason(ready.Reason)):
		return Readiness{State: ReadinessSuspended, Condition: ready}
	case ready.Reason == workspaceobj.ReasonWorktreeInUse:
		return Readiness{State: ReadinessWorktreeInUse, Condition: ready}
	case ready.Reason == workspacesv1alpha1.WorkspaceReasonAdmissionRejected:
		return Readiness{State: ReadinessAdmissionRejected, Condition: ready}
	case ReadinessTransient(ready.Reason):
		return Readiness{State: ReadinessPending, Condition: ready}
	default:
		return Readiness{State: ReadinessFailed, Condition: ready}
	}
}

func falseAt(condition *metav1.Condition, generation int64) bool {
	return condition != nil && condition.Status == metav1.ConditionFalse && condition.ObservedGeneration >= generation
}
