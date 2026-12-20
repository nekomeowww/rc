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

// Package exec reconciles WorkspaceExec resources against Workspace and
// WorkspaceEnvironment runtime Pods.
package exec

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	workspaceadmission "github.com/nekomeowww/rc/internal/workspaceadmission"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	// Finalizer protects a WorkspaceExec until its runtime process stops and
	// its target's idle clock is preserved.
	Finalizer = "workspaces.rc.ayaka.io/workspace-exec"

	// ReasonTargetNotReady reports a target whose runtime Pod is not ready.
	ReasonTargetNotReady = workspaceobj.ReasonTargetNotReady

	// workspaceExecWorkers bounds concurrent reconciles. Each running execution
	// is inspected through a Pod exec every workspaceobj.DefaultDependencyRequeue, so one worker
	// serialized every start behind every inspection. A key still runs on one
	// worker at a time, and admission uses compare-and-swap on the Workspace.
	workspaceExecWorkers = 8

	resultWindow = 10 * time.Minute

	reasonTargetNotFound   = "TargetNotFound"
	reasonInvalidTarget    = "InvalidTarget"
	reasonRuntimeReplaced  = "RuntimeReplaced"
	messageRuntimeReplaced = "The original runtime Pod no longer exists"
	defaultCredentialName  = "default"
)

// WorkspaceExecReconciler reconciles an at-most-once command with rc-kube.
type WorkspaceExecReconciler struct {
	client.Client

	// APIReader is required. It bypasses the informer cache; SetupWithManager
	// sets it from the manager.
	APIReader client.Reader
	Scheme    *runtime.Scheme
	Runtime   processruntime.Runtime
	// Config is required and supplies hot-reloaded cluster-level defaults.
	Config *managerconfig.Store
	// Clock supplies the current time for result-window expiry; defaults to clock.RealClock{}.
	Clock clock.PassiveClock

	runnerOnce sync.Once
	runner     *reconcilex.Runner[*workspacesv1alpha1.WorkspaceExec]
}

// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaceexecs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaceexecs/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaceexecs/finalizers,verbs=update
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces;workspaceenvironments,verbs=get;list;watch
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces/status;workspaceenvironments/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=configs.rc.ayaka.io,resources=agentcredentials;credentials,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=pods;configmaps,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch;delete
// +kubebuilder:rbac:groups="",resources=pods/exec,verbs=create

// Reconcile drives one WorkspaceExec toward its desired state.
func (r *WorkspaceExecReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return r.ensureRunner().Reconcile(ctx, req)
}

// SetupWithManager sets up the controller with the Manager.
func (r *WorkspaceExecReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}

	if r.Config.Current() == nil {
		return errors.New("manager config store must be configured")
	}

	err := mgr.GetFieldIndexer().IndexField(context.Background(), &workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames)
	if err == nil {
		err = mgr.GetFieldIndexer().IndexField(context.Background(), &workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.PodIndex, workspaceexecs.ExtractPodNames)
	}

	if err != nil {
		return fmt.Errorf("index field: %w", err)
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacesv1alpha1.WorkspaceExec{}).
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(r.executionsForRuntimePod)).
		Watches(&workspacesv1alpha1.WorkspaceEnvironment{}, handler.EnqueueRequestsFromMapFunc(r.executionsForEnvironment)).
		WithOptions(controller.Options{MaxConcurrentReconciles: workspaceExecWorkers}).
		Named("workspaces-workspaceexec").
		Complete(r)
}

func (r *WorkspaceExecReconciler) kube() *reconcilex.Kube {
	return reconcilex.NewKube(r.Client, reconcilex.WithLiveReader(r.APIReader), reconcilex.WithScheme(r.Scheme))
}

