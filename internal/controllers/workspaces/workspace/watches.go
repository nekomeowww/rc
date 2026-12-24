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
	"slices"

	"github.com/samber/lo"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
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
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// Field indexes the Workspace controller registers and its watch mappers
// read. They map a changed object to the Workspaces that use it without
// listing every Workspace.
var (
	// workspaceEnvironmentIndex indexes Workspaces by the
	// WorkspaceEnvironments they reference.
	workspaceEnvironmentIndex = reconcilex.FieldIndex[*workspacesv1alpha1.Workspace]{
		Field: "rc.workspace.spec.environments",
		Extract: func(ws *workspacesv1alpha1.Workspace) []string {
			return lo.Uniq(lo.Map(ws.Spec.Environments, func(entry workspacesv1alpha1.WorkspaceEnvironmentReference, _ int) string {
				return entry.Name
			}))
		},
	}
	// workspaceMountIndex indexes Workspaces by the Worktrees and
	// Repositories their spec mounts.
	workspaceMountIndex = reconcilex.FieldIndex[*workspacesv1alpha1.Workspace]{
		Field:   "rc.workspace.spec.mounts",
		Extract: mountedNames,
	}
	// workspaceObjectRefIndex indexes Workspaces by the ConfigMaps and
	// Secrets their spec references, as "ConfigMap/<name>" and
	// "Secret/<name>".
	workspaceObjectRefIndex = reconcilex.FieldIndex[*workspacesv1alpha1.Workspace]{
		Field:   "rc.workspace.spec.objectRefs",
		Extract: referencedObjects,
	}
	// workspaceRuntimeDefinitionIndex indexes Workspaces by the
	// RuntimeDefinition their Pod runs on (status.runtime.definition.name).
	workspaceRuntimeDefinitionIndex = reconcilex.FieldIndex[*workspacesv1alpha1.Workspace]{
		Field: "rc.workspace.status.runtime.definition",
		Extract: func(ws *workspacesv1alpha1.Workspace) []string {
			if ws.Status.Runtime == nil || ws.Status.Runtime.Definition == nil {
				return nil
			}

			return []string{ws.Status.Runtime.Definition.Name}
		},
	}
	// worktreeHolderIndex indexes Worktrees by the UIDs of the Workspaces
	// that hold them.
	worktreeHolderIndex = reconcilex.FieldIndex[*repositoriesv1alpha1.Worktree]{
		Field: workspace.WorktreeHolderIndex,
		Extract: func(worktree *repositoriesv1alpha1.Worktree) []string {
			return workspace.WorktreeHolderIndexValues(worktree)
		},
	}
)

// SetupWithManager registers the field indexes and watches of the Workspace
// controller.
func (r *WorkspaceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.APIReader = mgr.GetAPIReader()
	if r.EventRecorder == nil {
		r.EventRecorder = mgr.GetEventRecorder("workspaces-workspace")
	}

	if r.Config.Current() == nil {
		return stderrors.New("manager config store must be configured")
	}

	ctx := context.Background()

	for _, register := range []func(context.Context, ctrl.Manager) error{
		workspaceEnvironmentIndex.Register,
		workspaceMountIndex.Register,
		workspaceObjectRefIndex.Register,
		workspaceRuntimeDefinitionIndex.Register,
		worktreeHolderIndex.Register,
	} {
		err := register(ctx, mgr)
		if err != nil {
			return err
		}
	}

	_, err := r.ensureRunner()
	if err != nil {
		return err
	}

	reader := mgr.GetClient()
	byIndex := func(index reconcilex.FieldIndex[*workspacesv1alpha1.Workspace], key func(client.Object) string) handler.EventHandler {
		return handler.EnqueueRequestsFromMapFunc(index.EnqueueMapper(reader, func() client.ObjectList { return new(workspacesv1alpha1.WorkspaceList) }, key))
	}

	ctrlBuilder := ctrl.NewControllerManagedBy(mgr).
		For(&workspacesv1alpha1.Workspace{}).
		Owns(&corev1.PersistentVolumeClaim{}).
		Owns(&corev1.Pod{}).
		Owns(&corev1.ConfigMap{}).
		Owns(&batchv1.Job{}).
		Watches(&workspacesv1alpha1.WorkspaceExec{}, handler.EnqueueRequestsFromMapFunc(workspaceForProcess)).
		Watches(&workspacesv1alpha1.WorkspaceEnvironment{}, byIndex(workspaceEnvironmentIndex, client.Object.GetName)).
		Watches(&repositoriesv1alpha1.Repository{}, byIndex(workspaceMountIndex, repositoryMountKey)).
		Watches(&repositoriesv1alpha1.Worktree{}, handler.EnqueueRequestsFromMapFunc(r.workspacesForWorktree)).
		Watches(&corev1.ConfigMap{}, byIndex(workspaceObjectRefIndex, objectRefKey("ConfigMap")),
			builder.WithPredicates(predicate.ResourceVersionChangedPredicate{})).
		// TODO: the manager caches every Secret in the cluster. T8 adds the
		// rc.ayaka.io/secret-consumer label for a label-filtered Secret cache,
		// but Workspace spec.secretRefs, env and service secretKeyRefs, the
		// data plane token, and device Secrets carry no label yet. Filter the
		// cache once this controller labels them (or reads them live) and the
		// T8 label is on the integration branch.
		Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(r.workspacesForSecret)).
		Watches(&corev1.Event{}, handler.EnqueueRequestsFromMapFunc(r.workspaceForClaimEvent),
			builder.WithPredicates(claimWarningEvents())).
		Watches(&configsv1alpha1.RuntimeDefinition{}, reconcilex.NewWatchHandler[*configsv1alpha1.RuntimeDefinition](r.workspacesForRuntimeDefinition),
			builder.WithPredicates(runtimeDefinitionChanged()))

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

