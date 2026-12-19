package workspaces

import (
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1/executionretention"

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

	retention  historyRetention
	runnerOnce sync.Once
	runner     *reconcilex.Runner[*workspacesv1alpha1.WorkspaceEnvironment]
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
			reconcilex.WithReconciler(r.reconcileHistory),
		)
	})

	return r.runner
}

func (r *WorkspaceEnvironmentRetentionReconciler) reconcileHistory(ctx *reconcilex.Context[*workspacesv1alpha1.WorkspaceEnvironment]) error {
	target := ctx.Object()

	podName := target.Status.EditorPodName
	if r.History == nil || podName == "" || !target.DeletionTimestamp.IsZero() {
		return nil
	}

	uid, runtimeTarget, err := historyTarget(ctx, ctx.Kube().LiveReader(), client.ObjectKey{Namespace: target.Namespace, Name: podName})
	if err != nil {
		logf.FromContext(ctx).Error(err, "Could not resolve runtime Pod for history retention", "pod", podName)
		return nil
	}
	if uid == "" {
		return nil
	}

	now := ctx.Now()
	after := r.retention.next(uid, now)
	if after == 0 {
		// History is diagnostic. Retry failures on the next interval.
		err := r.History.PruneHistory(ctx, runtimeTarget, executionretention.Policy(target.Spec.ExecutionRetention))
		if err != nil {
			logf.FromContext(ctx).Error(err, "Could not prune process history", "pod", podName)
		}

		r.retention.record(uid, now)

		after = historyPruneInterval
	}

	return reconcilex.RequeueAfter(after)
}
