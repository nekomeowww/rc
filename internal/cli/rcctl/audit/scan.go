package audit

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

const (
	repoAPI                  = "repositories.rc.ayaka.io/v1alpha1"
	workspaceAPI             = "workspaces.rc.ayaka.io/v1alpha1"
	pvcKind                  = "PersistentVolumeClaim"
	worktreeKind             = "Worktree"
	repositoryKind           = "Repository"
	workspaceKind            = "Workspace"
	workspaceEnvironmentKind = "WorkspaceEnvironment"
	workspaceExecKind        = "WorkspaceExec"
	worktreeExecKind         = "WorktreeExec"
	workspaceExecFinalizer   = "workspaces.rc.ayaka.io/workspace-exec"
	podKind                  = "Pod"
	jobKind                  = "Job"
	ownerRelation            = "owner"
	pvcRelation              = "storage"
	runtimeRelation          = "runtime"
	mountRelation            = "mount"
	holderRelation           = "holder"
)

// Scan reads all evidence in a namespace (or all namespaces when empty).
// Callers must provide an uncached client.Reader. Unavailable lists become
// unknown observations; cancellation and invalid policy are returned as errors.
func Scan(ctx context.Context, reader client.Reader, namespace string, policy Policy, now time.Time) (Report, error) {
	err := validatePolicy(policy)
	if err != nil {
		return Report{}, err
	}

	inventory, err := scanInventory(ctx, reader, namespace, now)
	if err != nil {
		return Report{}, err
	}

	return Report{Inventory: inventory, Summary: summarize(inventory), Findings: diagnose(inventory, policy)}, nil
}

// scanInventory performs doctor's single pass over every evidence kind.
func scanInventory(ctx context.Context, reader client.Reader, namespace string, now time.Time) (Inventory, error) {
	inventory := Inventory{Namespace: namespace, ObservedAt: metav1.NewTime(now.UTC().Truncate(time.Second)), Complete: true, Resources: []Resource{}, Coverage: []Observation{}}

	for _, list := range evidenceLists() {
		err := ctx.Err()
		if err != nil {
			return Inventory{}, err
		}

		gvk := list.GetObjectKind().GroupVersionKind()

		observation := Observation{Kind: strings.TrimSuffix(gvk.Kind, "List"), APIVersion: gvk.GroupVersion().String(), Complete: true}

		err = reader.List(ctx, list, client.InNamespace(namespace))
		if err != nil {
			observation.Complete = false
			observation.Error = err.Error()
			inventory.Complete = false
		} else {
			err = meta.EachListItem(list, func(object runtime.Object) error {
				resource, ok := object.(client.Object)
				if !ok {
					return fmt.Errorf("unexpected inventory object %T", object)
				}

				inventory.Resources = append(inventory.Resources, project(resource, observation.APIVersion, observation.Kind))

				return nil
			})
			if err != nil {
				return Inventory{}, err
			}
		}

		inventory.Coverage = append(inventory.Coverage, observation)
	}

	slices.SortFunc(inventory.Resources, func(a, b Resource) int { return strings.Compare(key(a.ObjectRef), key(b.ObjectRef)) })

	return inventory, nil
}

func validatePolicy(policy Policy) error {
	if policy.UnusedFor <= 0 || policy.UnhealthyFor <= 0 || policy.LargePVCBytes <= 0 {
		return errors.New("audit ages and requested-capacity threshold must be positive")
	}

	return nil
}

func evidenceLists() []client.ObjectList {
	lists := []struct {
		list      client.ObjectList
		api, kind string
	}{
		{&repositoriesv1alpha1.RepositoryList{}, repoAPI, "RepositoryList"},
		{&repositoriesv1alpha1.WorktreeList{}, repoAPI, "WorktreeList"},
		{&repositoriesv1alpha1.WorktreeExecList{}, repoAPI, "WorktreeExecList"},
		{&repositoriesv1alpha1.RepositoryExecList{}, repoAPI, "RepositoryExecList"},
		{&repositoriesv1alpha1.RepositorySyncList{}, repoAPI, "RepositorySyncList"},
		{&workspacesv1alpha1.WorkspaceList{}, workspaceAPI, "WorkspaceList"},
		{&workspacesv1alpha1.WorkspaceEnvironmentList{}, workspaceAPI, "WorkspaceEnvironmentList"},
		{&workspacesv1alpha1.WorkspaceExecList{}, workspaceAPI, "WorkspaceExecList"},
		{&corev1.PersistentVolumeClaimList{}, "v1", "PersistentVolumeClaimList"},
		{&corev1.PodList{}, "v1", "PodList"},
		{&corev1.EventList{}, "v1", "EventList"},
		{&batchv1.JobList{}, "batch/v1", "JobList"},
	}

	result := make([]client.ObjectList, 0, len(lists))

	for _, item := range lists {
		item.list.GetObjectKind().SetGroupVersionKind(schema.FromAPIVersionAndKind(item.api, item.kind))
		result = append(result, item.list)
	}

	return result
}

