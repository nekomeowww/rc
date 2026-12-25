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
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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
	runtimedefinitionctrl "github.com/nekomeowww/rc/internal/controllers/configs/runtimedefinition"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/volumesnapshots"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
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
	// workspaceObjectRefIndex indexes Workspaces by the ConfigMaps,
	// Secrets, Credentials, and AgentCredentials their spec references, as
	// "<Kind>/<name>".
	workspaceObjectRefIndex = reconcilex.FieldIndex[*workspacesv1alpha1.Workspace]{
		Field:   "rc.workspace.spec.objectRefs",
		Extract: referencedObjects,
	}
	// workspaceRuntimeDefinitionIndex indexes Workspaces by the
	// RuntimeDefinitions status.runtime records, applied
	// (status.runtime.definition.name) or skipped.
	workspaceRuntimeDefinitionIndex = reconcilex.FieldIndex[*workspacesv1alpha1.Workspace]{
		Field: "rc.workspace.status.runtime.definition",
		Extract: func(ws *workspacesv1alpha1.Workspace) []string {
			recorded := ws.Status.Runtime
			if recorded == nil {
				return nil
			}

			names := lo.Map(recorded.Skipped, func(skipped runtimedef.SkippedDefinition, _ int) string { return skipped.Name })
			if recorded.Definition != nil {
				names = append(names, recorded.Definition.Name)
			}

			return lo.Uniq(names)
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
	// pendingClaimStorageClassIndex indexes the Pending PVCs a Workspace
	// controls by their StorageClass name.
	pendingClaimStorageClassIndex = reconcilex.FieldIndex[*corev1.PersistentVolumeClaim]{
		Field: "rc.workspace.pendingClaim.storageClass",
		Extract: func(claim *corev1.PersistentVolumeClaim) []string {
			owner := metav1.GetControllerOf(claim)
			if claim.Status.Phase != corev1.ClaimPending || claim.Spec.StorageClassName == nil || *claim.Spec.StorageClassName == "" ||
				owner == nil || owner.Kind != "Workspace" || owner.APIVersion != workspacesv1alpha1.GroupVersion.String() {
				return nil
			}

			return []string{*claim.Spec.StorageClassName}
		},
	}
	// repositoryHolderIndex indexes Repository access Leases by the UIDs of
	// the Workspaces that hold them.
	repositoryHolderIndex = reconcilex.FieldIndex[*coordinationv1.Lease]{
		Field: workspace.RepositoryHolderIndex,
		Extract: func(lease *coordinationv1.Lease) []string {
			return workspace.RepositoryHolderIndexValues(lease)
		},
	}
)

// SetupWithManager registers the field indexes and watches of the Workspace
// controller.
func (r *WorkspaceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.hooks = reconcilex.WithManagerHooks(mgr)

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
		repositoryHolderIndex.Register,
		pendingClaimStorageClassIndex.Register,
	} {
		err := register(ctx, mgr)
		if err != nil {
			return err
		}
	}

	_, err := r.build()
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
		// NOTICE: the manager caches only Repository access Leases
		// (volumeaccess.LeaseCacheSelector), so this watch sees no other
		// Lease. It wakes the Workspaces a hold set names, so a hold the cache
		// delivers after a release pass is released on the next one, and the
		// Workspaces that mount the Repository when a holder is released.
		Watches(&coordinationv1.Lease{}, r.repositoryLeaseHandler()).
		Watches(&corev1.ConfigMap{}, handler.EnqueueRequestsFromMapFunc(r.workspacesForConfigMap),
			builder.WithPredicates(predicate.ResourceVersionChangedPredicate{})).
		// NOTICE: the manager caches only Secrets labeled
		// metadata.LabelSecretConsumer, so this watch sees only labeled
		// Secrets. DependenciesReady labels the user Secrets a Workspace
		// references (DependenciesPhase.Act); the Device controller labels the
		// devices Secret. Credential and AgentCredential Secrets are labeled
		// by their own controllers, whose status change wakes the Workspace
		// through the two watches below.
		Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(r.workspacesForSecret)).
		Watches(&configsv1alpha1.Credential{}, byIndex(workspaceObjectRefIndex, objectRefKey("Credential"))).
		Watches(&configsv1alpha1.AgentCredential{}, byIndex(workspaceObjectRefIndex, objectRefKey("AgentCredential"))).
		Watches(&storagev1.StorageClass{}, handler.EnqueueRequestsFromMapFunc(r.workspacesForStorageClass)).
		Watches(&corev1.Event{}, handler.EnqueueRequestsFromMapFunc(r.workspaceForClaimEvent),
			builder.WithPredicates(claimWarningEvents())).
		Watches(&configsv1alpha1.RuntimeDefinition{}, reconcilex.NewWatchHandler[*configsv1alpha1.RuntimeDefinition](r.workspacesForRuntimeDefinition),
			builder.WithPredicates(runtimedefinitionctrl.ResolverInputChanged()))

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
	refs := make([]string, 0, len(ws.Spec.ConfigMapRefs)+len(ws.Spec.SecretRefs)+len(ws.Spec.CredentialRefs)+len(ws.Spec.AgentCredentialRefs))

	for _, ref := range ws.Spec.ConfigMapRefs {
		refs = append(refs, "ConfigMap/"+ref.Name)
	}

	for _, ref := range ws.Spec.SecretRefs {
		refs = append(refs, "Secret/"+ref.Name)
	}

	for _, ref := range ws.Spec.CredentialRefs {
		refs = append(refs, "Credential/"+ref.Name)
	}

	for _, ref := range ws.Spec.AgentCredentialRefs {
		refs = append(refs, "AgentCredential/"+ref.Name)
	}

	// Services inherit spec.env, so its references count only with services.
	var variables []corev1.EnvVar
	if len(ws.Spec.Services) > 0 {
		variables = append(variables, ws.Spec.Env...)
	}

	for _, service := range ws.Spec.Services {
		variables = append(variables, service.Env...)
	}

	for _, variable := range variables {
		switch from := variable.ValueFrom; {
		case from == nil:
		case from.SecretKeyRef != nil:
			refs = append(refs, "Secret/"+from.SecretKeyRef.Name)
		case from.ConfigMapKeyRef != nil:
			refs = append(refs, "ConfigMap/"+from.ConfigMapKeyRef.Name)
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

	state, err := worktreeobj.Decode(worktree)
	if err == nil {
		for _, holder := range state.Holders {
			if holder.Kind == worktreeobj.KindWorkspace && holder.Name != "" {
				requests = append(requests, reconcile.Request{Namespace: worktree.Namespace, Name: holder.Name})
			}
		}
	}

	return lo.Uniq(requests)
}

// repositoryLeaseHandler wakes Workspaces on Repository access Lease events:
// the Workspaces a hold set names, and, when an update releases a holder,
// the Workspaces that mount the Lease's Repository. A Workspace whose
// admission found the Lease busy is not in the hold set, and a reservation
// released before the Repository controller mirrors it changes no
// Repository status, so only the release can wake it.
func (r *WorkspaceReconciler) repositoryLeaseHandler() handler.EventHandler {
	return reconcilex.NewWatchHandler[*coordinationv1.Lease](r.workspacesForRepositoryLease)
}

func (r *WorkspaceReconciler) workspacesForRepositoryLease(ctx context.Context, leases ...*coordinationv1.Lease) []reconcile.Request {
	requests := lo.FlatMap(leases, func(lease *coordinationv1.Lease, _ int) []reconcile.Request {
		return workspacesForRepositoryLease(ctx, lease)
	})

	if len(leases) == 2 && releasesHolder(leases[0], leases[1]) {
		if repository := leaseRepositoryName(leases[1]); repository != "" {
			requests = append(requests, workspaceMountIndex.EnqueueMapper(
				r.Client,
				func() client.ObjectList { return new(workspacesv1alpha1.WorkspaceList) },
				func(client.Object) string { return "Repository/" + repository },
			)(ctx, leases[1])...)
		}
	}

	return lo.Uniq(requests)
}

// releasesHolder reports whether a holder of old is missing from current. An
// unreadable hold set counts as a release, so waiting Workspaces look again.
func releasesHolder(old, current *coordinationv1.Lease) bool {
	before, err := volumeaccess.Decode(old)
	if err != nil {
		return false
	}

	after, err := volumeaccess.Decode(current)
	if err != nil {
		return true
	}

	return lo.SomeBy(before.Holders, func(holder holdset.Holder) bool {
		return !lo.ContainsBy(after.Holders, func(kept holdset.Holder) bool { return kept.Key() == holder.Key() })
	})
}

// leaseRepositoryName returns the Repository that owns an access Lease.
func leaseRepositoryName(lease *coordinationv1.Lease) string {
	owner, found := lo.Find(lease.OwnerReferences, func(ref metav1.OwnerReference) bool {
		return ref.Kind == "Repository" && ref.APIVersion == repositoriesv1alpha1.SchemeGroupVersion.String()
	})
	if !found {
		return ""
	}

	return owner.Name
}

// workspacesForRepositoryLease wakes the Workspaces a Repository access
// Lease's hold set names.
func workspacesForRepositoryLease(_ context.Context, obj client.Object) []reconcile.Request {
	lease, ok := obj.(*coordinationv1.Lease)
	if !ok {
		return nil
	}

	state, err := volumeaccess.Decode(lease)
	if err != nil {
		return nil
	}

	return lo.Uniq(lo.FilterMap(state.Holders, func(holder holdset.Holder, _ int) (reconcile.Request, bool) {
		return reconcile.Request{Namespace: lease.Namespace, Name: holder.Name}, holder.Kind == volumeaccess.KindWorkspace && holder.Name != ""
	}))
}

// workspacesForConfigMap wakes the Workspaces that reference the ConfigMap,
// and, for an Environment revision ConfigMap, the Workspaces that use its
// Environment: only the Environment's status names a revision ConfigMap, and
// that status can reach the cache before the ConfigMap does.
func (r *WorkspaceReconciler) workspacesForConfigMap(ctx context.Context, obj client.Object) []reconcile.Request {
	listWorkspaces := func() client.ObjectList { return new(workspacesv1alpha1.WorkspaceList) }

	requests := workspaceObjectRefIndex.EnqueueMapper(r.Client, listWorkspaces, objectRefKey("ConfigMap"))(ctx, obj)

	if environment := obj.GetLabels()[workspaceobj.EnvironmentManagedByLabel]; environment != "" {
		requests = append(requests, workspaceEnvironmentIndex.EnqueueMapper(
			r.Client,
			listWorkspaces,
			func(client.Object) string { return environment },
		)(ctx, obj)...)
	}

	return lo.Uniq(requests)
}

// workspacesForStorageClass wakes the Workspaces whose Pending PVCs name
// the StorageClass. A Pending PVC that names a missing class waits as
// Immediate (volumeclaim.BindsOnFirstConsumer), and creating the class
// changes neither the PVC nor emits a Warning Event. A PVC without a class
// needs no wake here: assigning the default class updates the PVC.
func (r *WorkspaceReconciler) workspacesForStorageClass(ctx context.Context, obj client.Object) []reconcile.Request {
	claims := new(corev1.PersistentVolumeClaimList)

	err := r.List(ctx, claims, pendingClaimStorageClassIndex.Matching(obj.GetName()))
	if err != nil {
		logf.FromContext(ctx).Error(err, "Could not list Pending PersistentVolumeClaims for StorageClass", "storageClass", obj.GetName())
		return nil
	}

	return lo.Uniq(lo.FilterMap(claims.Items, func(claim corev1.PersistentVolumeClaim, _ int) (reconcile.Request, bool) {
		owner := metav1.GetControllerOf(&claim)
		if owner == nil {
			return reconcile.Request{}, false
		}

		return reconcile.Request{Namespace: claim.Namespace, Name: owner.Name}, true
	}))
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

// workspacesForRuntimeDefinition wakes the Workspaces that recorded the
// definitions, applied or skipped, and the Workspaces in the namespaces they
// select (ADR 0016). An Update passes the old and the new definition, so a
// narrowed match still wakes the Workspaces it no longer selects.
func (r *WorkspaceReconciler) workspacesForRuntimeDefinition(ctx context.Context, defs ...*configsv1alpha1.RuntimeDefinition) []reconcile.Request {
	names := lo.Uniq(lo.Map(defs, func(def *configsv1alpha1.RuntimeDefinition, _ int) string { return def.Name }))
	listOpts := make([][]client.ListOption, 0, len(names))

	for _, name := range names {
		listOpts = append(listOpts, []client.ListOption{workspaceRuntimeDefinitionIndex.Matching(name)})
	}

	namespaces, all := selectedNamespaces(defs)
	if all {
		// NOTICE: a definition without namespaces, or with a namespace glob,
		// can select a Workspace in any namespace, so the selected set is
		// the cached Workspaces of every namespace, filtered below.
		listOpts = append(listOpts, nil)
	}

	for _, namespace := range namespaces {
		listOpts = append(listOpts, []client.ListOption{client.InNamespace(namespace)})
	}

	var requests []reconcile.Request

	for _, opts := range listOpts {
		list := new(workspacesv1alpha1.WorkspaceList)

		err := r.List(ctx, list, opts...)
		if err != nil {
			logf.FromContext(ctx).Error(err, "Failed to list Workspaces for RuntimeDefinition watch")
			continue
		}

		requests = append(requests, lo.FilterMap(list.Items, func(ws workspacesv1alpha1.Workspace, _ int) (reconcile.Request, bool) {
			request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&ws)}

			return request, opts != nil || workspaceobj.RuntimeDefinitionMatchesAnyNamespace(ws.Namespace, defs...)
		})...)
	}

	return lo.Uniq(requests)
}

// selectedNamespaces returns the namespaces defs name literally, or all when
// one of them can select any namespace (no namespaces, or a glob).
//
// Reference: https://pkg.go.dev/path#Match (the metacharacters of the
// patterns managerconfig.MatchesAnyGlob matches namespaces with).
func selectedNamespaces(defs []*configsv1alpha1.RuntimeDefinition) ([]string, bool) {
	var namespaces []string

	for _, def := range defs {
		patterns := def.Spec.Match.Namespaces
		if len(patterns) == 0 || slices.ContainsFunc(patterns, managerconfig.HasGlob) {
			return nil, true
		}

		namespaces = append(namespaces, patterns...)
	}

	return lo.Uniq(namespaces), false
}
