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

package workspacectrl

import (
	"context"
	stderrors "errors"

	"github.com/samber/lo"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/volumesnapshots"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// SetupWithManager sets up the Workspace controller with the Manager.
func (r *WorkspaceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.APIReader = mgr.GetAPIReader()

	if r.Config.Current() == nil {
		return stderrors.New("manager config store must be configured")
	}

	ctrlBuilder := ctrl.NewControllerManagedBy(mgr).
		For(&workspacesv1alpha1.Workspace{}).
		Owns(&corev1.PersistentVolumeClaim{}).
		Owns(&corev1.Pod{}).
		Owns(&corev1.ConfigMap{}).
		Owns(&batchv1.Job{}).
		Watches(
			&workspacesv1alpha1.WorkspaceExec{},
			handler.EnqueueRequestsFromMapFunc(workspaceForProcess),
		).
		Watches(
			&workspacesv1alpha1.WorkspaceEnvironment{},
			handler.EnqueueRequestsFromMapFunc(reconcilex.EnqueueMatching[*workspacesv1alpha1.WorkspaceList](
				r.Client,
				func(ws *workspacesv1alpha1.Workspace, trigger client.Object) bool {
					return lo.ContainsBy(ws.Spec.Environments, func(entry workspacesv1alpha1.WorkspaceEnvironmentReference) bool {
						return entry.Name == trigger.GetName()
					})
				},
			)),
		).
		Watches(
			&repositoriesv1alpha1.Worktree{},
			handler.EnqueueRequestsFromMapFunc(reconcilex.EnqueueMatching[*workspacesv1alpha1.WorkspaceList](
				r.Client,
				func(ws *workspacesv1alpha1.Workspace, trigger client.Object) bool {
					return lo.ContainsBy(ws.Spec.Mounts, func(mount workspacesv1alpha1.WorkspaceMount) bool {
						return mount.WorktreeRef != nil && mount.WorktreeRef.Name == trigger.GetName()
					})
				},
			)),
		).
		Watches(
			&configsv1alpha1.RuntimeDefinition{},
			reconcilex.NewWatchHandler[*configsv1alpha1.RuntimeDefinition](r.workspacesForRuntimeDefinition),
			builder.WithPredicates(predicate.GenerationChangedPredicate{}),
		).
		Watches(
			&corev1.Secret{},
			handler.EnqueueRequestsFromMapFunc(workspaceForDevicesSecret),
			builder.WithPredicates(predicate.NewPredicateFuncs(hasDeviceWorkspaceLabel)),
		)

	if reconcilex.HasGVK(mgr, resourcev1.SchemeGroupVersion.WithKind("ResourceClaimTemplate")) {
		ctrlBuilder = ctrlBuilder.Owns(&resourcev1.ResourceClaimTemplate{})
	}
	if reconcilex.HasGVK(mgr, volumesnapshots.GVK) {
		snap := &unstructured.Unstructured{}
		snap.SetGroupVersionKind(volumesnapshots.GVK)
		ctrlBuilder = ctrlBuilder.Owns(snap)
	}
	if r.ConfigReloadEvents != nil {
		ctrlBuilder = ctrlBuilder.WatchesRawSource(source.Channel(r.ConfigReloadEvents, &handler.EnqueueRequestForObject{}))
	}

	return ctrlBuilder.
		Named("workspaces-workspace").
		Complete(r)
}

func workspaceForProcess(_ context.Context, obj client.Object) []reconcile.Request {
	exec, ok := obj.(*workspacesv1alpha1.WorkspaceExec)
	if !ok || exec.Spec.TargetRef.Kind != workspacesv1alpha1.WorkspaceExecTargetWorkspace || exec.Spec.TargetRef.Name == "" {
		return nil
	}

	return []reconcile.Request{
		{
			Namespace: exec.Namespace,
			Name:      exec.Spec.TargetRef.Name,
		},
	}
}

func hasDeviceWorkspaceLabel(obj client.Object) bool {
	return obj != nil && obj.GetLabels()[metadata.LabelDeviceWorkspace] != ""
}

func workspaceForDevicesSecret(_ context.Context, obj client.Object) []reconcile.Request {
	if obj == nil {
		return nil
	}

	wsName := obj.GetLabels()[metadata.LabelDeviceWorkspace]
	if wsName == "" {
		return nil
	}

	return []reconcile.Request{
		{
			NamespacedName: types.NamespacedName{
				Namespace: obj.GetNamespace(),
				Name:      wsName,
			},
		},
	}
}

func (r *WorkspaceReconciler) workspacesForRuntimeDefinition(ctx context.Context, defs ...*configsv1alpha1.RuntimeDefinition) []reconcile.Request {
	var list workspacesv1alpha1.WorkspaceList

	err := r.List(ctx, &list)
	if err != nil {
		logf.FromContext(ctx).Error(err, "Failed to list Workspaces for RuntimeDefinition watch")
		return nil
	}

	return lo.FilterMap(list.Items, func(ws workspacesv1alpha1.Workspace, _ int) (reconcile.Request, bool) {
		if !workspaceobj.RuntimeDefinitionMatchesAnyNamespace(ws.Namespace, defs...) {
			return reconcile.Request{}, false
		}

		return reconcile.Request{
			NamespacedName: client.ObjectKeyFromObject(&ws),
		}, true
	})
}