func (r *WorkspaceExecReconciler) ensureRunner() *reconcilex.Runner[*workspacesv1alpha1.WorkspaceExec] {
	r.runnerOnce.Do(func() {
		r.runner = reconcilex.NewRunner(
			"workspaces-workspaceexec",
			r.kube(),
			newWorkspaceExec,
			reconcilex.WithFinalizer(Finalizer, r.finalize),
			reconcilex.WithRunnerOptimisticLock[*workspacesv1alpha1.WorkspaceExec](),
			reconcilex.WithClock[*workspacesv1alpha1.WorkspaceExec](reconcilex.NewDynamicClock(func() clock.PassiveClock { return r.Clock })),
			reconcilex.WithOnConditionError(func(scope *reconcilex.Scope[*workspacesv1alpha1.WorkspaceExec], condErr *reconcilex.ConditionError) {
				workspaceobj.SetProcessCondition(scope.Object(), workspacesv1alpha1.WorkspaceExecPhasePending, metav1.ConditionFalse, condErr.Reason, condErr.Message)
			}),
			reconcilex.WithReconciler(r.reconcileExecution),
		)
	})

	return r.runner
}

func (r *WorkspaceExecReconciler) reconcileExecution(ctx *reconcilex.Context[*workspacesv1alpha1.WorkspaceExec]) error {
	process := ctx.Object()
	if process.Status.Phase.Terminal() {
		return r.reconcileTerminal(ctx)
	}

	// A claimed execution belongs to one runtime incarnation even when its
	// phase fell back to Pending. Resolve loss before target readiness or RPCs.
	// The Pod read here also serves the Stop and Inspect paths below.
	var runtimePod *corev1.Pod

	if process.Status.RuntimePodUID != "" {
		var err error

		runtimePod, err = findOriginalRuntimePod(ctx, process)

		handled, checkErr := handleRuntimeLost(process, err)
		if handled || checkErr != nil {
			return checkErr
		}
	}

	if r.Runtime == nil {
		return errors.New("WorkspaceExec runtime client is not configured")
	}

	switch {
	case lo.CoalesceOrEmpty(process.Spec.DesiredState, workspacesv1alpha1.WorkspaceExecDesiredStateRunning) == workspacesv1alpha1.WorkspaceExecDesiredStateStopped:
		return r.reconcileStop(ctx, runtimePod)
	case process.Status.Phase == workspacesv1alpha1.WorkspaceExecPhaseRunning:
		return r.reconcileRunning(ctx, runtimePod)
	default:
		return r.startProcess(ctx)
	}
}

func (r *WorkspaceExecReconciler) reconcileTerminal(ctx *reconcilex.Context[*workspacesv1alpha1.WorkspaceExec]) error {
	process := ctx.Object()

	err := deleteEnvSecret(ctx, process)
	if err != nil {
		return err
	}

	if process.Status.CompletedAt == nil {
		now := metav1.NewTime(ctx.Now())
		process.Status.CompletedAt = &now
	}

	err = reconcilex.AwaitUntil(process.Status.CompletedAt.Add(resultWindow), ctx.Now())
	if err != nil {
		return err
	}

	_, err = ctx.DeleteOne(process, client.Preconditions{UID: &process.UID})
	if err != nil {
		return fmt.Errorf("delete expired WorkspaceExec: %w", err)
	}

	logf.FromContext(ctx).Info("Deleted finished WorkspaceExec", "name", process.Name)

	return nil
}

func (r *WorkspaceExecReconciler) reconcileStop(ctx *reconcilex.Context[*workspacesv1alpha1.WorkspaceExec], runtimePod *corev1.Pod) error {
	process := ctx.Object()
	if process.Status.RuntimePodUID == "" && (process.Status.Phase == "" || process.Status.Phase == workspacesv1alpha1.WorkspaceExecPhasePending) {
		workspaceobj.SetTerminalProcessStatus(process, workspacesv1alpha1.WorkspaceExecPhaseStopped, nil, "StoppedBeforeStart", "Process was stopped before it started", 0)
		return nil
	}

	return r.syncOriginalRuntime(ctx, runtimePod, "stop", r.Runtime.Stop)
}

func (r *WorkspaceExecReconciler) reconcileRunning(ctx *reconcilex.Context[*workspacesv1alpha1.WorkspaceExec], runtimePod *corev1.Pod) error {
	err := deleteEnvSecret(ctx, ctx.Object())
	if err != nil {
		return err
	}

	err = r.syncOriginalRuntime(ctx, runtimePod, "inspect", r.Runtime.Inspect)
	if err != nil {
		return err
	}

	return reconcilex.RequeueAfter(workspaceobj.DefaultDependencyRequeue)
}

