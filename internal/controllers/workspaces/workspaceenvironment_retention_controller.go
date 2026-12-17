package workspaces

import (
	"context"
	"sync"

	corev1 "k8s.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// WorkspaceEnvironmentRetentionReconciler is the Environment entry point to
// the shared service; its queue contains ordinary Environment names.
type WorkspaceEnvironmentRetentionReconciler struct {
	client.Client

	// APIReader is required. It bypasses the informer cache; SetupWithManager
	// sets it from the manager.
	APIReader client.Reader
	// History prunes the editor supervisor's finished process records.
	History HistoryPruner

	retention     *historyRetention
	retentionOnce sync.Once
	runnerOnce    sync.Once
	runner        *reconcilex.Runner[*workspacesv1alpha1.WorkspaceEnvironment]
}

// Reconcile applies history retention on the editor's running supervisor.
func (r *WorkspaceEnvironmentRetentionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return r.getRunner().Reconcile(ctx, req)
}

// SetupWithManager registers kind-filtered execution events and owned workers.
func (r *WorkspaceEnvironmentRetentionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacesv1alpha1.WorkspaceEnvironment{}).
		Watches(&workspacesv1alpha1.WorkspaceExec{}, handler.EnqueueRequestsFromMapFunc(retentionTargetForProcess(workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment))).
		Owns(&corev1.Pod{}).
		Named("workspaces-environment-retention").
		Complete(r)
}

func (r *WorkspaceEnvironmentRetentionReconciler) getRunner() *reconcilex.Runner[*workspacesv1alpha1.WorkspaceEnvironment] {
	r.runnerOnce.Do(func() {
		kube := reconcilex.NewKube(
			r.Client,
			reconcilex.WithLiveReader(r.APIReader),
		)

		r.runner = reconcilex.NewRunner(
			"workspaces-environment-retention",
			kube,
			func() *workspacesv1alpha1.WorkspaceEnvironment {
				return new(workspacesv1alpha1.WorkspaceEnvironment)
			},
			reconcilex.WithSteps(
				reconcilex.StepFunc("history-retention", r.reconcileHistory),
			),
		)
	})

	return r.runner
}

func (r *WorkspaceEnvironmentRetentionReconciler) reconcileHistory(
	ctx context.Context,
	scope *reconcilex.Scope[*workspacesv1alpha1.WorkspaceEnvironment],
) error {
	target := scope.Object()

	r.retentionOnce.Do(func() {
		r.retention = newHistoryRetention(scope.Kube().LiveReader(), r.History, nil)
	})

	scope.RequeueAfter(r.retention.reconcile(ctx, target, target.Status.EditorPodName, target.Spec.ExecutionRetention))

	return nil
}
