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
	"github.com/nekomeowww/rc/internal/executorlease"
	"github.com/nekomeowww/rc/internal/managerconfig"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	workspaceadmission "github.com/nekomeowww/rc/internal/workspaceadmission"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	temporaryWorkspaceCleanupDelay = 5 * time.Minute
	temporaryWorkspaceStartTimeout = 15 * time.Minute
	// workspaceStartTimeout is the least idle time a starting Workspace gets
	// before it is Ready, so a short idleTimeout does not cut a cold start
	// or a large archived-home restore.
	workspaceStartTimeout = time.Hour
	// runtimeActivityTimeout bounds the activity query at an idle deadline.
	// A runtime that accepts the exec but never answers must not hold the
	// retention worker, which every Workspace's deadlines share.
	runtimeActivityTimeout = 15 * time.Second
)

// WorkspaceRetentionReconciler applies idle suspension and deletes Workspaces
// whose retention policy has expired independently of runtime topology health.
type WorkspaceRetentionReconciler struct {
	client.Client

	// APIReader is required. It bypasses the informer cache for destructive
	// lifecycle decisions.
	APIReader client.Reader
	// History prunes each running supervisor's finished process records.
	History HistoryPruner
	// Activity reads the work a running supervisor recorded, such as tool
	// calls served by a resident agent. It is asked only before an idle
	// suspension, never polled. Nil disables the check.
	Activity ActivityReader
	// Clock supplies the current time for deadline evaluation; defaults to clock.RealClock{}.
	Clock clock.PassiveClock
	// Config supplies hot-reloaded lifecycle deadlines when non-nil.
	Config *managerconfig.Store

	retention     *historyRetention
	retentionOnce sync.Once
	runnerOnce    sync.Once
	runner        *reconcilex.Runner[*workspacesv1alpha1.Workspace]
}

// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces,verbs=get;list;watch;update;patch;delete
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaceexecs,verbs=get;list;watch;update;patch

// Reconcile advances the idle -> suspended -> deleted policy and history
// retention on the running supervisor.
// It reads process state independently of runtime dependencies, and persists
// clocks in status so controller restarts do not reset the recovery window.
//
//nolint:nonamedreturns // returnedErr is joined with deferred admission reopen
func (r *WorkspaceRetentionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (result ctrl.Result, returnedErr error) {
	// A crash leaves the fence closed. Re-evaluate policy on restart, and
	// reopen on cancellation/failure. Once DELETE succeeds, Reopen is a no-op.
	defer func() {
		gate := workspaceadmission.Gate{
			Client: r.Client,
			Reader: r.kube().LiveReader(),
		}
		returnedErr = errors.Join(returnedErr, reopenAdmissionIfClosed(ctx, gate, req.NamespacedName))
	}()

	return r.getRunner().Reconcile(ctx, req)
}

// SetupWithManager sets up the controller with the Manager.
func (r *WorkspaceRetentionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacesv1alpha1.Workspace{}).
		Watches(&workspacesv1alpha1.WorkspaceExec{}, handler.EnqueueRequestsFromMapFunc(retentionTargetForProcess(workspacesv1alpha1.WorkspaceExecTargetWorkspace))).
		Owns(&corev1.Pod{}).
		Named("workspaces-workspace-retention").
		Complete(r)
}

func (r *WorkspaceRetentionReconciler) kube() *reconcilex.Kube {
	return reconcilex.NewKube(
		r.Client,
		reconcilex.WithLiveReader(r.APIReader),
	)
}

type reconcilerClock struct {
	get func() clock.PassiveClock
}

func (c reconcilerClock) Now() time.Time {
	return reconcilex.ClockOrReal(c.get()).Now()
}

func (c reconcilerClock) Since(ts time.Time) time.Duration {
	return c.Now().Sub(ts)
}