func (r *WorkspaceExecReconciler) syncOriginalRuntime(ctx *reconcilex.Context[*workspacesv1alpha1.WorkspaceExec], runtimePod *corev1.Pod, verb string, call func(context.Context, processruntime.Target, string) (processruntime.State, error)) error {
	process := ctx.Object()

	target, err := buildRuntimeTarget(process, runtimePod)

	handled, checkErr := handleRuntimeLost(process, err)
	if handled || checkErr != nil {
		return checkErr
	}

	state, err := call(ctx, target.Runtime, process.Name)
	if errors.Is(err, processruntime.ErrNotFound) {
		workspaceobj.SetTerminalProcessStatus(process, workspacesv1alpha1.WorkspaceExecPhaseLost, nil, "ProcessMissing", "rc-kube no longer owns the original process", 0)
		return nil
	}

	if err != nil {
		return fmt.Errorf("%s process through rc-kube: %w", verb, err)
	}

	return syncRuntimeState(ctx, ctx.Scope, target, state)
}

// startProcess resolves the target, claims the runtime identity, crosses the
// durable Workspace admission fence, re-verifies the live runtime Pod, and
// starts the process through rc-kube.
func (r *WorkspaceExecReconciler) startProcess(ctx *reconcilex.Context[*workspacesv1alpha1.WorkspaceExec]) error {
	process := ctx.Object()

	target, err := ResolveTarget(ctx, process)
	if err != nil {
		return err
	}

	if process.Status.RuntimePodUID != "" && process.Status.RuntimePodUID != target.PodUID {
		workspaceobj.SetTerminalProcessStatus(process, workspacesv1alpha1.WorkspaceExecPhaseLost, nil, reasonRuntimeReplaced, messageRuntimeReplaced, 0)
		return nil
	}

	if process.Status.Phase.Terminal() {
		return errors.New("WorkspaceExec runtime claim changed before start")
	}

	workspaceobj.ClaimProcessRuntime(process, target)

	err = ctx.Checkpoint()
	if err != nil {
		return fmt.Errorf("persist WorkspaceExec runtime claim: %w", err)
	}

	request, err := BuildStartRequest(ctx, process, target)
	if err != nil {
		return err
	}

	// Status writes are not synchronously reflected in the informer cache.
	err = ctx.RefreshLive(ctx, newWorkspaceExec)
	if err != nil {
		return client.IgnoreNotFound(err)
	}

	current := ctx.Object()
	if !current.DeletionTimestamp.IsZero() || current.Status.Phase.Terminal() {
		return reconcilex.NextLoop()
	}

	if target.Workspace != nil {
		admitted, admitErr := r.admitWorkspaceExecution(ctx, target.Workspace, current)
		if admitErr != nil {
			return admitErr
		}

		if !admitted {
			return nil
		}

		current = ctx.Object()
	}

	_, err = findOriginalRuntimePod(ctx, current)

	handled, checkErr := handleRuntimeLost(current, err)
	if handled || checkErr != nil {
		return checkErr
	}

	state, err := r.Runtime.Start(ctx, target.Runtime, request)
	if errors.Is(err, processruntime.ErrNotFound) {
		workspaceobj.SetTerminalProcessStatus(current, workspacesv1alpha1.WorkspaceExecPhaseLost, nil, "ProcessOwnershipLost", "rc-kube retained the process identity but no longer owns the original process", 0)
		return nil
	}

	if err != nil {
		return fmt.Errorf("start process through rc-kube: %w", err)
	}

	logf.FromContext(ctx).Info("Started process", "name", current.Name, "runtimePod", target.Runtime.Pod)

	err = syncRuntimeState(ctx, ctx.Scope, target, state)
	if err != nil {
		return err
	}

	err = ctx.Checkpoint()
	if err != nil {
		return err
	}

	err = deleteEnvSecret(ctx, ctx.Object())
	if err != nil {
		return err
	}

	return reconcilex.RequeueAfter(workspaceobj.DefaultDependencyRequeue)
}

