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

package repoindex

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/samber/lo"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
)

// Dependents names the objects of one kind that a watch event wakes, found
// through one index. Its zero value is invalid; use the variables below.
type Dependents struct {
	field   string
	newList func() client.ObjectList
}

// The dependents a Repository or Worktree event can wake.
var (
	// Repositories are the Repositories themselves, found by name.
	Repositories = Dependents{field: repositoryNameField, newList: func() client.ObjectList { return new(repositoriesv1alpha1.RepositoryList) }}
	// RepositorySyncs are found by spec.repositoryRef.name.
	RepositorySyncs = Dependents{field: RepositoryRefField, newList: func() client.ObjectList { return new(repositoriesv1alpha1.RepositorySyncList) }}
	// RepositoryExecs are found by spec.repositoryRef.name.
	RepositoryExecs = Dependents{field: RepositoryRefField, newList: func() client.ObjectList { return new(repositoriesv1alpha1.RepositoryExecList) }}
	// CloningWorktrees are Worktrees found by spec.repositoryRef.name.
	CloningWorktrees = Dependents{field: RepositoryRefField, newList: func() client.ObjectList { return new(repositoriesv1alpha1.WorktreeList) }}
	// WorktreeExecs are found by spec.worktreeRef.name.
	WorktreeExecs = Dependents{field: WorktreeRefField, newList: func() client.ObjectList { return new(repositoriesv1alpha1.WorktreeExecList) }}
)

// Requests returns a request for every dependent in namespace that references
// one of names.
func (d Dependents) Requests(ctx context.Context, reader client.Reader, namespace string, names ...string) []reconcile.Request {
	if d.field == repositoryNameField {
		return requestsFor(namespace, names)
	}

	var requests []reconcile.Request

	for _, name := range compact(names) {
		requests = append(requests, listRequests(ctx, reader, d.newList(), namespace, d.field, name)...)
	}

	return dedupe(requests)
}

// ForRepository maps a Repository event to its dependents.
func ForRepository(reader client.Reader, d Dependents) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		return d.Requests(ctx, reader, obj.GetNamespace(), obj.GetName())
	}
}

// ForAccessLease maps a Repository access Lease event to the dependents of
// the Repositories that own it. The Lease is owned, not controlled.
func ForAccessLease(reader client.Reader, d Dependents) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		names := lo.FilterMap(obj.GetOwnerReferences(), func(owner metav1.OwnerReference, _ int) (string, bool) {
			return owner.Name, owner.Kind == "Repository" && groupOf(owner.APIVersion) == repositoriesv1alpha1.GroupVersion.Group
		})

		return d.Requests(ctx, reader, obj.GetNamespace(), names...)
	}
}

// ForPod maps a Pod event to the dependents of the Repositories whose parent
// volume it mounts: admission waits until such Pods stop.
func ForPod(reader client.Reader, d Dependents) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		pod, ok := obj.(*corev1.Pod)
		if !ok {
			return nil
		}

		return d.Requests(ctx, reader, pod.Namespace, repositoriesUsing(ctx, reader, pod.Namespace, ClaimNames(pod))...)
	}
}

// ForClaim maps a PersistentVolumeClaim event to the dependents of the
// Repository that controls it, and of the Repository it clones: a pending
// clone keeps a Repository writer waiting.
func ForClaim(reader client.Reader, d Dependents) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		claim, ok := obj.(*corev1.PersistentVolumeClaim)
		if !ok {
			return nil
		}

		var names []string
		if owner := controllerOf(claim, "Repository"); owner != "" {
			names = append(names, owner)
		}

		if source := claim.Spec.DataSource; source != nil && source.Kind == "PersistentVolumeClaim" {
			names = append(names, repositoriesUsing(ctx, reader, claim.Namespace, []string{source.Name})...)
		}

		return d.Requests(ctx, reader, claim.Namespace, names...)
	}
}

// ForJobPod maps a Job Pod event, through the job-name label, to the objects
// of list that record that Job in status.jobName.
func ForJobPod(reader client.Reader, newList func() client.ObjectList) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		jobName := obj.GetLabels()[batchv1.JobNameLabel]
		if jobName == "" {
			return nil
		}

		return listRequests(ctx, reader, newList(), obj.GetNamespace(), JobNameField, jobName)
	}
}

// ForBootstrapJob maps a Job event to the objects of list whose bootstrap Job
// name it carries, whoever controls the Job: deleting a Job of another owner
// that holds the name must resume the bootstrap.
func ForBootstrapJob(reader client.Reader, newList func() client.ObjectList) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		return listRequests(ctx, reader, newList(), obj.GetNamespace(), BootstrapJobField, obj.GetName())
	}
}

// WorktreesUsingPod maps a Pod event to the Worktrees whose volume it mounts.
func WorktreesUsingPod(reader client.Reader) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		pod, ok := obj.(*corev1.Pod)
		if !ok {
			return nil
		}

		var requests []reconcile.Request
		for _, claim := range compact(ClaimNames(pod)) {
			requests = append(requests, listRequests(ctx, reader, new(repositoriesv1alpha1.WorktreeList), pod.Namespace, VolumeClaimField, claim)...)
		}

		return dedupe(requests)
	}
}

// VolumeAttachmentDeleted admits only VolumeAttachment delete events, which is
// when CSI ControllerUnpublishVolume completes and a PV is safely detached.
var VolumeAttachmentDeleted = predicate.Funcs{
	CreateFunc:  func(event.CreateEvent) bool { return false },
	UpdateFunc:  func(event.UpdateEvent) bool { return false },
	DeleteFunc:  func(event.DeleteEvent) bool { return true },
	GenericFunc: func(event.GenericEvent) bool { return false },
}

