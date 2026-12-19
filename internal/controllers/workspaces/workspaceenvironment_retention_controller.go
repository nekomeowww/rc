package workspaces

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1/executionretention"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// WorkspaceEnvironmentRetentionReconciler collects unpinned revisions and
// prunes process history on the editor supervisor.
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

// Reconcile collects obsolete revisions even when the editor is offline.
func (r *WorkspaceEnvironmentRetentionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return r.getRunner().Reconcile(ctx, req)
}

// SetupWithManager watches revision pins, editor executions and owned objects.
func (r *WorkspaceEnvironmentRetentionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}

	err := mgr.GetFieldIndexer().IndexField(context.Background(), &workspacesv1alpha1.Workspace{}, environmentReferenceIndex, environmentReferenceNames)
	if err != nil {
		return fmt.Errorf("index field: %w", err)
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacesv1alpha1.WorkspaceEnvironment{}).
		Watches(&workspacesv1alpha1.WorkspaceExec{}, handler.EnqueueRequestsFromMapFunc(retentionTargetForProcess(workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment))).
		// A Workspace that releases a pinned revision lets it be collected.
		Watches(&workspacesv1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(environmentsForWorkspace)).
		Owns(&corev1.PersistentVolumeClaim{}).
		Owns(&corev1.ConfigMap{}).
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
			reconcilex.WithLiveFetch[*workspacesv1alpha1.WorkspaceEnvironment](),
			reconcilex.WithRunnerOptimisticLock[*workspacesv1alpha1.WorkspaceEnvironment](),
			reconcilex.WithReconciler(r.reconcile),
		)
	})

	return r.runner
}

func (r *WorkspaceEnvironmentRetentionReconciler) reconcile(ctx *reconcilex.Context[*workspacesv1alpha1.WorkspaceEnvironment]) error {
	environment := ctx.Object()
	if !environment.DeletionTimestamp.IsZero() {
		return nil
	}

	// Keep the supervisor schedule independent of PVC finalizers. The
	// earliest of the history interval and a cleanup retry wins.
	podName := environment.Status.EditorPodName
	if r.History != nil && podName != "" {
		uid, runtimeTarget, err := historyTarget(ctx, ctx.Kube().LiveReader(), client.ObjectKey{Namespace: environment.Namespace, Name: podName})
		switch {
		case err != nil:
			logf.FromContext(ctx).Error(err, "Could not resolve runtime Pod for history retention", "pod", podName)
		case uid != "":
			now := ctx.Now()
			after := r.retention.next(uid, now)
			if after == 0 {
				// History is diagnostic. Retry failures on the next interval.
				err := r.History.PruneHistory(ctx, runtimeTarget, executionretention.Policy(environment.Spec.ExecutionRetention))
				if err != nil {
					logf.FromContext(ctx).Error(err, "Could not prune process history", "pod", podName)
				}

				r.retention.record(uid, now)

				after = historyPruneInterval
			}

			ctx.RequeueAfter(after)
		}
	}

	// Only a live Workspace list can confirm that no consumer pins a
	// candidate. Keep records until all their owned content is cleaned up.
	revisions := slices.SortedFunc(slices.Values(environment.Status.Revisions), func(left, right workspacesv1alpha1.EnvironmentRevision) int {
		return cmp.Compare(right.Revision, left.Revision)
	})
	// The blank revision holds nothing a later revision lacks, so it is
	// collected as soon as it is not current, unless a Workspace pins it.
	candidates := lo.Filter(revisions, func(entry workspacesv1alpha1.EnvironmentRevision, index int) bool {
		return (index >= environmentRevisionsKept || workspaceobj.IsBlankEnvironmentRevision(entry)) && entry.Revision != environment.Status.CurrentRevision
	})
	if len(candidates) == 0 {
		return nil
	}

	workspaces := new(workspacesv1alpha1.WorkspaceList)

	err := ctx.Kube().LiveReader().List(ctx, workspaces, client.InNamespace(environment.Namespace))
	if err != nil {
		return fmt.Errorf("list Workspaces of WorkspaceEnvironment: %w", err)
	}

	pinned := make(map[int64]bool)

	for _, workspace := range workspaces.Items {
		for _, pin := range workspace.Status.Environments {
			if pin.Name == environment.Name {
				pinned[pin.Revision] = true
			}
		}
	}

	collected := lo.Filter(candidates, func(entry workspacesv1alpha1.EnvironmentRevision, _ int) bool { return !pinned[entry.Revision] })

	if len(collected) == 0 {
		return nil
	}

	kept := lo.Reject(revisions, func(entry workspacesv1alpha1.EnvironmentRevision, _ int) bool {
		return lo.ContainsBy(collected, func(collected workspacesv1alpha1.EnvironmentRevision) bool {
			return collected.Revision == entry.Revision
		})
	})
	keptClaims := lo.Map(kept, func(entry workspacesv1alpha1.EnvironmentRevision, _ int) string { return entry.VolumeClaimName })
	keptClaims = append(keptClaims, environment.Status.CurrentVolumeClaimName, environment.Status.DraftVolumeClaimName)

	for _, entry := range collected {
		var objects []client.Object
		if entry.EnvSpecRef != nil {
			objects = append(objects, &corev1.ConfigMap{Name: entry.EnvSpecRef.Name, Namespace: environment.Namespace})
		}
		if entry.VolumeClaimName != "" && !lo.Contains(keptClaims, entry.VolumeClaimName) {
			objects = append(objects, &corev1.PersistentVolumeClaim{Name: entry.VolumeClaimName, Namespace: environment.Namespace})
		}

		for _, obj := range objects {
			key := client.ObjectKeyFromObject(obj)
			err := ctx.Kube().LiveReader().Get(ctx, key, obj)
			if errors.IsNotFound(err) {
				continue
			}
			if err != nil {
				return fmt.Errorf("get revision %d %T: %w", entry.Revision, obj, err)
			}
			if !metav1.IsControlledBy(obj, environment) {
				continue
			}
			if obj.GetDeletionTimestamp().IsZero() {
				uid := obj.GetUID()
				err = r.Delete(ctx, obj, client.Preconditions{UID: &uid})
				if client.IgnoreNotFound(err) != nil {
					return fmt.Errorf("delete revision %d %T: %w", entry.Revision, obj, err)
				}
			}
			// DELETE can leave the object terminating behind another finalizer.
			// Only a live read can retire this revision's cleanup record.
			err = ctx.Kube().LiveReader().Get(ctx, key, obj)
			if errors.IsNotFound(err) {
				continue
			}
			if err != nil {
				return fmt.Errorf("verify revision %d %T deletion: %w", entry.Revision, obj, err)
			}
			if metav1.IsControlledBy(obj, environment) {
				return reconcilex.RequeueAfter(workspaceDependencyRequeue)
			}
		}
	}

	environment.Status.Revisions = kept
	err = ctx.Checkpoint()
	if err != nil {
		return fmt.Errorf("record collected WorkspaceEnvironment revisions: %w", err)
	}

	logf.FromContext(ctx).Info("Collected WorkspaceEnvironment revisions", "revisions", lo.Map(collected, func(entry workspacesv1alpha1.EnvironmentRevision, _ int) int64 { return entry.Revision }))

	return nil
}

func environmentsForWorkspace(_ context.Context, object client.Object) []reconcile.Request {
	return lo.Map(environmentReferenceNames(object), func(name string, _ int) reconcile.Request {
		return reconcile.Request{Name: name, Namespace: object.GetNamespace()}
	})
}