func (r *WorkspaceRetentionReconciler) getRunner() *reconcilex.Runner[*workspacesv1alpha1.Workspace] {
	r.runnerOnce.Do(func() {
		r.runner = reconcilex.NewRunner(
			"workspaces-workspace-retention",
			r.kube(),
			func() *workspacesv1alpha1.Workspace {
				return new(workspacesv1alpha1.Workspace)
			},
			reconcilex.WithLiveFetch[*workspacesv1alpha1.Workspace](),
			reconcilex.WithRunnerOptimisticLock[*workspacesv1alpha1.Workspace](),
			reconcilex.WithClock[*workspacesv1alpha1.Workspace](reconcilerClock{
				get: func() clock.PassiveClock {
					return r.Clock
				},
			}),
			reconcilex.WithSteps(
				reconcilex.StepFunc("reconcile-retention", r.reconcileRetention),
			),
		)
	})

	return r.runner
}

func reopenAdmissionIfClosed(ctx context.Context, gate workspaceadmission.Gate, key client.ObjectKey) error {
	current := new(workspacesv1alpha1.Workspace)

	err := gate.Reader.Get(ctx, key, current)
	if err != nil {
		return client.IgnoreNotFound(err)
	}

	if !current.DeletionTimestamp.IsZero() || !current.Status.ExecutionAdmissionClosed {
		return nil
	}

	return gate.Reopen(ctx, current)
}

