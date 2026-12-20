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
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspacesmodel "github.com/nekomeowww/rc/internal/models/workspaces"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// runtimeActivityTimeout bounds the activity query at an idle deadline so an
// unresponsive runtime cannot hold the shared retention worker.
const runtimeActivityTimeout = 15 * time.Second

// HistoryPruner applies a retention policy to one supervisor's history.
type HistoryPruner = workspaceobj.HistoryPruner

// ActivityReader reads the work a running supervisor recorded.
type ActivityReader = workspaceobj.ActivityReader

// WorkspaceRetentionReconciler applies idle suspension and deletes Workspaces
// whose retention policy has expired independently of runtime topology health.
type WorkspaceRetentionReconciler struct { //nolint:revive // Preserves exported controller name across CRD subpackage split.
	client.Client

	// APIReader is required. It bypasses the informer cache for destructive
	// lifecycle decisions.
	APIReader client.Reader
	// History prunes each running supervisor's finished process records.
	History workspaceobj.HistoryPruner
	// Activity reads the work a running supervisor recorded, such as tool
	// calls served by a resident agent. It is asked only before an idle
	// suspension, never polled. Nil disables the check.
	Activity workspaceobj.ActivityReader
	// Clock supplies the current time for deadline evaluation; defaults to clock.RealClock{}.
	Clock clock.PassiveClock
	// Config supplies hot-reloaded lifecycle deadlines when non-nil.
	Config *managerconfig.Store

	retention     *workspaceobj.HistoryRetention
	retentionOnce sync.Once
	runnerOnce    sync.Once
	runner        *reconcilex.Runner[*workspacesv1alpha1.Workspace]
}

// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces,verbs=get;list;watch;update;patch;delete
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaceexecs,verbs=get;list;watch;update;patch

type retentionReopenKey struct{}

// Reconcile advances the idle -> suspended -> deleted policy and history
// retention on the running supervisor.
// It reads process state independently of runtime dependencies, and persists
// clocks in status so controller restarts do not reset the recovery window.
//
//nolint:nonamedreturns // returnedErr is joined with deferred admission reopen.
func (r *WorkspaceRetentionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (result ctrl.Result, returnedErr error) {
	var admissionMayBeClosed bool

	ctx = context.WithValue(ctx, retentionReopenKey{}, &admissionMayBeClosed)

	// A crash leaves the fence closed. Run after Scope.Flush so reopening never
	// conflicts with status publication, and skip the live GET on normal passes.
	defer func() {
		if !admissionMayBeClosed {
			return
		}

		session := reconcilex.NewSession(ctx, r.kube())
		current := new(workspacesv1alpha1.Workspace)

		err := session.Kube().LiveReader().Get(ctx, req.NamespacedName, current)
		if err != nil {
			returnedErr = errors.Join(returnedErr, client.IgnoreNotFound(err))
			return
		}

		returnedErr = errors.Join(returnedErr, workspacesmodel.ReopenAdmission(session, current))
	}()

	return r.ensureRunner().Reconcile(ctx, req)
}

// SetupWithManager sets up the WorkspaceRetention controller with the Manager.
func (r *WorkspaceRetentionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacesv1alpha1.Workspace{}).
		Watches(&workspacesv1alpha1.WorkspaceExec{}, handler.EnqueueRequestsFromMapFunc(workspaceForProcess)).
		Owns(&corev1.Pod{}).
		Named("workspaces-workspace-retention").
		Complete(r)
}

func (r *WorkspaceRetentionReconciler) kube() *reconcilex.Kube {
	return reconcilex.NewKube(r.Client, reconcilex.WithLiveReader(r.APIReader))
}

func (r *WorkspaceRetentionReconciler) ensureRunner() *reconcilex.Runner[*workspacesv1alpha1.Workspace] {
	r.runnerOnce.Do(func() {
		r.runner = reconcilex.NewRunner(
			"workspaces-workspace-retention",
			r.kube(),
			func() *workspacesv1alpha1.Workspace { return new(workspacesv1alpha1.Workspace) },
			reconcilex.WithLiveFetch[*workspacesv1alpha1.Workspace](),
			reconcilex.WithRunnerOptimisticLock[*workspacesv1alpha1.Workspace](),
			reconcilex.WithClock[*workspacesv1alpha1.Workspace](reconcilex.NewDynamicClock(func() clock.PassiveClock { return r.Clock })),
			reconcilex.WithReconciler(r.reconcileRetention),
		)
	})

	return r.runner
}

func markRetentionAdmissionMayBeClosed(ctx context.Context) {
	if flag, ok := ctx.Value(retentionReopenKey{}).(*bool); ok && flag != nil {
		*flag = true
	}
}