func (r *WorkspaceExecReconciler) admitWorkspaceExecution(ctx *reconcilex.Context[*workspacesv1alpha1.WorkspaceExec], workspace *workspacesv1alpha1.Workspace, current *workspacesv1alpha1.WorkspaceExec) (bool, error) {
	gate := workspaceadmission.Gate{Client: r.Client, Reader: ctx.Kube().LiveReader()}

	err := gate.Admit(ctx, workspace, current)
	if err != nil {
		if errors.Is(err, workspaceadmission.ErrClosed) || errors.Is(err, workspaceadmission.ErrOwnerChanged) || apierrors.IsNotFound(err) {
			workspaceobj.SetTerminalProcessStatus(current, workspacesv1alpha1.WorkspaceExecPhaseFailed, nil, "WorkspaceAdmissionRejected", err.Error(), 0)
			return false, nil
		}

		return false, err
	}

	// Ownership is a cleanup edge, not permission to start. Direct API clients
	// receive the same controller-owned lifetime only after admission succeeds.
	if !metav1.IsControlledBy(current, workspace) {
		err = controllerutil.SetControllerReference(workspace, current, r.Scheme)
		if err != nil {
			return false, fmt.Errorf("set controller reference: %w", err)
		}

		err = ctx.Checkpoint()
		if err != nil {
			return false, fmt.Errorf("update: %w", err)
		}
	}

	return true, nil
}

func (r *WorkspaceExecReconciler) finalize(ctx context.Context, scope *reconcilex.Scope[*workspacesv1alpha1.WorkspaceExec]) error {
	session := reconcilex.NewSession(ctx, scope.Kube())
	process := scope.Object()

	owner, err := workspaceexecs.ReadTarget(session, process)
	if err != nil {
		return err
	}

	if owner != nil && owner.GetDeletionTimestamp().IsZero() && !process.Status.Phase.Terminal() &&
		process.Status.RuntimePodName != "" && process.Status.RuntimePodUID != "" {
		err = r.stopDeletingProcess(session, process)
		if err != nil {
			return err
		}
	}

	return syncTargetIdleClock(session, owner, process.Status.CompletedAt)
}

func (r *WorkspaceExecReconciler) stopDeletingProcess(session reconcilex.Session, process *workspacesv1alpha1.WorkspaceExec) error {
	if r.Runtime == nil {
		return errors.New("WorkspaceExec runtime client is not configured")
	}

	markFinished := func(phase workspacesv1alpha1.WorkspaceExecPhase, exitCode *int32) error {
		now := metav1.Now()
		process.Status.Phase = phase
		process.Status.ExitCode = exitCode
		process.Status.CompletedAt = &now

		return nil
	}

	var target *Target

	pod, err := findOriginalRuntimePod(session, process)
	if err == nil {
		target, err = buildRuntimeTarget(process, pod)
	}

	_, isLost := errors.AsType[*runtimeLostError](err)
	if isLost {
		return markFinished(workspacesv1alpha1.WorkspaceExecPhaseLost, nil)
	}

	if err != nil {
		return err
	}

	state, err := r.Runtime.Stop(session, target.Runtime, process.Name)
	if errors.Is(err, processruntime.ErrNotFound) {
		return markFinished(workspacesv1alpha1.WorkspaceExecPhaseLost, nil)
	}

	if err != nil {
		return fmt.Errorf("stop deleting process through rc-kube: %w", err)
	}

	phase := workspaceobj.RuntimePhase(state.Phase, state.ExitCode)
	if !phase.Terminal() {
		return reconcilex.RequeueAfter(workspaceobj.DefaultDependencyRequeue)
	}

	return markFinished(phase, state.ExitCode)
}

func (r *WorkspaceExecReconciler) executionsForRuntimePod(ctx context.Context, object client.Object) []reconcile.Request {
	labels := object.GetLabels()
	if labels[workspacesv1alpha1.WorkspaceManagedByLabel] == "" && labels[workspacesv1alpha1.EnvironmentLabel] == "" {
		return nil
	}

	return r.enqueueIndexedExecs(ctx, object.GetNamespace(), workspaceexecs.PodIndex, object.GetName(), func(process workspacesv1alpha1.WorkspaceExec) bool {
		return !process.Status.Phase.Terminal() && process.Status.RuntimePodName == object.GetName()
	})
}