func (r *WorkspaceRetentionReconciler) reconcileRetention(
	ctx context.Context,
	scope *reconcilex.Scope[*workspacesv1alpha1.Workspace],
) error {
	workspace := scope.Object()

	// Planning reads the cache; deleteExpired closes admission and rechecks
	// through the API reader before any destructive request.
	processes, err := listWorkspaceProcesses(ctx, r.Client, workspace)
	if err != nil {
		return err
	}

	now := scope.Now()

	leaseExpiry, err := executorlease.Sweep(ctx, r.Client, scope.Kube().LiveReader(), workspace, now)
	if err != nil {
		return err
	}

	if !leaseExpiry.IsZero() && executorlease.CanWake(workspace) {
		// The lifecycle owner alone changes desiredState. The optimistic patch
		// serializes wake against an owner edit, deletion, or another acquisition.
		before := workspace.DeepCopy()
		candidate := workspace.DeepCopy()
		candidate.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
		delete(candidate.Annotations, executorlease.IdleGenerationAnnotation)

		err := r.Patch(ctx, candidate, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
		if err != nil {
			return fmt.Errorf("wake executor Workspace: %w", err)
		}

		return reconcilex.RequeueAfter(workspaceDependencyRequeue)
	}

	deadlines := r.recordActivity(workspace, processes, now, leaseExpiry)

	switch {
	case deadlines.maxRunSuspendAt != nil && !now.Before(*deadlines.maxRunSuspendAt):
		err := scope.Checkpoint(ctx)
		if err != nil {
			return err
		}

		// The maximum run ignores activity: stop running executions so the
		// runtime controller, which waits for them, can stop compute.
		err = r.stopExecutions(ctx, workspace)
		if err != nil {
			return err
		}

		err = r.requestSuspension(ctx, workspace.DeepCopy(), workspacesv1alpha1.WorkspaceAutomaticSuspendMaxRunDuration)
		if err != nil {
			return err
		}

		logf.FromContext(ctx).Info("Requested Workspace suspension at its maximum run duration", "name", workspace.Name)

		return reconcilex.Done()
	case deadlines.idleSuspendAt != nil && !now.Before(*deadlines.idleSuspendAt):
		postponed, err := r.postponeForRuntimeActivity(ctx, scope, now)
		if err != nil {
			return err
		}

		if postponed > 0 {
			return reconcilex.RequeueAfter(postponed)
		}

		err = scope.Checkpoint(ctx)
		if err != nil {
			return err
		}

		err = r.requestSuspension(ctx, workspace.DeepCopy(), workspacesv1alpha1.WorkspaceAutomaticSuspendIdle)
		if err != nil {
			return err
		}

		logf.FromContext(ctx).Info("Requested idle Workspace suspension", "name", workspace.Name)

		return reconcilex.Done()
	case deadlines.deleteAt != nil && !now.Before(*deadlines.deleteAt):
		err := scope.Checkpoint(ctx)
		if err != nil {
			return err
		}

		deleted, err := r.deleteExpired(ctx, workspace.DeepCopy())
		if err != nil {
			return err
		}

		if deleted {
			return reconcilex.Done()
		}
	default:
		scope.RequeueAfter(deadlines.requeueAfter(now))
	}

	r.retentionOnce.Do(func() {
		r.retention = newHistoryRetention(scope.Kube().LiveReader(), r.History, scope.Clock())
	})
	scope.RequeueAfter(r.retention.reconcile(ctx, workspace, workspace.Status.RuntimePodName, workspace.Spec.ExecutionRetention))

	return nil
}

func (r *WorkspaceRetentionReconciler) lifecycleTimeouts() lifecycleTimeouts {
	timeouts := defaultLifecycleTimeouts()
	if r.Config == nil {
		return timeouts
	}

	snap := r.Config.Current()
	if snap == nil {
		return timeouts
	}

	lc := snap.Config.Lifecycle
	if lc.WorkspaceStartTimeout != nil && lc.WorkspaceStartTimeout.Duration > 0 {
		timeouts.startTimeout = lc.WorkspaceStartTimeout.Duration
	}

	if lc.TemporaryWorkspaceStartTimeout != nil && lc.TemporaryWorkspaceStartTimeout.Duration > 0 {
		timeouts.tempStartTimeout = lc.TemporaryWorkspaceStartTimeout.Duration
	}

	if lc.TemporaryWorkspaceCleanupDelay != nil && lc.TemporaryWorkspaceCleanupDelay.Duration > 0 {
		timeouts.tempCleanupDelay = lc.TemporaryWorkspaceCleanupDelay.Duration
	}

	return timeouts
}

// recordActivity advances the durable clocks and updates status.lifecycle on
// workspace; Scope flushes the change with optimistic locking. Activity also
// advances when execution history is later deleted. Attach is deliberately not
// activity: an active execution already protects the Workspace, even when
// detached.
func (r *WorkspaceRetentionReconciler) recordActivity(workspace *workspacesv1alpha1.Workspace, processes workspaceProcesses, now, leaseExpiry time.Time) workspaceDeadlines {
	previousLifecycle := workspace.Status.Lifecycle
	active := processes.active > 0

	activity := workspace.CreationTimestamp.Time
	if previous := workspace.Status.LastActivityTime; previous != nil && previous.After(activity) {
		activity = previous.Time
	}

	ready := meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
	if ready != nil && ready.Status == metav1.ConditionTrue && ready.LastTransitionTime.After(activity) {
		activity = ready.LastTransitionTime.Time
	}

	if completion := processes.lastCompletion; completion != nil && completion.After(activity) {
		activity = completion.Time
	}

	recordRun(workspace, ready)

	if workspace.Status.SuspendedAt != nil && (workspace.Spec.DesiredState != workspacesv1alpha1.WorkspaceDesiredStateSuspended || active) {
		workspace.Status.SuspendedAt = nil
		activity = now
	}

	if activity.IsZero() {
		activity = now
	}

	if !workspace.Status.LastActivityTime.Equal(&metav1.Time{Time: activity}) {
		stamp := metav1.NewTime(activity)
		workspace.Status.LastActivityTime = &stamp
	}
	// Legacy Suspended objects have no trustworthy timestamp: Ready=False may
	// have started at Stopping or a failure. Grant the complete recovery window.
	if !active && !workspace.Spec.IsTemporary() && workspace.Spec.DesiredState == workspacesv1alpha1.WorkspaceDesiredStateSuspended &&
		workspace.Status.SuspendedAt == nil && suspendedDeletionEnabled(workspace) {
		stamp := metav1.NewTime(now)
		workspace.Status.SuspendedAt = &stamp
	}

	deadlines := lifecycleDeadlinesWithTimeouts(workspace, processes, r.lifecycleTimeouts())
	if !leaseExpiry.IsZero() && workspace.Spec.DesiredState != workspacesv1alpha1.WorkspaceDesiredStateSuspended {
		deadlines.idleSuspendAt = nil
		deadlines.recheck = leaseExpiry.Sub(now)
	}

	workspace.Status.Lifecycle = deadlines.status(processes.active, previousLifecycle)

	return deadlines
}

// recordRun starts the run clock at the first Ready of a run and clears it
// once suspension is confirmed. A runtime Pod restart within a run keeps it,
// so restarts cannot extend the maximum run.
func recordRun(workspace *workspacesv1alpha1.Workspace, ready *metav1.Condition) {
	switch {
	case workspace.Spec.DesiredState == workspacesv1alpha1.WorkspaceDesiredStateSuspended:
		if ready != nil && ready.Status == metav1.ConditionFalse && ready.Reason == reasonSuspended {
			workspace.Status.RunningSince = nil
		}
	case workspace.Status.RunningSince == nil && ready != nil && ready.Status == metav1.ConditionTrue:
		started := ready.LastTransitionTime
		workspace.Status.RunningSince = &started
	}
}

// postponeForRuntimeActivity asks the running supervisor for activity it
// recorded, such as tool calls served by a resident agent, before an idle
// suspension. Newer activity advances the idle clock, and the returned wait
// is the new deadline. A query the supervisor does not answer is unknown
// activity, not idleness: it restarts the idle clock (see
// postponeForUnreadActivity); maxRunDuration bounds how long that can last.
func (r *WorkspaceRetentionReconciler) postponeForRuntimeActivity(
	ctx context.Context,
	scope *reconcilex.Scope[*workspacesv1alpha1.Workspace],
	now time.Time,
) (time.Duration, error) {
	workspace := scope.Object()
	if r.Activity == nil || workspace.Status.RuntimePodName == "" || workspace.Spec.IdleTimeout == nil {
		return 0, nil
	}

	pod := new(corev1.Pod)

	err := scope.Kube().GetLive(ctx, client.ObjectKey{
		Namespace: workspace.Namespace,
		Name:      workspace.Status.RuntimePodName,
	}, pod)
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

	activity, err := r.Activity.LastActivity(queryCtx, platform.ProcessTarget(workspace.Namespace, pod.Name, runtimeContainerName))
	if err != nil {
		if errors.Is(err, processruntime.ErrActivityUnsupported) {
			return 0, nil
		}

		return r.postponeForUnreadActivity(ctx, scope, now, err)
	}

	if activity.LastActivity == nil || workspace.Status.LastActivityTime == nil || !activity.LastActivity.After(workspace.Status.LastActivityTime.Time) {
		return 0, nil
	}

	deadline := activity.LastActivity.Add(workspace.Spec.IdleTimeout.Duration)
	if !deadline.After(now) {
		return 0, nil
	}

	stamp := metav1.NewTime(*activity.LastActivity)

	workspace.Status.LastActivityTime = &stamp
	if workspace.Status.Lifecycle != nil {
		workspace.Status.Lifecycle.IdleSuspendAt = ceilSecond(&deadline)
	}

	logf.FromContext(ctx).V(1).Info("Postponed idle Workspace suspension for runtime activity", "name", workspace.Name, "idleSuspendAt", deadline)

	return deadline.Sub(now), nil
}

// postponeForUnreadActivity restarts the idle clock when the supervisor does
// not answer the activity query. A supervisor too busy to answer is most
// likely busy with work, and the reports that work sends it may be timing out
// as well, so the activity it does return afterwards can be stale. Treating
// the unanswered query as activity means only a full idle timeout of answered
// queries without newer activity suspends the Workspace.
func (r *WorkspaceRetentionReconciler) postponeForUnreadActivity(
	ctx context.Context,
	scope *reconcilex.Scope[*workspacesv1alpha1.Workspace],
	now time.Time,
	cause error,
) (time.Duration, error) {
	workspace := scope.Object()
	deadline := now.Add(workspace.Spec.IdleTimeout.Duration)
	stamp := metav1.NewTime(now)

	workspace.Status.LastActivityTime = &stamp
	if workspace.Status.Lifecycle != nil {
		workspace.Status.Lifecycle.IdleSuspendAt = ceilSecond(&deadline)
	}

	err := scope.Checkpoint(ctx)
	if err != nil {
		return 0, errors.Join(fmt.Errorf("read runtime activity: %w", cause), fmt.Errorf("record unread runtime activity: %w", err))
	}

	logf.FromContext(ctx).Info("Postponed idle Workspace suspension: runtime activity could not be read", "name", workspace.Name, "idleSuspendAt", deadline, "error", cause.Error())

	return deadline.Sub(now), nil
}

// requestSuspension asks the runtime controller to stop compute and records
// why. Updating the version we read prevents a concurrent resume or policy
// edit from being overwritten.
func (r *WorkspaceRetentionReconciler) requestSuspension(ctx context.Context, workspace *workspacesv1alpha1.Workspace, reason string) error {
	if workspace.Annotations == nil {
		workspace.Annotations = make(map[string]string)
	}

	delete(workspace.Annotations, executorlease.IdleGenerationAnnotation)

	if reason == workspacesv1alpha1.WorkspaceAutomaticSuspendIdle {
		// The API increments generation for this spec transition. Commit wake
		// permission in the same CAS, so Actors cannot observe a half-written
		// automatic suspension and mistake it for an owner request.
		workspace.Annotations[executorlease.IdleGenerationAnnotation] = strconv.FormatInt(workspace.Generation+1, 10)
	}

	workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended

	err := r.Update(ctx, workspace)
	if err != nil {
		return fmt.Errorf("suspend Workspace: %w", err)
	}

	before := workspace.DeepCopy()

	if workspace.Status.Lifecycle == nil {
		workspace.Status.Lifecycle = &workspacesv1alpha1.WorkspaceLifecycleStatus{}
	}

	workspace.Status.Lifecycle.LastAutomaticSuspendReason = reason

	err = r.Status().Patch(ctx, workspace, client.MergeFrom(before))
	if err != nil {
		return fmt.Errorf("record automatic suspend reason: %w", err)
	}

	return nil
}

// stopExecutions asks every running execution of the Workspace to stop.
func (r *WorkspaceRetentionReconciler) stopExecutions(ctx context.Context, workspace *workspacesv1alpha1.Workspace) error {
	processes := new(workspacesv1alpha1.WorkspaceExecList)

	err := r.List(ctx, processes, client.InNamespace(workspace.Namespace), client.MatchingFields{executionTargetIndex: workspace.Name})
	if err != nil {
		return fmt.Errorf("list Workspace processes: %w", err)
	}

	for index := range processes.Items {
		process := &processes.Items[index]
		if process.Spec.TargetRef.Kind != workspacesv1alpha1.WorkspaceExecTargetWorkspace || process.Spec.TargetRef.Name != workspace.Name ||
			process.Status.Phase.Terminal() || process.Spec.DesiredState == workspacesv1alpha1.WorkspaceExecDesiredStateStopped {
			continue
		}

		before := process.DeepCopy()

		process.Spec.DesiredState = workspacesv1alpha1.WorkspaceExecDesiredStateStopped

		err := r.Patch(ctx, process, client.MergeFrom(before))
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("stop WorkspaceExec %s: %w", process.Name, err)
		}

		logf.FromContext(ctx).Info("Stopped WorkspaceExec at the Workspace maximum run duration", "name", process.Name, "workspace", workspace.Name)
	}

	return nil
}