func (r *WorkspaceRetentionReconciler) reconcileRetention(ctx *reconcilex.Context[*workspacesv1alpha1.Workspace]) error {
	ws := ctx.Object()
	if ws.Status.ExecutionAdmissionClosed {
		markRetentionAdmissionMayBeClosed(ctx)
	}

	// Planning reads the cache; deleteExpired closes admission and rechecks
	// through the live APIReader before any destructive request.
	summary, err := workspaceexecs.SummarizeForWorkspace(ctx, ws)
	if err != nil {
		return err
	}

	processes := workspaceobj.WorkspaceProcesses{
		Active:         int32(summary.Active),
		Any:            summary.Any,
		LastCompletion: summary.LastCompletion,
	}

	now := ctx.Now()

	leaseExpiry, err := workspacesmodel.SweepExecutorLeases(ctx, ws, now)
	if err != nil {
		return err
	}

	if !leaseExpiry.IsZero() && workspacesmodel.CanWakeExecutor(ws) {
		// The lifecycle owner alone changes desiredState; optimistic patch serializes wake.
		before := ws.DeepCopy()
		candidate := ws.DeepCopy()
		candidate.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
		delete(candidate.Annotations, workspacesmodel.IdleGenerationAnnotation)

		err = r.Patch(ctx, candidate, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
		if err != nil {
			return fmt.Errorf("wake executor Workspace: %w", err)
		}

		return reconcilex.RequeueAfter(workspaceobj.DefaultDependencyRequeue)
	}

	deadlines := r.recordActivity(ws, processes, now, leaseExpiry)

	switch {
	case deadlines.MaxRunSuspendAt != nil && !now.Before(*deadlines.MaxRunSuspendAt):
		return r.checkpointAndSuspend(ctx, ws, workspacesv1alpha1.WorkspaceAutomaticSuspendMaxRunDuration, true, "Requested Workspace suspension at its maximum run duration")

	case deadlines.IdleSuspendAt != nil && !now.Before(*deadlines.IdleSuspendAt):
		postponed, err := r.postponeForRuntimeActivity(ctx, ctx.Scope, now)
		if err != nil {
			return err
		}
		if postponed > 0 {
			return reconcilex.RequeueAfter(postponed)
		}

		return r.checkpointAndSuspend(ctx, ws, workspacesv1alpha1.WorkspaceAutomaticSuspendIdle, false, "Requested idle Workspace suspension")

	case deadlines.DeleteAt != nil && !now.Before(*deadlines.DeleteAt):
		err = ctx.Checkpoint()
		if err != nil {
			return err
		}

		markRetentionAdmissionMayBeClosed(ctx)

		deleted, err := r.deleteExpired(ctx, ws.DeepCopy())
		if err != nil {
			return err
		}
		if deleted {
			return reconcilex.Stop()
		}

	default:
		ctx.RequeueAfter(deadlines.RequeueAfter(now))
	}

	r.retentionOnce.Do(func() {
		r.retention = workspaceobj.NewHistoryRetention(ctx.Kube().LiveReader(), r.History, ctx.Clock())
	})
	ctx.RequeueAfter(r.retention.Sync(ctx, ws, ws.Status.RuntimePodName, ws.Spec.ExecutionRetention))

	return nil
}

func (r *WorkspaceRetentionReconciler) checkpointAndSuspend(
	ctx *reconcilex.Context[*workspacesv1alpha1.Workspace],
	ws *workspacesv1alpha1.Workspace,
	reason string,
	stopRunning bool,
	logMsg string,
) error {
	err := ctx.Checkpoint()
	if err != nil {
		return err
	}

	if stopRunning {
		// The maximum run ignores activity: stop running executions so the
		// runtime controller, which waits for them, can stop compute.
		err = r.stopExecutions(ctx, ws)
		if err != nil {
			return err
		}
	}

	err = r.requestSuspension(ctx, ws.DeepCopy(), reason)
	if err != nil {
		return err
	}

	logf.FromContext(ctx).Info(logMsg, "name", ws.Name)

	return reconcilex.Stop()
}

func (r *WorkspaceRetentionReconciler) lifecycleTimeouts() workspaceobj.LifecycleTimeouts {
	timeouts := workspaceobj.DefaultLifecycleTimeouts()
	if r.Config == nil {
		return timeouts
	}

	snap := r.Config.Current()
	if snap == nil {
		return timeouts
	}

	lc := snap.Config.Lifecycle
	if lc.WorkspaceStartTimeout != nil && lc.WorkspaceStartTimeout.Duration > 0 {
		timeouts.StartTimeout = lc.WorkspaceStartTimeout.Duration
	}
	if lc.TemporaryWorkspaceStartTimeout != nil && lc.TemporaryWorkspaceStartTimeout.Duration > 0 {
		timeouts.TempStartTimeout = lc.TemporaryWorkspaceStartTimeout.Duration
	}
	if lc.TemporaryWorkspaceCleanupDelay != nil && lc.TemporaryWorkspaceCleanupDelay.Duration > 0 {
		timeouts.TempCleanupDelay = lc.TemporaryWorkspaceCleanupDelay.Duration
	}

	return timeouts
}

func (r *WorkspaceRetentionReconciler) recordActivity(
	ws *workspacesv1alpha1.Workspace,
	processes workspaceobj.WorkspaceProcesses,
	now time.Time,
	leaseExpiry time.Time,
) workspaceobj.WorkspaceDeadlines {
	previousLifecycle := ws.Status.Lifecycle
	active := processes.Active > 0

	activity := ws.CreationTimestamp.Time
	if previous := ws.Status.LastActivityTime; previous != nil && previous.After(activity) {
		activity = previous.Time
	}

	ready := meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
	if ready != nil && ready.Status == metav1.ConditionTrue && ready.LastTransitionTime.After(activity) {
		activity = ready.LastTransitionTime.Time
	}
	if completion := processes.LastCompletion; completion != nil && completion.After(activity) {
		activity = completion.Time
	}

	workspaceobj.RecordRun(ws, ready)

	if ws.Status.SuspendedAt != nil && (ws.Spec.DesiredState != workspacesv1alpha1.WorkspaceDesiredStateSuspended || active ||
		(ready != nil && (ready.Status == metav1.ConditionTrue || ready.Reason == workspaceobj.ReasonStopping))) {
		ws.Status.SuspendedAt = nil
		activity = now
	}
	if activity.IsZero() {
		activity = now
	}
	if !ws.Status.LastActivityTime.Equal(&metav1.Time{Time: activity}) {
		stamp := metav1.NewTime(activity)
		ws.Status.LastActivityTime = &stamp
	}

	// Stamp SuspendedAt once the runtime controller confirms suspension at the
	// current generation so confirmed suspension keeps its own durable clock.
	if !active && !ws.Spec.IsTemporary() && ws.Status.SuspendedAt == nil && workspaceobj.IsSuspendedConfirmed(ws) {
		stamp := metav1.NewTime(now)
		ws.Status.SuspendedAt = &stamp
	}

	deadlines := workspaceobj.LifecycleDeadlinesWithTimeouts(ws, processes, r.lifecycleTimeouts())
	if !leaseExpiry.IsZero() && ws.Spec.DesiredState != workspacesv1alpha1.WorkspaceDesiredStateSuspended {
		deadlines.IdleSuspendAt = nil
		deadlines.Recheck = leaseExpiry.Sub(now)
	}

	ws.Status.Lifecycle = deadlines.Status(processes.Active, previousLifecycle)

	return deadlines
}

func recordPostponedIdle(ws *workspacesv1alpha1.Workspace, activityTime, deadline time.Time) {
	stamp := metav1.NewTime(activityTime)
	ws.Status.LastActivityTime = &stamp
	if ws.Status.Lifecycle != nil {
		ws.Status.Lifecycle.IdleSuspendAt = workspaceobj.CeilSecond(&deadline)
	}
}

func (r *WorkspaceRetentionReconciler) postponeForRuntimeActivity(
	ctx context.Context,
	scope *reconcilex.Scope[*workspacesv1alpha1.Workspace],
	now time.Time,
) (time.Duration, error) {
	ws := scope.Object()
	if r.Activity == nil || ws.Status.RuntimePodName == "" || ws.Spec.IdleTimeout == nil {
		return 0, nil
	}

	pod, err := scope.Kube().GetOne[*corev1.Pod](ctx, client.ObjectKey{Namespace: ws.Namespace, Name: ws.Status.RuntimePodName})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return 0, nil
		}

		return 0, fmt.Errorf("get runtime Pod for activity: %w", err)
	}
	if pod.Status.Phase != corev1.PodRunning || !pod.DeletionTimestamp.IsZero() {
		return 0, nil
	}

	platform, err := rcplatform.FromPod(pod)
	if err != nil {
		return 0, fmt.Errorf("resolve runtime platform for activity: %w", err)
	}

	queryCtx, cancel := context.WithTimeout(ctx, runtimeActivityTimeout)
	defer cancel()

	activity, err := r.Activity.LastActivity(queryCtx, platform.ProcessTarget(ws.Namespace, pod.Name, workspaceobj.RuntimeContainerName))
	if err != nil {
		if errors.Is(err, processruntime.ErrActivityUnsupported) {
			return 0, nil
		}

		deadline := now.Add(ws.Spec.IdleTimeout.Duration)
		recordPostponedIdle(ws, now, deadline)

		checkpointErr := scope.Checkpoint(ctx)
		if checkpointErr != nil {
			return 0, errors.Join(fmt.Errorf("read runtime activity: %w", err), fmt.Errorf("record unread runtime activity: %w", checkpointErr))
		}

		logf.FromContext(ctx).Info("Postponed idle Workspace suspension: runtime activity could not be read", "name", ws.Name, "idleSuspendAt", deadline, "error", err.Error())

		return deadline.Sub(now), nil
	}

	if activity.LastActivity == nil || ws.Status.LastActivityTime == nil || !activity.LastActivity.After(ws.Status.LastActivityTime.Time) {
		return 0, nil
	}

	deadline := activity.LastActivity.Add(ws.Spec.IdleTimeout.Duration)
	if !deadline.After(now) {
		return 0, nil
	}

	recordPostponedIdle(ws, *activity.LastActivity, deadline)
	logf.FromContext(ctx).V(1).Info("Postponed idle Workspace suspension for runtime activity", "name", ws.Name, "idleSuspendAt", deadline)

	return deadline.Sub(now), nil
}