func (r *WorkspaceExecReconciler) executionsForEnvironment(ctx context.Context, object client.Object) []reconcile.Request {
	environment, ok := object.(*workspacesv1alpha1.WorkspaceEnvironment)
	if !ok || environment.Status.EditorPodName == "" || !conditions.ReadyAtGeneration(
		environment.Status.Conditions,
		workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady,
		environment.Generation,
		environment.Status.ObservedGeneration,
	) {
		return nil
	}

	return r.enqueueIndexedExecs(ctx, environment.Namespace, workspaceexecs.TargetIndex, environment.Name, func(process workspacesv1alpha1.WorkspaceExec) bool {
		return process.Spec.TargetRef.Kind == workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment &&
			process.Spec.TargetRef.Name == environment.Name &&
			!process.Status.Phase.Terminal() &&
			process.Status.RuntimePodUID == ""
	})
}

func (r *WorkspaceExecReconciler) enqueueIndexedExecs(ctx context.Context, namespace, index, value string, keep func(workspacesv1alpha1.WorkspaceExec) bool) []reconcile.Request {
	processes := new(workspacesv1alpha1.WorkspaceExecList)

	err := r.List(ctx, processes, client.InNamespace(namespace), client.MatchingFields{index: value})
	if err != nil {
		logf.FromContext(ctx).Error(err, "Could not list WorkspaceExecs", "index", index, "value", value)
		return nil
	}

	return lo.FilterMap(processes.Items, func(process workspacesv1alpha1.WorkspaceExec, _ int) (reconcile.Request, bool) {
		if !keep(process) {
			return reconcile.Request{}, false
		}

		return reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&process)}, true
	})
}

// syncTargetIdleClock monotonically advances target's LastExecutionCompletedAt
// so removing expired WorkspaceExec history does not reset target idleness.
func syncTargetIdleClock(session reconcilex.Session, target client.Object, completedAt *metav1.Time) error {
	if completedAt == nil || target == nil || !target.GetDeletionTimestamp().IsZero() {
		return nil
	}

	var last **metav1.Time

	switch typed := target.(type) {
	case *workspacesv1alpha1.Workspace:
		last = &typed.Status.LastExecutionCompletedAt
	case *workspacesv1alpha1.WorkspaceEnvironment:
		last = &typed.Status.LastExecutionCompletedAt
	default:
		return nil
	}

	if *last != nil && !completedAt.After((*last).Time) {
		return nil
	}

	*last = completedAt.DeepCopy()

	err := session.Kube().Client().Status().Update(session, target)
	if err != nil {
		return fmt.Errorf("update target idle clock: %w", err)
	}

	return nil
}

// syncRuntimeState refreshes the live WorkspaceExec from the API server and
// applies state without reopening a terminal execution.
func syncRuntimeState(ctx context.Context, scope *reconcilex.Scope[*workspacesv1alpha1.WorkspaceExec], target *Target, state processruntime.State) error {
	err := scope.RefreshLive(ctx, newWorkspaceExec)
	if err != nil {
		return fmt.Errorf("re-fetch WorkspaceExec before status update: %w", err)
	}

	workspaceobj.ApplyRuntimeState(scope.Object(), target, state)

	return nil
}

func handleRuntimeLost(process *workspacesv1alpha1.WorkspaceExec, err error) (bool, error) {
	if err == nil {
		return false, nil
	}

	lostErr, isLost := errors.AsType[*runtimeLostError](err)
	if isLost {
		workspaceobj.SetTerminalProcessStatus(process, workspacesv1alpha1.WorkspaceExecPhaseLost, nil, lostErr.reason, lostErr.message, 0)
		return true, nil
	}

	return false, err
}

func newWorkspaceExec() *workspacesv1alpha1.WorkspaceExec {
	return new(workspacesv1alpha1.WorkspaceExec)
}