// deleteExpired returns true once DELETE was accepted or the Workspace is gone.
func (r *WorkspaceRetentionReconciler) deleteExpired(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (bool, error) {
	gate := workspaceadmission.Gate{Client: r.Client, Reader: r.APIReader}

	err := gate.Close(ctx, workspace)
	if err != nil {
		return false, err
	}
	// Close before scanning: no execution can now cross controller admission.
	// A process may have appeared while recording activity. Refresh the list at
	// the deletion boundary and fail closed on errors or any nonterminal phase.
	active, _, _, stateErr := workspaceProcessState(ctx, r.APIReader, workspace)
	if stateErr != nil {
		return false, stateErr
	}

	if active {
		return false, nil
	}
	// Keep the closed gate's version: reopening or a concurrent spec edit
	// invalidates the closed snapshot, and admitted executions block the scan. UID also
	// prevents deleting a replacement object with the same name.
	err = r.Delete(ctx, workspace, client.Preconditions{UID: &workspace.UID, ResourceVersion: &workspace.ResourceVersion})
	if err != nil && !apierrors.IsNotFound(err) {
		return false, fmt.Errorf("delete expired Workspace: %w", err)
	}

	logf.FromContext(ctx).Info("Requested expired Workspace deletion", "name", workspace.Name)

	return true, nil
}