func (r *WorkspaceRetentionReconciler) requestSuspension(ctx context.Context, ws *workspacesv1alpha1.Workspace, reason string) error {
	if ws.Annotations == nil {
		ws.Annotations = make(map[string]string)
	}

	delete(ws.Annotations, workspacesmodel.IdleGenerationAnnotation)
	if reason == workspacesv1alpha1.WorkspaceAutomaticSuspendIdle {
		// Commit wake permission in the same CAS as desiredState=Suspended.
		ws.Annotations[workspacesmodel.IdleGenerationAnnotation] = strconv.FormatInt(ws.Generation+1, 10)
	}

	ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended

	err := r.Update(ctx, ws)
	if err != nil {
		return fmt.Errorf("suspend Workspace: %w", err)
	}

	before := ws.DeepCopy()
	if ws.Status.Lifecycle == nil {
		ws.Status.Lifecycle = &workspacesv1alpha1.WorkspaceLifecycleStatus{}
	}

	ws.Status.Lifecycle.LastAutomaticSuspendReason = reason

	err = r.Status().Patch(ctx, ws, client.MergeFrom(before))
	if err != nil {
		return fmt.Errorf("record automatic suspend reason: %w", err)
	}

	return nil
}

func (r *WorkspaceRetentionReconciler) stopExecutions(ctx *reconcilex.Context[*workspacesv1alpha1.Workspace], ws *workspacesv1alpha1.Workspace) error {
	processes, err := workspaceexecs.FindManyInWorkspace(ctx, ws)
	if err != nil {
		return fmt.Errorf("list Workspace processes: %w", err)
	}

	for index := range processes {
		process := &processes[index]
		if process.Status.Phase.Terminal() || process.Spec.DesiredState == workspacesv1alpha1.WorkspaceExecDesiredStateStopped {
			continue
		}

		before := process.DeepCopy()
		process.Spec.DesiredState = workspacesv1alpha1.WorkspaceExecDesiredStateStopped

		err = r.Patch(ctx, process, client.MergeFrom(before))
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("stop WorkspaceExec %s: %w", process.Name, err)
		}

		logf.FromContext(ctx).Info("Stopped WorkspaceExec at the Workspace maximum run duration", "name", process.Name, "workspace", ws.Name)
	}

	return nil
}

func (r *WorkspaceRetentionReconciler) deleteExpired(ctx *reconcilex.Context[*workspacesv1alpha1.Workspace], ws *workspacesv1alpha1.Workspace) (bool, error) {
	err := workspacesmodel.CloseAdmission(ctx, ws)
	if err != nil {
		return false, err
	}

	// Close before scanning: no execution can now cross controller admission.
	summary, err := workspaceexecs.SummarizeLiveForWorkspace(ctx, ws)
	if err != nil || summary.Active > 0 {
		return false, err
	}

	// Keep the closed gate's ResourceVersion and UID preconditions.
	err = r.Delete(ctx, ws, client.Preconditions{UID: &ws.UID, ResourceVersion: &ws.ResourceVersion})
	if err != nil && !apierrors.IsNotFound(err) {
		return false, fmt.Errorf("delete expired Workspace: %w", err)
	}

	logf.FromContext(ctx).Info("Requested expired Workspace deletion", "name", ws.Name)

	return true, nil
}
