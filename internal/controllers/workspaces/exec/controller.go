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

// Package execctrl reconciles WorkspaceExec resources against Workspace and
// WorkspaceEnvironment runtime Pods.
package execctrl

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	// Finalizer protects a WorkspaceExec until its runtime process stops and
	// its target's idle clock is preserved.
	Finalizer = "workspaces.rc.ayaka.io/workspace-exec"

	// ConditionTargetReady reports whether the runtime Pod that runs, or will
	// run, the command is ready. It does not count toward Ready.
	ConditionTargetReady = "TargetReady"
	// ConditionProcessRunning reports whether rc-kube runs the command. Ready
	// copies it.
	ConditionProcessRunning = "ProcessRunning"

	// ReasonTargetNotReady reports a target whose runtime Pod is not ready.
	ReasonTargetNotReady = workspaceobj.ReasonTargetNotReady

	// workspaceExecWorkers bounds concurrent reconciles. Each running execution
	// is inspected through a Pod exec every processInspectInterval, so one
	// worker serialized every start behind every inspection. A key still runs
	// on one worker at a time, and admission uses compare-and-swap on the
	// Workspace.
	workspaceExecWorkers = 8

	// NOTICE: rc-kube reports process state only through an RPC into the
	// runtime Pod; nothing in the Kubernetes API changes when a process
	// exits. Running executions are inspected on this interval. The value
	// keeps the inspection rate of the controller before the reconcile
	// redesign.
	processInspectInterval = 2 * time.Second

	// resultWindow is how long a finished WorkspaceExec stays readable before
	// the controller deletes it.
	resultWindow = 10 * time.Minute

	reasonTargetNotFound      = "TargetNotFound"
	reasonInvalidTarget       = "InvalidTarget"
	reasonTargetReady         = "TargetReady"
	reasonRuntimeReplaced     = "RuntimeReplaced"
	reasonRuntimeTerminated   = "RuntimeTerminated"
	reasonPending             = "Pending"
	reasonProcessRunning      = "ProcessRunning"
	reasonInvalidStartRequest = "InvalidStartRequest"
	reasonStartFailed         = "StartFailed"
	messageRuntimeReplaced    = "The original runtime Pod no longer exists"
	defaultCredentialName     = "default"
)

// execConditions is the WorkspaceExec condition vocabulary. Ready copies
// ProcessRunning, which mirrors TargetReady while the command waits to start.
var execConditions = &reconcilex.ConditionSet{
	Ready:       workspacesv1alpha1.WorkspaceExecConditionReady,
	ReadyReason: reasonProcessRunning,
	Types: []*reconcilex.ConditionType{
		{
			Name: ConditionTargetReady,
		},
		{
			Name:              ConditionProcessRunning,
			CountsTowardReady: true,
		},
	},
}

// Runtime controls processes at the Pod exec system boundary.
type Runtime interface {
	Start(ctx context.Context, target processwire.Target, request processwire.StartRequest) (processwire.State, error)
	Inspect(ctx context.Context, target processwire.Target, id string) (processwire.State, error)
	Stop(ctx context.Context, target processwire.Target, id string) (processwire.State, error)
}

// WorkspaceExecReconciler reconciles an at-most-once command with rc-kube.
//
// Build it as a struct literal. The phase-table Reconciler is built once per
// value, on SetupWithManager or on the first Reconcile.
type WorkspaceExecReconciler struct {
	client.Client

	// APIReader bypasses the informer cache; SetupWithManager sets it from
	// the manager. It defaults to Client.
	APIReader client.Reader
	// Scheme defaults to the scheme of Client.
	Scheme  *runtime.Scheme
	Runtime Runtime
	// Config supplies hot-reloaded cluster-level defaults. SetupWithManager
	// requires it.
	Config *managerconfig.Store
	// Clock supplies the pass time; defaults to clock.RealClock{}.
	Clock clock.PassiveClock

	buildOnce  sync.Once
	reconciler *reconcilex.Reconciler[*workspacesv1alpha1.WorkspaceExec]
	buildErr   error
	// hooks adds the reconcilex hooks the manager carries. SetupWithManager
	// sets it before the first build.
	hooks reconcilex.Option
}

// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaceexecs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaceexecs/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaceexecs/finalizers,verbs=update
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces;workspaceenvironments,verbs=get;list;watch
// +kubebuilder:rbac:groups=configs.rc.ayaka.io,resources=agentcredentials;credentials,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=pods;configmaps,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch;delete
// +kubebuilder:rbac:groups="",resources=pods/exec,verbs=create