func mountedNames(ws *workspacesv1alpha1.Workspace) []string {
	names := make([]string, 0, len(ws.Spec.Mounts))

	for _, mount := range ws.Spec.Mounts {
		switch {
		case mount.WorktreeRef != nil:
			names = append(names, "Worktree/"+mount.WorktreeRef.Name)
		case mount.RepositoryRef != nil:
			names = append(names, "Repository/"+mount.RepositoryRef.Name)
		}
	}

	return lo.Uniq(names)
}

func repositoryMountKey(obj client.Object) string { return "Repository/" + obj.GetName() }

func referencedObjects(ws *workspacesv1alpha1.Workspace) []string {
	refs := make([]string, 0, len(ws.Spec.ConfigMapRefs)+len(ws.Spec.SecretRefs))

	for _, ref := range ws.Spec.ConfigMapRefs {
		refs = append(refs, "ConfigMap/"+ref.Name)
	}

	for _, ref := range slices.Concat(ws.Spec.SecretRefs, ws.Spec.CredentialRefs, ws.Spec.AgentCredentialRefs) {
		refs = append(refs, "Secret/"+ref.Name)
	}

	for _, service := range ws.Spec.Services {
		for _, variable := range service.Env {
			switch from := variable.ValueFrom; {
			case from == nil:
			case from.SecretKeyRef != nil:
				refs = append(refs, "Secret/"+from.SecretKeyRef.Name)
			case from.ConfigMapKeyRef != nil:
				refs = append(refs, "ConfigMap/"+from.ConfigMapKeyRef.Name)
			}
		}
	}

	if dp := ws.Spec.DataPlane; dp != nil && dp.AccessTokenSecretRef != nil {
		refs = append(refs, "Secret/"+dp.AccessTokenSecretRef.Name)
	}

	return lo.Uniq(refs)
}