func project(object client.Object, api, kind string) Resource {
	r := Resource{ObjectRef: ObjectRef{APIVersion: api, Kind: kind, Namespace: object.GetNamespace(), Name: object.GetName(), UID: object.GetUID(), ResourceVersion: object.GetResourceVersion()}, CreatedAt: object.GetCreationTimestamp(), DeletingAt: object.GetDeletionTimestamp(), Finalizers: slices.Clone(object.GetFinalizers()), Owners: slices.Clone(object.GetOwnerReferences()), Generation: object.GetGeneration()}
	for _, owner := range r.Owners {
		r.References = append(r.References, Reference{Relation: ownerRelation, Target: ObjectRef{APIVersion: owner.APIVersion, Kind: owner.Kind, Namespace: r.Namespace, Name: owner.Name, UID: owner.UID}})
	}

	projectRC(&r, object)
	projectKubernetes(&r, object)
	slices.Sort(r.Finalizers)

	return r
}

func (r *Resource) reference(api, kind, name, relation string) {
	if name == "" {
		return
	}

	r.References = append(r.References, Reference{Target: ObjectRef{APIVersion: api, Kind: kind, Namespace: r.Namespace, Name: name}, Relation: relation})
}

func projectRC(r *Resource, object client.Object) {
	switch o := object.(type) {
	case *repositoriesv1alpha1.Worktree:
		r.Conditions, r.ObservedGeneration, r.Locked = o.Status.Conditions, o.Status.ObservedGeneration, o.Spec.Lock
		r.reference(repoAPI, repositoryKind, o.Spec.RepositoryRef.Name, "source")
		r.storage(o.Status.VolumeClaimName)
		r.reference("batch/v1", jobKind, o.Status.JobName, "bootstrap")
		r.holders(o.Status.UsedBy)
	case *repositoriesv1alpha1.Repository:
		r.Conditions, r.ObservedGeneration = o.Status.Conditions, o.Status.ObservedGeneration
		r.storage(o.Status.VolumeClaimName)

		if o.Status.Access != nil {
			r.holders(o.Status.Access.Holders)
		}
	case *workspacesv1alpha1.Workspace:
		r.Conditions, r.ObservedGeneration, r.Phase = o.Status.Conditions, o.Status.ObservedGeneration, string(o.Spec.DesiredState)
		r.Lifecycle = o.Status.Lifecycle
		// Darwin Workspaces use node-local host storage and publish no PVC.
		if o.Spec.OS != corev1.OSName("darwin") {
			r.storage(o.Status.HomeVolumeClaimName)
		}

		r.reference("v1", podKind, o.Status.RuntimePodName, runtimeRelation)

		for _, mount := range o.Spec.Mounts {
			if mount.WorktreeRef != nil {
				r.reference(repoAPI, worktreeKind, mount.WorktreeRef.Name, mountRelation)
			}

			if mount.RepositoryRef != nil {
				r.reference(repoAPI, repositoryKind, mount.RepositoryRef.Name, mountRelation)
			}
		}
	case *workspacesv1alpha1.WorkspaceEnvironment:
		r.Conditions, r.ObservedGeneration = o.Status.Conditions, o.Status.ObservedGeneration
		r.reference("v1", pvcKind, o.Status.CurrentVolumeClaimName, pvcRelation)
		r.reference("v1", pvcKind, o.Status.DraftVolumeClaimName, pvcRelation)
		r.reference("v1", podKind, o.Status.EditorPodName, runtimeRelation)
	case *workspacesv1alpha1.WorkspaceExec:
		r.Conditions, r.ObservedGeneration = o.Status.Conditions, o.Status.ObservedGeneration
		r.Phase, r.CompletedAt, r.AttachedClients = string(o.Status.Phase), o.Status.CompletedAt, o.Status.AttachedClients
		r.Terminal = o.Status.Phase.Terminal()
		r.reference(workspaceAPI, string(o.Spec.TargetRef.Kind), o.Spec.TargetRef.Name, "execution")
	case *repositoriesv1alpha1.WorktreeExec:
		r.Conditions = o.Status.Conditions
		r.reference(repoAPI, worktreeKind, o.Spec.WorktreeRef.Name, "execution")
		r.reference("batch/v1", jobKind, o.Status.JobName, "execution-job")
		projectResult(r, o.Status.CompletedAt)
	case *repositoriesv1alpha1.RepositoryExec:
		r.Conditions = o.Status.Conditions
		r.reference(repoAPI, repositoryKind, o.Spec.RepositoryRef.Name, "execution")
		r.reference("batch/v1", jobKind, o.Status.JobName, "execution-job")
		projectResult(r, o.Status.CompletedAt)
	case *repositoriesv1alpha1.RepositorySync:
		r.Conditions = o.Status.Conditions
		r.reference(repoAPI, repositoryKind, o.Spec.RepositoryRef.Name, "execution")
		r.reference("batch/v1", jobKind, o.Status.JobName, "execution-job")
		projectResult(r, o.Status.CompletedAt)
	}
}