// Reconcile drives one WorkspaceExec toward its desired state.
func (r *WorkspaceExecReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	rec, err := r.build()
	if err != nil {
		return ctrl.Result{}, err
	}

	return rec.Reconcile(ctx, req)
}

// SetupWithManager sets up the controller with the Manager.
func (r *WorkspaceExecReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.hooks = reconcilex.WithManagerHooks(mgr)

	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}

	if r.Scheme == nil {
		r.Scheme = mgr.GetScheme()
	}

	if r.Config.Current() == nil {
		return errors.New("manager config store must be configured")
	}

	_, err := r.build()
	if err != nil {
		return err
	}

	err = mgr.GetFieldIndexer().IndexField(context.Background(), &workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames)
	if err == nil {
		err = mgr.GetFieldIndexer().IndexField(context.Background(), &workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.PodIndex, workspaceexecs.ExtractPodNames)
	}

	if err != nil {
		return fmt.Errorf("index field: %w", err)
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacesv1alpha1.WorkspaceExec{}).
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(r.executionsForRuntimePod)).
		Watches(&workspacesv1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(r.executionsForWorkspace)).
		Watches(&workspacesv1alpha1.WorkspaceEnvironment{}, handler.EnqueueRequestsFromMapFunc(r.executionsForEnvironment)).
		WithOptions(controller.Options{MaxConcurrentReconciles: workspaceExecWorkers}).
		Named("workspaces-workspaceexec").
		Complete(r)
}

// build checks the phase table and builds the Reconciler once, so its
// expectations and stale-read guard live as long as r.
func (r *WorkspaceExecReconciler) build() (*reconcilex.Reconciler[*workspacesv1alpha1.WorkspaceExec], error) {
	r.buildOnce.Do(func() {
		kube := reconcilex.NewKube(r.Client, reconcilex.WithLiveReader(r.APIReader), reconcilex.WithScheme(r.Scheme))
		ctl, err := r.controller()
		if err != nil {
			r.buildErr = err
			return
		}

		r.reconciler, r.buildErr = reconcilex.New("workspaces-workspaceexec", kube, ctl, reconcilex.WithClock(reconcilex.NewDynamicClock(func() clock.PassiveClock { return reconcilex.ClockOrReal(r.Clock) })), r.hooks)
	})

	return r.reconciler, r.buildErr
}

// controller builds the WorkspaceExec phase table.
func (r *WorkspaceExecReconciler) controller() (*reconcilex.Controller[*workspacesv1alpha1.WorkspaceExec, *execPass], error) {
	processRunning, err := NewProcessRunningPhase()(NewProcessRunningPhaseParams{Runtime: r.Runtime})
	if err != nil {
		return nil, err
	}

	return reconcilex.NewController[*workspacesv1alpha1.WorkspaceExec, *execPass](
		execConditions,
		func(e *workspacesv1alpha1.WorkspaceExec) *[]metav1.Condition { return &e.Status.Conditions },
		r.newPass,
		[]*reconcilex.Phase[*execPass]{
			// target_readiness.go: the target before the claim, the claimed Pod
			// after it. Owns no status field.
			{
				Owns:    ConditionTargetReady,
				Handler: reconcilex.ObserveFunc[*execPass](observeTargetReady),
			},
			// process_lifecycle.go: starts, follows, stops, or loses the
			// command. It has no Needs on purpose: it follows a started
			// command while the target reports not ready, and it checks
			// TargetReady itself before a start (process_start.go). Owns phase,
			// runtimePodName, runtimePodUID, transcriptPath, startedAt,
			// completedAt, exitCode, terminationReason, attachedClients.
			{
				Owns: ConditionProcessRunning,
				// target, lost, and targetMoved from TargetReady, which
				// needs nothing, so it always observes first. A nil target
				// means the target is not ready and holds the start.
				After:   []string{ConditionTargetReady},
				Handler: processRunning,
			},
			// process_env_secret.go: deletes the caller's environment Secret once
			// a persisted phase shows rc-kube owns the process.
			{
				Name:    "ReleaseEnvSecret",
				Handler: reconcilex.ActFunc[*execPass](releaseEnvSecret),
			},
			// result_window.go: deletes a finished WorkspaceExec after the
			// result window.
			{
				Name:    "ExpireResult",
				Handler: reconcilex.ActFunc[*execPass](expireResult),
			},
		},
		reconcilex.WithFinalizer(Finalizer, r.finalize),
		reconcilex.WithObservedGeneration(func(e *workspacesv1alpha1.WorkspaceExec) *int64 { return &e.Status.ObservedGeneration }),
	), nil
}
