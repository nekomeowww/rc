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

package environmentctrl

import (
	"context"
	"sync"

	corev1 "k8s.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// WorkspaceEnvironmentRetentionReconciler is the Environment entry point to
// history retention; its queue contains ordinary Environment names.
type WorkspaceEnvironmentRetentionReconciler struct {
	client.Client

	// APIReader is required. It bypasses the informer cache; SetupWithManager
	// sets it from the manager.
	APIReader client.Reader
	// History prunes the editor supervisor's finished process records.
	History workspaceobj.HistoryPruner

	retention     *workspaceobj.HistoryRetention
	retentionOnce sync.Once
	runnerOnce    sync.Once
	runner        *reconcilex.Runner[*workspacesv1alpha1.WorkspaceEnvironment]
}

// Reconcile applies history retention on the editor's running supervisor.
func (r *WorkspaceEnvironmentRetentionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return r.ensureRunner().Reconcile(ctx, req)
}

// SetupWithManager registers kind-filtered execution events and owned workers.
func (r *WorkspaceEnvironmentRetentionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacesv1alpha1.WorkspaceEnvironment{}).
		Watches(&workspacesv1alpha1.WorkspaceExec{}, handler.EnqueueRequestsFromMapFunc(environmentForExec)).
		Owns(&corev1.Pod{}).
		Named("workspaces-environment-retention").
		Complete(r)
}

func (r *WorkspaceEnvironmentRetentionReconciler) ensureRunner() *reconcilex.Runner[*workspacesv1alpha1.WorkspaceEnvironment] {
	r.runnerOnce.Do(func() {
		kube := reconcilex.NewKube(r.Client, reconcilex.WithLiveReader(r.APIReader))

		r.runner = reconcilex.NewRunner(
			"workspaces-environment-retention",
			kube,
			func() *workspacesv1alpha1.WorkspaceEnvironment { return new(workspacesv1alpha1.WorkspaceEnvironment) },
			reconcilex.WithReconciler(r.reconcileHistory),
		)
	})

	return r.runner
}

func (r *WorkspaceEnvironmentRetentionReconciler) reconcileHistory(ctx *environmentContext) error {
	target := ctx.Object()

	r.retentionOnce.Do(func() {
		r.retention = workspaceobj.NewHistoryRetention(ctx.Kube().LiveReader(), r.History, nil)
	})

	after := r.retention.Sync(ctx, target, target.Status.EditorPodName, target.Spec.ExecutionRetention)
	if after <= 0 {
		return nil
	}

	return reconcilex.RequeueAfter(after)
}