// ForVolumeAttachment maps a deleted VolumeAttachment to the dependents of any
// Repository whose parent PersistentVolumeClaim binds that PersistentVolume.
func ForVolumeAttachment(reader client.Reader, d Dependents) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		claims := claimsForVolumeAttachment(ctx, reader, obj)
		if len(claims) == 0 {
			return nil
		}

		requests := make([]reconcile.Request, 0, len(claims))

		for _, claim := range claims {
			names := repositoriesUsing(ctx, reader, claim.Namespace, []string{claim.Name})
			requests = append(requests, d.Requests(ctx, reader, claim.Namespace, names...)...)
		}

		return dedupe(requests)
	}
}

// WorktreesForVolumeAttachment maps a deleted VolumeAttachment to both:
//   - Worktrees waiting to clone a parent Repository PVC whose PV just detached,
//   - Worktrees whose own bootstrap child PVC just detached.
func WorktreesForVolumeAttachment(reader client.Reader) handler.MapFunc {
	parentMapper := ForVolumeAttachment(reader, CloningWorktrees)

	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		requests := parentMapper(ctx, obj)

		for _, claim := range claimsForVolumeAttachment(ctx, reader, obj) {
			requests = append(requests, listRequests(ctx, reader, new(repositoriesv1alpha1.WorktreeList), claim.Namespace, VolumeClaimField, claim.Name)...)
		}

		return dedupe(requests)
	}
}

// WorktreeExecsForVolumeAttachment maps a deleted VolumeAttachment to any
// WorktreeExec waiting to release its writer hold on the Worktree whose child
// PVC binds that PersistentVolume.
func WorktreeExecsForVolumeAttachment(reader client.Reader) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		claims := claimsForVolumeAttachment(ctx, reader, obj)
		requests := make([]reconcile.Request, 0, len(claims))

		for _, claim := range claims {
			worktrees := listRequests(ctx, reader, new(repositoriesv1alpha1.WorktreeList), claim.Namespace, VolumeClaimField, claim.Name)
			names := lo.Map(worktrees, func(req reconcile.Request, _ int) string { return req.Name })
			requests = append(requests, WorktreeExecs.Requests(ctx, reader, claim.Namespace, names...)...)
		}

		return dedupe(requests)
	}
}

func claimsForVolumeAttachment(ctx context.Context, reader client.Reader, obj client.Object) []corev1.PersistentVolumeClaim {
	va, ok := obj.(*storagev1.VolumeAttachment)
	if !ok || va.Spec.Source.PersistentVolumeName == nil || *va.Spec.Source.PersistentVolumeName == "" {
		return nil
	}

	pvName := *va.Spec.Source.PersistentVolumeName
	claims := new(corev1.PersistentVolumeClaimList)

	err := reader.List(ctx, claims, client.MatchingFields{ClaimVolumeNameField: pvName})
	if err != nil {
		logf.FromContext(ctx).Error(err, "Could not list PersistentVolumeClaims for VolumeAttachment", "persistentVolume", pvName)
		return nil
	}

	return claims.Items
}

func repositoriesUsing(ctx context.Context, reader client.Reader, namespace string, claims []string) []string {
	var names []string

	for _, claim := range compact(claims) {
		for _, request := range listRequests(ctx, reader, new(repositoriesv1alpha1.RepositoryList), namespace, VolumeClaimField, claim) {
			names = append(names, request.Name)
		}
	}

	return names
}

func listRequests(ctx context.Context, reader client.Reader, list client.ObjectList, namespace, field, value string) []reconcile.Request {
	err := reader.List(ctx, list, client.InNamespace(namespace), client.MatchingFields{field: value})
	if err != nil {
		logf.FromContext(ctx).Error(err, "Could not list objects for field index", "field", field, "value", value)
		return nil
	}

	var requests []reconcile.Request

	_ = apimeta.EachListItem(list, func(item runtime.Object) error {
		if co, ok := item.(client.Object); ok {
			requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(co)})
		}

		return nil
	})

	return requests
}

func controllerOf(obj client.Object, kind string) string {
	for _, owner := range obj.GetOwnerReferences() {
		if owner.Controller != nil && *owner.Controller && owner.Kind == kind && groupOf(owner.APIVersion) == repositoriesv1alpha1.GroupVersion.Group {
			return owner.Name
		}
	}

	return ""
}

func groupOf(apiVersion string) string {
	gv, err := schema.ParseGroupVersion(apiVersion)
	if err != nil {
		return ""
	}

	return gv.Group
}

func requestsFor(namespace string, names []string) []reconcile.Request {
	return lo.Map(compact(names), func(name string, _ int) reconcile.Request {
		return reconcile.Request{Namespace: namespace, Name: name}
	})
}

func compact(values []string) []string {
	out := slices.Clone(values)
	out = slices.DeleteFunc(out, func(v string) bool { return v == "" })
	slices.Sort(out)

	return slices.Compact(out)
}

func dedupe(requests []reconcile.Request) []reconcile.Request {
	slices.SortFunc(requests, func(a, b reconcile.Request) int {
		return cmp.Or(strings.Compare(a.Namespace, b.Namespace), strings.Compare(a.Name, b.Name))
	})

	return slices.Compact(requests)
}