// storage records the PVC named in status. Names are never predicted from the
// object name: an empty name means the controller has not published storage.
func (r *Resource) storage(name string) {
	r.StorageUnpublished = name == ""
	r.reference("v1", pvcKind, name, pvcRelation)
}

// holders records the published holders and references each one by UID, so
// doctor attributes a Worktree or Repository to the resources that hold it.
func (r *Resource) holders(holders []repositoriesv1alpha1.UsageReference) {
	r.Holders = slices.Clone(holders)

	for _, holder := range holders {
		api := repoAPI
		if holder.Kind == workspaceKind {
			api = workspaceAPI
		}

		r.References = append(r.References, Reference{Relation: holderRelation, Target: ObjectRef{APIVersion: api, Kind: holder.Kind, Namespace: r.Namespace, Name: holder.Name, UID: holder.UID}})
	}
}

// projectResult reads the controller-published completion time. A terminal
// record without status.completedAt stays undated, which keeps it active for
// age-based evidence.
func projectResult(r *Resource, completedAt *metav1.Time) {
	condition := meta.FindStatusCondition(r.Conditions, repositoriesv1alpha1.WorktreeExecConditionSucceeded)
	if condition == nil || (condition.Status != metav1.ConditionTrue && condition.Status != metav1.ConditionFalse) {
		return
	}

	r.Terminal = true
	r.CompletedAt = completedAt

	r.Phase = string(workspacesv1alpha1.WorkspaceExecPhaseSucceeded)

	if condition.Status == metav1.ConditionFalse {
		r.Phase = string(workspacesv1alpha1.WorkspaceExecPhaseFailed)
	}
}

func projectKubernetes(r *Resource, object client.Object) {
	switch o := object.(type) {
	case *corev1.PersistentVolumeClaim:
		r.Phase = string(o.Status.Phase)

		if q, ok := o.Spec.Resources.Requests[corev1.ResourceStorage]; ok {
			n := q.Value()
			r.RequestedBytes = &n
		}

		if q, ok := o.Status.Capacity[corev1.ResourceStorage]; ok {
			n := q.Value()
			r.CapacityBytes = &n
		}

		if o.Spec.StorageClassName != nil {
			r.StorageClass = *o.Spec.StorageClassName
		}
	case *corev1.Pod:
		r.Phase, r.Reason, r.Message = string(o.Status.Phase), o.Status.Reason, o.Status.Message
		r.Terminal = o.Status.Phase == corev1.PodSucceeded || o.Status.Phase == corev1.PodFailed
		projectVolumes(r, o.Spec.Volumes)
	case *batchv1.Job:
		for _, c := range o.Status.Conditions {
			if (c.Type == batchv1.JobComplete || c.Type == batchv1.JobFailed) && c.Status == corev1.ConditionTrue {
				r.Terminal, r.Phase, r.CompletedAt = true, string(c.Type), &c.LastTransitionTime
			}
		}

		projectVolumes(r, o.Spec.Template.Spec.Volumes)
	case *corev1.Event:
		r.Reason, r.Phase, r.Message = o.Reason, o.Type, o.Message
		r.References = append(r.References, Reference{Relation: "event", Target: ObjectRef{APIVersion: o.InvolvedObject.APIVersion, Kind: o.InvolvedObject.Kind, Namespace: o.InvolvedObject.Namespace, Name: o.InvolvedObject.Name, UID: o.InvolvedObject.UID}})
	}
}

func projectVolumes(r *Resource, volumes []corev1.Volume) {
	for _, volume := range volumes {
		if volume.PersistentVolumeClaim != nil {
			r.reference("v1", pvcKind, volume.PersistentVolumeClaim.ClaimName, mountRelation)
		}
	}
}

func key(ref ObjectRef) string {
	return ref.APIVersion + "/" + ref.Kind + "/" + ref.Namespace + "/" + ref.Name
}

func matches(ref, target ObjectRef) bool {
	return key(ref) == key(target) && (ref.UID == "" || ref.UID == target.UID)
}