func objectRefKey(kind string) func(client.Object) string {
	return func(obj client.Object) string { return kind + "/" + obj.GetName() }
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

// workspacesForWorktree wakes the Workspaces whose spec mounts the Worktree
// and the Workspaces its hold set names, which may no longer mount it.
func (r *WorkspaceReconciler) workspacesForWorktree(ctx context.Context, obj client.Object) []reconcile.Request {
	worktree, ok := obj.(*repositoriesv1alpha1.Worktree)
	if !ok {
		return nil
	}

	requests := workspaceMountIndex.EnqueueMapper(
		r.Client,
		func() client.ObjectList { return new(workspacesv1alpha1.WorkspaceList) },
		func(o client.Object) string { return "Worktree/" + o.GetName() },
	)(ctx, worktree)

	state, err := worktrees.Decode(worktree)
	if err == nil {
		for _, holder := range state.Holders {
			if holder.Kind == worktrees.KindWorkspace && holder.Name != "" {
				requests = append(requests, reconcile.Request{Namespace: worktree.Namespace, Name: holder.Name})
			}
		}
	}

	return lo.Uniq(requests)
}

// workspacesForSecret wakes the Workspaces that reference the Secret and the
// Workspace a devices Secret belongs to.
func (r *WorkspaceReconciler) workspacesForSecret(ctx context.Context, obj client.Object) []reconcile.Request {
	requests := workspaceObjectRefIndex.EnqueueMapper(
		r.Client,
		func() client.ObjectList { return new(workspacesv1alpha1.WorkspaceList) },
		objectRefKey("Secret"),
	)(ctx, obj)

	if name := obj.GetLabels()[metadata.LabelDeviceWorkspace]; name != "" {
		requests = append(requests, reconcile.Request{Namespace: obj.GetNamespace(), Name: name})
	}

	return lo.Uniq(requests)
}

// claimWarningEvents passes Warning Events about PersistentVolumeClaims, which
// report a failed provisioning such as a VolumeSnapshot restore.
func claimWarningEvents() predicate.Predicate {
	return predicate.NewPredicateFuncs(func(obj client.Object) bool {
		ev, ok := obj.(*corev1.Event)

		return ok && ev.Type == corev1.EventTypeWarning && ev.InvolvedObject.Kind == "PersistentVolumeClaim"
	})
}

// workspaceForClaimEvent wakes the Workspace that controls the claim an Event
// is about.
func (r *WorkspaceReconciler) workspaceForClaimEvent(ctx context.Context, obj client.Object) []reconcile.Request {
	ev, ok := obj.(*corev1.Event)
	if !ok {
		return nil
	}

	claim := new(corev1.PersistentVolumeClaim)

	err := r.Get(ctx, client.ObjectKey{Namespace: ev.InvolvedObject.Namespace, Name: ev.InvolvedObject.Name}, claim)
	if err != nil {
		return nil
	}

	owner := metav1.GetControllerOf(claim)
	if owner == nil || owner.Kind != "Workspace" {
		return nil
	}

	return []reconcile.Request{{Namespace: claim.Namespace, Name: owner.Name}}
}

// runtimeDefinitionChanged passes a RuntimeDefinition whose spec or Accepted
// condition changed: either can change which definition applies.
func runtimeDefinitionChanged() predicate.Predicate {
	return predicate.Funcs{
		UpdateFunc: func(e event.UpdateEvent) bool {
			if e.ObjectOld.GetGeneration() != e.ObjectNew.GetGeneration() {
				return true
			}

			before, okOld := e.ObjectOld.(*configsv1alpha1.RuntimeDefinition)
			after, okNew := e.ObjectNew.(*configsv1alpha1.RuntimeDefinition)
			if !okOld || !okNew {
				return true
			}

			accepted := func(def *configsv1alpha1.RuntimeDefinition) metav1.ConditionStatus {
				cond := meta.FindStatusCondition(def.Status.Conditions, configsv1alpha1.RuntimeDefinitionConditionAccepted)
				if cond == nil {
					return metav1.ConditionUnknown
				}

				return cond.Status
			}

			return accepted(before) != accepted(after)
		},
	}
}

// workspacesForRuntimeDefinition wakes the Workspaces whose Pod runs on the
// definitions and the Workspaces in the namespaces they select (ADR 0016). An
// Update passes the old and the new definition, so a narrowed match still
// wakes the Workspaces it no longer selects.
func (r *WorkspaceReconciler) workspacesForRuntimeDefinition(ctx context.Context, defs ...*configsv1alpha1.RuntimeDefinition) []reconcile.Request {
	names := lo.Uniq(lo.Map(defs, func(def *configsv1alpha1.RuntimeDefinition, _ int) string { return def.Name }))
	items := make([]workspacesv1alpha1.Workspace, 0, len(names))

	for _, name := range names {
		recorded := new(workspacesv1alpha1.WorkspaceList)

		err := r.List(ctx, recorded, workspaceRuntimeDefinitionIndex.Matching(name))
		if err != nil {
			logf.FromContext(ctx).Error(err, "Failed to list Workspaces running on RuntimeDefinition", "runtimeDefinition", name)
		}

		items = append(items, recorded.Items...)
	}

	var selected workspacesv1alpha1.WorkspaceList

	// TODO: a RuntimeDefinition selects by namespace only, and the cache has
	// no namespace index of Workspaces beyond the namespace itself, so this
	// lists every cached Workspace and filters. Index by namespace selector
	// once definitions select by more than namespace.
	err := r.List(ctx, &selected)
	if err != nil {
		logf.FromContext(ctx).Error(err, "Failed to list Workspaces for RuntimeDefinition watch")
	}

	items = append(items, lo.Filter(selected.Items, func(ws workspacesv1alpha1.Workspace, _ int) bool {
		return workspaceobj.RuntimeDefinitionMatchesAnyNamespace(ws.Namespace, defs...)
	})...)

	return lo.Uniq(lo.Map(items, func(ws workspacesv1alpha1.Workspace, _ int) reconcile.Request {
		return reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&ws)}
	}))
}
