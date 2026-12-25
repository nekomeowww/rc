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
	"github.com/nekomeowww/rc/internal/k8s/podspec"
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
	inventory := Inventory{Namespace: namespace, ObservedAt: metav1.NewTime(now.UTC().Truncate(time.Second)), Complete: true, Resources: make([]Resource, 0), Coverage: make([]Observation, 0)}

	for _, list := range evidenceLists() {
		err := ctx.Err()
		if err != nil {
			return Inventory{}, fmt.Errorf("scan Inventory of namespace %s: %w", namespace, err)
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
				return Inventory{}, fmt.Errorf("each list item: %w", err)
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
	r := Resource{APIVersion: api, Kind: kind, Namespace: object.GetNamespace(), Name: object.GetName(), UID: object.GetUID(), ResourceVersion: object.GetResourceVersion(), CreatedAt: object.GetCreationTimestamp(), DeletingAt: object.GetDeletionTimestamp(), Finalizers: slices.Clone(object.GetFinalizers()), Owners: slices.Clone(object.GetOwnerReferences()), Generation: object.GetGeneration()}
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

func projectRC(res *Resource, object client.Object) {
	switch opts := object.(type) {
	case *repositoriesv1alpha1.Worktree:
		res.Conditions, res.ObservedGeneration, res.Locked = opts.Status.Conditions, opts.Status.ObservedGeneration, opts.Spec.Lock
		res.reference(repoAPI, repositoryKind, opts.Spec.RepositoryRef.Name, "source")
		res.storage(opts.Status.VolumeClaimName)
		res.reference("batch/v1", jobKind, opts.Status.JobName, "bootstrap")
		res.holders(opts.Status.UsedBy)
	case *repositoriesv1alpha1.Repository:
		res.Conditions, res.ObservedGeneration = opts.Status.Conditions, opts.Status.ObservedGeneration
		res.storage(opts.Status.VolumeClaimName)

		if opts.Status.Access != nil {
			res.holders(opts.Status.Access.Holders)
		}
	case *workspacesv1alpha1.Workspace:
		res.Conditions, res.ObservedGeneration, res.Phase = opts.Status.Conditions, opts.Status.ObservedGeneration, string(opts.Spec.DesiredState)
		res.Lifecycle = opts.Status.Lifecycle
		// Darwin and Hyper-V VM Workspaces use node-local VM storage and publish no PVC.
		if opts.Spec.OS != podspec.Darwin && !podspec.IsHyperVVMPlacement(opts.Spec.OS, opts.Spec.NodeSelector, opts.Spec.Tolerations) {
			res.storage(opts.Status.HomeVolumeClaimName)
		}

		res.reference("v1", podKind, opts.Status.PodName, runtimeRelation)

		for _, mount := range opts.Spec.Mounts {
			if mount.WorktreeRef != nil {
				res.reference(repoAPI, worktreeKind, mount.WorktreeRef.Name, mountRelation)
			}

			if mount.RepositoryRef != nil {
				res.reference(repoAPI, repositoryKind, mount.RepositoryRef.Name, mountRelation)
			}
		}
	case *workspacesv1alpha1.WorkspaceEnvironment:
		res.Conditions, res.ObservedGeneration = opts.Status.Conditions, opts.Status.ObservedGeneration
		res.reference("v1", pvcKind, opts.Status.CurrentVolumeClaimName, pvcRelation)
		res.reference("v1", pvcKind, opts.Status.DraftVolumeClaimName, pvcRelation)
		res.reference("v1", podKind, opts.Status.EditorPodName, runtimeRelation)
	case *workspacesv1alpha1.WorkspaceExec:
		res.Conditions, res.ObservedGeneration = opts.Status.Conditions, opts.Status.ObservedGeneration
		res.Phase, res.CompletedAt, res.AttachedClients = string(opts.Status.Phase), opts.Status.CompletedAt, opts.Status.AttachedClients
		res.Terminal = opts.Status.Phase.Terminal()
		res.reference(workspaceAPI, string(opts.Spec.TargetRef.Kind), opts.Spec.TargetRef.Name, "execution")
	case *repositoriesv1alpha1.WorktreeExec:
		res.Conditions = opts.Status.Conditions
		res.reference(repoAPI, worktreeKind, opts.Spec.WorktreeRef.Name, "execution")
		res.reference("batch/v1", jobKind, opts.Status.JobName, "execution-job")
		projectResult(res, opts.Status.CompletedAt)
	case *repositoriesv1alpha1.RepositoryExec:
		res.Conditions = opts.Status.Conditions
		res.reference(repoAPI, repositoryKind, opts.Spec.RepositoryRef.Name, "execution")
		res.reference("batch/v1", jobKind, opts.Status.JobName, "execution-job")
		projectResult(res, opts.Status.CompletedAt)
	case *repositoriesv1alpha1.RepositorySync:
		res.Conditions = opts.Status.Conditions
		res.reference(repoAPI, repositoryKind, opts.Spec.RepositoryRef.Name, "execution")
		res.reference("batch/v1", jobKind, opts.Status.JobName, "execution-job")
		projectResult(res, opts.Status.CompletedAt)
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

func projectKubernetes(res *Resource, object client.Object) {
	switch opts := object.(type) {
	case *corev1.PersistentVolumeClaim:
		res.Phase = string(opts.Status.Phase)

		if q, ok := opts.Spec.Resources.Requests[corev1.ResourceStorage]; ok {
			n := q.Value()
			res.RequestedBytes = &n
		}

		if q, ok := opts.Status.Capacity[corev1.ResourceStorage]; ok {
			n := q.Value()
			res.CapacityBytes = &n
		}

		if opts.Spec.StorageClassName != nil {
			res.StorageClass = *opts.Spec.StorageClassName
		}
	case *corev1.Pod:
		res.Phase, res.Reason, res.Message = string(opts.Status.Phase), opts.Status.Reason, opts.Status.Message
		res.Terminal = opts.Status.Phase == corev1.PodSucceeded || opts.Status.Phase == corev1.PodFailed
		projectVolumes(res, opts.Spec.Volumes)
	case *batchv1.Job:
		for _, c := range opts.Status.Conditions {
			if (c.Type == batchv1.JobComplete || c.Type == batchv1.JobFailed) && c.Status == corev1.ConditionTrue {
				res.Terminal, res.Phase, res.CompletedAt = true, string(c.Type), &c.LastTransitionTime
			}
		}

		projectVolumes(res, opts.Spec.Template.Spec.Volumes)
	case *corev1.Event:
		res.Reason, res.Phase, res.Message = opts.Reason, opts.Type, opts.Message
		res.References = append(res.References, Reference{Relation: "event", Target: ObjectRef{APIVersion: opts.InvolvedObject.APIVersion, Kind: opts.InvolvedObject.Kind, Namespace: opts.InvolvedObject.Namespace, Name: opts.InvolvedObject.Name, UID: opts.InvolvedObject.UID}})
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
