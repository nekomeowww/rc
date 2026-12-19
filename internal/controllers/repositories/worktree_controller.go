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

package repositories

import (
	"context"
	stderrors "errors"
	"fmt"
	"slices"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories/v1alpha1"
	repositoryaccess "github.com/nekomeowww/rc/internal/repositoryaccess"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	worktreeRequeueDelay      = 2 * time.Second
	worktreeDeletionFinalizer = worktrees.DeletionFinalizer
)

// WorktreeReconciler reconciles an independent child volume and the Git
// checkout initialized in its cloned Repository root.
type WorktreeReconciler struct {
	client.Client

	// APIReader is required. It bypasses the informer cache; SetupWithManager
	// sets it from the manager.
	APIReader   client.Reader
	Scheme      *runtime.Scheme
	RunnerImage string
}

// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=worktrees,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=worktrees/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=worktrees/finalizers,verbs=update
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositories,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=storage.k8s.io,resources=storageclasses,verbs=get
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch;create;delete
// +kubebuilder:rbac:groups=coordination.k8s.io,resources=leases,verbs=get;list;delete
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces,verbs=get;list;watch
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=worktreeexecs,verbs=get;list;watch
//
// Reconcile runs the Worktree lifecycle, then mirrors its hold set in status.
func (r *WorktreeReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	result, err := reconcilex.ResultFromError(r.reconcileWorktree(ctx, req))
	if err != nil {
		return result, err
	}

	return result, r.publishUsage(ctx, req.NamespacedName)
}

// SetupWithManager sets up the controller with the Manager.
func (r *WorktreeReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.APIReader = mgr.GetAPIReader()
	if r.RunnerImage == "" {
		return stderrors.New("worktree runner image must not be empty")
	}

	err := mgr.GetFieldIndexer().IndexField(context.Background(), &repositoriesv1alpha1.Worktree{}, worktreeRepositoryIndex, worktreeRepositoryIndexValues)
	if err != nil {
		return fmt.Errorf("index Worktrees by Repository: %w", err)
	}

	err = mgr.GetFieldIndexer().IndexField(context.Background(), &workspacesv1alpha1.Workspace{}, worktrees.WorkspaceWorktreeIndex, worktrees.WorkspaceWorktreeIndexValues)
	if err != nil {
		return fmt.Errorf("index Workspaces by mounted Worktree: %w", err)
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&repositoriesv1alpha1.Worktree{}).
		Watches(&corev1.PersistentVolumeClaim{}, handler.EnqueueRequestsFromMapFunc(r.worktreesForClaim)).
		Owns(&batchv1.Job{}).
		Watches(&workspacesv1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(r.worktreesForWorkspace)).
		Watches(&repositoriesv1alpha1.WorktreeExec{}, handler.EnqueueRequestsFromMapFunc(worktreeForExec)).
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, object client.Object) []ctrl.Request {
			pod, ok := object.(*corev1.Pod)
			if !ok {
				return nil
			}

			worktrees := new(repositoriesv1alpha1.WorktreeList)

			err := r.List(ctx, worktrees, client.InNamespace(pod.Namespace))
			if err != nil {
				return nil
			}

			requests := make([]ctrl.Request, 0)

			for index := range worktrees.Items {
				worktree := &worktrees.Items[index]

				claimName := worktree.Status.VolumeClaimName
				if claimName == "" {
					continue
				}

				if repoobj.PodUsesPersistentVolumeClaim(pod, claimName) {
					requests = append(requests, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)})
				}
			}

			return requests
		})).
		Watches(&repositoriesv1alpha1.Repository{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, object client.Object) []ctrl.Request {
			return r.worktreesForRepository(ctx, client.ObjectKeyFromObject(object))
		})).
		Named("repositories-worktree").
		Complete(r)
}

//nolint:gocyclo // reconcileWorktree is an explicit resource lifecycle state machine.
func (r *WorktreeReconciler) reconcileWorktree(ctx context.Context, req ctrl.Request) error {
	log := logf.FromContext(ctx)
	// Both creation evidence and child existence must be read outside the cache;
	// a stale pre-creation Worktree must not authorize replacing a lost child.
	worktree := new(repositoriesv1alpha1.Worktree)

	err := r.APIReader.Get(ctx, req.NamespacedName, worktree)
	if err != nil {
		return client.IgnoreNotFound(err)
	}
	// Migration and stale-holder repair run before deletion too: a holder
	// whose owner was force-deleted must not deadlock the finalizer.
	// Record an older controller's writer before deleting its Lease so
	// that it remains visible to admission throughout migration.
	legacy, holder, err := r.legacyWriterForImport(ctx, worktree)
	if err != nil {
		return err
	}

	imported := false
	if legacy != nil {
		var held bool

		imported, held, err = r.importLegacyWriter(ctx, worktree, holder)
		if err != nil {
			return err
		}
		if held {
			err = r.Delete(ctx, legacy.Lease, client.Preconditions{UID: &legacy.Lease.UID, ResourceVersion: &legacy.Lease.ResourceVersion})
			if err != nil && !errors.IsNotFound(err) && !errors.IsConflict(err) {
				return fmt.Errorf("delete imported legacy Worktree write Lease: %w", err)
			}

			if imported {
				logf.FromContext(ctx).Info("Imported legacy Worktree write Lease", "worktree", worktree.Name, "lease", legacy.Lease.Name, "holder", holder.Kind+"/"+holder.Name)
			}
		}
	}
	// A running Pod keeps a stale holder until a Pod event enqueues us.
	swept, err := r.sweepWorktreeHolders(ctx, worktree)
	if err != nil {
		return err
	} else if imported || swept {
		err := r.APIReader.Get(ctx, req.NamespacedName, worktree)
		if err != nil {
			return client.IgnoreNotFound(err)
		}
	}

	deleting := !worktree.DeletionTimestamp.IsZero()
	if deleting && !controllerutil.ContainsFinalizer(worktree, worktreeDeletionFinalizer) {
		return nil
	}

	var (
		claimName string
		claim     *corev1.PersistentVolumeClaim
	)
	if !deleting {
		_, err = reconcilex.EnsureFinalizer(ctx, r.Client, worktree, worktreeDeletionFinalizer)
		if err != nil {
			return fmt.Errorf("add Worktree deletion finalizer: %w", err)
		}
		// Resolve reads directly before creation: a cached absence must not replan a
		// child already created from an earlier source observation. An ownership
		// conflict still returns the claim so a terminating owned PVC reaches cleanup.
		claimName, claim, err = volumeclaim.Resolve(ctx, r.APIReader, worktree, volumeclaim.Worktree, 0, worktree.Status.VolumeClaimName)
		if err != nil && !volumeclaim.IsConflict(err) {
			return fmt.Errorf("get Worktree PersistentVolumeClaim: %w", err)
		}
	}

	worktreePath := repoobj.WorktreePath(worktree)
	// Handle storage deletion before Repository readiness or checkout work. The
	// parent may already be absent; that must not strand a PVC finalizer.
	if deleting || worktrees.MountsClosed(worktree) || (claim == nil && worktree.Status.VolumeClaimName != "") || (claim != nil && metav1.IsControlledBy(claim, worktree) && !claim.DeletionTimestamp.IsZero()) { //nolint:nestif // Both deletion paths must drain the same fence before releasing storage.
		// Close the same CAS fence each new writer checks. A delayed reference
		// list cannot allow new admissions after this point.
		remaining, err := (worktrees.MountAccess{Client: r.Client, Reader: r.APIReader}).Close(ctx, worktree)
		if err != nil {
			return err
		}

		wait := holderWait(remaining)
		if wait == nil {
			wait, err = r.cleanupReferenceWait(ctx, worktree)
			if err != nil {
				return err
			}
		}
		if wait == nil {
			legacy, err := worktrees.LegacyWriterOf(ctx, r.APIReader, worktree)
			if err != nil {
				return fmt.Errorf("check legacy Worktree write Lease: %w", err)
			}
			if legacy != nil {
				if !legacy.Deletion {
					log.Info("Worktree deletion is waiting for legacy writer", "worktree", worktree.Name, "holder", legacy.Name)
					wait = &cleanupWait{reason: repositoriesv1alpha1.DeletionBlockedReasonWaitingForWriter, message: fmt.Sprintf("Waiting for writer %q to release legacy write Lease %s", legacy.Name, legacy.Lease.Name)}
				} else {
					// The old deletion protocol's own Lease grants nothing once fenced.
					err = r.Delete(ctx, legacy.Lease, client.Preconditions{UID: &legacy.Lease.UID})
					if err != nil && !errors.IsNotFound(err) {
						return fmt.Errorf("delete legacy Worktree deletion Lease: %w", err)
					}
				}
			}
		}
		if wait == nil {
			// Resolve again after fencing. A child could have committed before status.
			var resolveErr error

			claimName, _, resolveErr = volumeclaim.Resolve(ctx, r.APIReader, worktree, volumeclaim.Worktree, 0, worktree.Status.VolumeClaimName)
			if resolveErr != nil && claimName == "" {
				return resolveErr
			}

			consumers, err := volumeclaim.ActivePodsUsingClaim(ctx, r.APIReader, worktree.Namespace, claimName)
			if err != nil {
				return err
			}
			if len(consumers) > 0 {
				slices.Sort(consumers)
				wait = &cleanupWait{reason: repositoriesv1alpha1.DeletionBlockedReasonWaitingForPods, message: "Waiting for Pods using the Worktree volume to stop: " + strings.Join(consumers, ", ")}
			}
		}
		if wait != nil {
			if deleting {
				err = r.setDeletionBlocked(ctx, worktree, wait)
			} else {
				err = r.setStorageDeletionStatus(ctx, worktree, "VolumeDeleting", "Storage deletion requested; waiting for mounts, writers and Pods to stop")
			}
			if err != nil {
				return err
			}

			return reconcilex.RequeueAfter(worktreeRequeueDelay)
		}

		claim = new(corev1.PersistentVolumeClaim)
		err = r.APIReader.Get(ctx, client.ObjectKey{Namespace: worktree.Namespace, Name: claimName}, claim)
		if err != nil && !errors.IsNotFound(err) {
			return fmt.Errorf("get: %w", err)
		}
		if !deleting {
			// Explicit PVC deletion permanently closes storage admission. Keep
			// the Worktree and never silently recreate its checkout.
			if err == nil {
				if !metav1.IsControlledBy(claim, worktree) || claim.DeletionTimestamp.IsZero() {
					return r.setStorageDeletionStatus(ctx, worktree, "VolumeDeletionFenced", "Storage admission is permanently closed; inspect the Worktree before replacing it")
				}

				err := r.setStorageDeletionStatus(ctx, worktree, "VolumeDeleting", "Storage deletion requested; waiting for PVC cleanup")
				if err != nil {
					return err
				}

				err = worktrees.ReleaseVolumeProtection(ctx, r.Client, claim)
				if err != nil {
					return err
				}

				return reconcilex.RequeueAfter(worktreeRequeueDelay)
			}

			err = r.releaseClone(ctx, worktree)
			if err != nil {
				return err
			}

			return r.setStorageDeletionStatus(ctx, worktree, "VolumeDeleted", "Storage was explicitly deleted; this Worktree will not recreate a checkout")
		}
		// Finish an admitted clone before releasing its source reservation.
		// Deleting a pending PVC can leave a CSI CreateVolume operation in flight.
		if err == nil && metav1.IsControlledBy(claim, worktree) {
			if claim.DeletionTimestamp.IsZero() && claim.Status.Phase != corev1.ClaimBound {
				err = r.setDeletionBlocked(ctx, worktree, &cleanupWait{
					reason:  repositoriesv1alpha1.DeletionBlockedReasonWaitingForVolume,
					message: fmt.Sprintf("Waiting for PersistentVolumeClaim %s to finish provisioning", claim.Name),
				})
				if err != nil {
					return err
				}

				return reconcilex.RequeueAfter(worktreeRequeueDelay)
			}
			// Foreground GC has already cancelled a terminating claim. It cannot bind
			// now: release our guard, then wait for PVC/provisioner cleanup instead of
			// waiting forever for ClaimBound. Keep the source reservation until absent.
			err := worktrees.ReleaseVolumeProtection(ctx, r.Client, claim)
			if err != nil {
				return err
			}

			if !claim.DeletionTimestamp.IsZero() {
				err = r.setDeletionBlocked(ctx, worktree, &cleanupWait{
					reason:  repositoriesv1alpha1.DeletionBlockedReasonWaitingForVolume,
					message: fmt.Sprintf("Waiting for PersistentVolumeClaim %s to be deleted", claim.Name),
				})
				if err != nil {
					return err
				}

				return reconcilex.RequeueAfter(worktreeRequeueDelay)
			}
		}

		// Remaining finalizers belong to others; do not leave a stale blocker.
		if meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionDeletionBlocked) != nil {
			err := r.setDeletionBlocked(ctx, worktree, nil)
			if err != nil {
				return err
			}
		}

		err = r.releaseClone(ctx, worktree)
		if err != nil {
			return err
		}

		key := client.ObjectKeyFromObject(worktree)

		err = retry.RetryOnConflict(retry.DefaultBackoff, func() error {
			current := new(repositoriesv1alpha1.Worktree)

			err := r.APIReader.Get(ctx, key, current)
			if err != nil {
				return client.IgnoreNotFound(err)
			}

			if current.UID != worktree.UID {
				return nil
			}

			before := current.DeepCopy()
			controllerutil.RemoveFinalizer(current, worktreeDeletionFinalizer)
			// Foreground GC can complete deletion after the GET; absence is success.
			return client.IgnoreNotFound(r.Patch(ctx, current, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})))
		})
		if err != nil {
			return fmt.Errorf("remove Worktree deletion finalizer: %w", err)
		}

		return nil
	}

	if volumeclaim.IsConflict(err) {
		return r.setWorktreeStatus(ctx, worktree, metav1.ConditionFalse, repositoriesv1alpha1.WorktreeReasonVolumeClaimConflict, err.Error(), worktree.Status.VolumeClaimName, worktree.Status.SourceVolumeClaimName, worktreePath)
	}

	if claim == nil { //nolint:nestif // legacy multi-step branch
		// A recorded child is durable creation evidence. Its loss must not silently
		// authorize a new clone from today's Repository under the same Worktree.
		if worktree.Status.VolumeClaimName != "" {
			err := r.releaseClone(ctx, worktree)
			if err != nil {
				return err
			}

			return r.setWorktreeStatus(ctx, worktree, metav1.ConditionFalse, repositoriesv1alpha1.WorktreeReasonVolumeClaimLost, "Previously created child PVC is missing; restore the child or recreate the Worktree explicitly", worktree.Status.VolumeClaimName, worktree.Status.SourceVolumeClaimName, worktreePath)
		}
		// Repository state is an input to creation only. An existing independent
		// child must recover even if its Repository was replaced or removed.
		repository := new(repositoriesv1alpha1.Repository)
		repositoryKey := types.NamespacedName{
			Name:      worktree.Spec.RepositoryRef.Name,
			Namespace: worktree.Namespace,
		}

		err := r.Get(ctx, repositoryKey, repository)
		if err != nil {
			if errors.IsNotFound(err) {
				return r.setWorktreeStatus(ctx, worktree, metav1.ConditionFalse, "RepositoryNotFound", "Referenced Repository does not exist", "", "", worktreePath)
			}

			return fmt.Errorf("get Repository: %w", err)
		}

		// A failed parent needs a user action. Report it instead of waiting, and
		// drop any reservation so it cannot block the RepositorySync that fixes it.
		// The Repository watch resumes creation once the parent recovers.
		if message, failed := repositoryaccess.Failure(repository); failed {
			err := r.releaseClone(ctx, worktree)
			if err != nil {
				return err
			}

			return r.setWorktreeStatus(ctx, worktree, metav1.ConditionFalse, repositoryaccess.FailedReason, message, "", repository.Status.VolumeClaimName, worktreePath)
		}

		admission, err := r.cloneGate().Acquire(ctx, repository, repoobj.CloneHolder(worktree), true)
		if err != nil {
			return err
		}

		if admission != repositoryaccess.Admitted {
			statusErr := r.setWorktreeStatus(ctx, worktree, metav1.ConditionUnknown, "RepositoryNotReady", "Repository is busy or not ready for cloning", "", repository.Status.VolumeClaimName, worktreePath)
			if statusErr != nil {
				return statusErr
			}

			return reconcilex.RequeueAfter(worktreeRequeueDelay)
		}
		// Admission stabilizes rc-managed Repository mutations. Read the actual
		// source after admission instead of using Repository intent or cache state.
		source := new(corev1.PersistentVolumeClaim)

		sourceKey := types.NamespacedName{Name: repository.Status.VolumeClaimName, Namespace: worktree.Namespace}

		err = r.APIReader.Get(ctx, sourceKey, source)
		if err != nil {
			if !errors.IsNotFound(err) {
				return fmt.Errorf("get clone source PVC: %w", err)
			}

			source = nil
		}

		plan, planErr := worktrees.PlanClone(source, repository, worktree.Spec.Storage)
		if planErr != nil {
			// No child was created: rejected planning must not retain a reservation
			// that would prevent Repository sync or expansion from making progress.
			err := r.releaseClone(ctx, worktree)
			if err != nil {
				return err
			}

			status := metav1.ConditionFalse

			var next error

			if planErr.Retryable() {
				status = metav1.ConditionUnknown
				next = reconcilex.RequeueAfter(worktreeRequeueDelay)
			}

			statusErr := r.setWorktreeStatus(ctx, worktree, status, planErr.Reason, planErr.Message, "", repository.Status.VolumeClaimName, worktreePath)
			if statusErr != nil {
				return statusErr
			}

			return next
		}

		expandable, err := allowsVolumeExpansion(ctx, r.APIReader, plan.StorageClassName)
		if err != nil {
			return err
		}

		claim = repoobj.WorktreeVolumeClaim(worktree, claimName, source.Name, plan, expandable)

		err = controllerutil.SetControllerReference(worktree, claim, r.Scheme)
		if err != nil {
			return fmt.Errorf("set Worktree owner on PersistentVolumeClaim: %w", err)
		}

		err = r.Create(ctx, claim)
		if err != nil {
			return fmt.Errorf("create Worktree PersistentVolumeClaim: %w", err)
		}

		log.Info("Created Worktree PersistentVolumeClaim", "name", claim.Name, "repository", repository.Name)
		// Creation and restart recovery publish status through the same path below.
		// The successful PVC write, not a later status write, commits clone identity.
	}

	// Existing child storage records its creation-time defaults. Do not compare
	// it to a fresh plan: parent expansion and default changes cannot alter a clone.
	// Worktree status is a repairable projection: creation may have committed
	// before status, and an older controller may have recorded the wrong source.
	// Recover only from this owned child's immutable source references.
	sourceClaimName, sourceErr := worktrees.CloneSourceName(claim)
	if sourceErr != nil {
		return r.setWorktreeStatus(ctx, worktree, metav1.ConditionFalse, "VolumeClaimSpecChanged", sourceErr.Error(), claim.Name, "", worktreePath)
	}

	err = worktrees.EnsureVolumeProtection(ctx, r.Client, claim)
	if err != nil {
		return err
	}

	if !repoobj.WorktreeClaimMatches(claim, worktree.Spec.Storage) {
		return r.setWorktreeStatus(ctx, worktree, metav1.ConditionFalse, "VolumeClaimSpecChanged", "Changing the Worktree child volume specification is not supported", claim.Name, sourceClaimName, worktreePath)
	}

	if claim.Status.Phase != corev1.ClaimBound {
		return r.setWorktreeStatus(ctx, worktree, metav1.ConditionFalse, "Provisioning", "Child volume is provisioning", claim.Name, sourceClaimName, worktreePath)
	}
	// A Bound CSI clone is an independent volume. Pending claims retain admission
	// through source capture. See https://kubernetes.io/docs/concepts/storage/volume-pvc-datasource/
	err = r.releaseClone(ctx, worktree)
	if err != nil {
		return err
	}

	if target, ok := repoobj.WorktreeClaimExpandTarget(claim); ok {
		current := claim.Spec.Resources.Requests[corev1.ResourceStorage]
		if current.Cmp(target) < 0 {
			before := claim.DeepCopy()

			claim.Spec.Resources.Requests[corev1.ResourceStorage] = target

			err := r.Patch(ctx, claim, client.MergeFrom(before))
			if err != nil {
				return fmt.Errorf("expand Worktree PersistentVolumeClaim: %w", err)
			}

			log.Info("Expanded Worktree PersistentVolumeClaim", "name", claim.Name, "from", current.String(), "to", target.String())
		}

		if message, expanding := repoobj.WorktreeClaimExpanding(claim, target); expanding {
			return r.setWorktreeStatus(ctx, worktree, metav1.ConditionFalse, "Expanding", message, claim.Name, sourceClaimName, worktreePath)
		}
	}

	err = r.setWorktreeVolumeReady(ctx, worktree, claim.Name, sourceClaimName, worktreePath)
	if err != nil {
		return err
	}

	if worktree.UID != "" {
		pods := new(corev1.PodList)

		err := r.List(ctx, pods, client.InNamespace(worktree.Namespace))
		if err != nil {
			return fmt.Errorf("list Worktree workload Pods: %w", err)
		}

		worktreeUID := string(worktree.UID)

		for index := range pods.Items {
			pod := &pods.Items[index]
			if !repoobj.PodUsesPersistentVolumeClaim(pod, claim.Name) {
				continue
			}

			currentUID := pod.Labels[repoobj.WorktreeUIDLabel]
			if currentUID == worktreeUID {
				continue
			}

			if currentUID != "" {
				log.Info("Skipped Worktree Pod with conflicting association label", "pod", pod.Name, "label", currentUID, "expected", worktreeUID)
				continue
			}

			before := pod.DeepCopy()

			if pod.Labels == nil {
				pod.Labels = make(map[string]string)
			}

			pod.Labels[repoobj.WorktreeUIDLabel] = worktreeUID

			err := r.Patch(ctx, pod, client.MergeFrom(before))
			if err != nil {
				return fmt.Errorf("label Worktree workload Pod %q: %w", pod.Name, err)
			}
		}
	}
	if ready := meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady); ready != nil &&
		ready.Status == metav1.ConditionTrue && ready.ObservedGeneration == worktree.Generation &&
		worktree.Status.ObservedGeneration == worktree.Generation {
		return nil
	}

	if worktrees.Deferred(worktree) {
		legacyJob := new(batchv1.Job)

		legacyKey := types.NamespacedName{Name: repoobj.WorktreeBootstrapJobName(worktree), Namespace: worktree.Namespace}

		err := r.Get(ctx, legacyKey, legacyJob)
		if errors.IsNotFound(err) {
			if meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady) {
				return r.setWorktreeStatus(ctx, worktree, metav1.ConditionTrue, "WorktreeReady", "Child volume and isolated Git checkout are ready", claim.Name, sourceClaimName, worktreePath)
			}

			pods := new(corev1.PodList)

			err = r.List(ctx, pods, client.InNamespace(worktree.Namespace))
			if err != nil {
				return fmt.Errorf("list Pods while observing Workspace Worktree initialization: %w", err)
			}

			status, reason, message := workspaceBootstrapOutcome(worktree, claim.Name, pods)

			return r.setWorktreeStatus(ctx, worktree, status, reason, message, claim.Name, sourceClaimName, worktreePath)
		} else if err != nil {
			return fmt.Errorf("get legacy generated Worktree bootstrap Job: %w", err)
		}
	}

	job := new(batchv1.Job)
	jobKey := types.NamespacedName{Name: repoobj.WorktreeBootstrapJobName(worktree), Namespace: worktree.Namespace}

	err = r.Get(ctx, jobKey, job)
	if errors.IsNotFound(err) {
		// A Worktree created by an older controller can have the legacy nested
		// path in status before its bootstrap Job exists. A new Job always uses
		// the cloned Repository root, so publish the matching path with it.
		worktreePath = repoobj.WorkerMountPath
		job = repoobj.BuildWorktreeBootstrapJob(worktree, claim.Name, r.RunnerImage)

		err := controllerutil.SetControllerReference(worktree, job, r.Scheme)
		if err != nil {
			return fmt.Errorf("set Worktree owner on bootstrap Job: %w", err)
		}

		err = r.Create(ctx, job)
		if err != nil {
			return fmt.Errorf("create Worktree bootstrap Job: %w", err)
		}

		return r.setWorktreeStatus(ctx, worktree, metav1.ConditionFalse, "Initializing", "Worktree bootstrap Job is running", claim.Name, sourceClaimName, worktreePath)
	}

	if err != nil {
		return fmt.Errorf("get Worktree bootstrap Job: %w", err)
	}

	if !metav1.IsControlledBy(job, worktree) {
		return r.setWorktreeStatus(ctx, worktree, metav1.ConditionFalse, "BootstrapJobConflict", "A bootstrap Job with the expected name is not owned by this Worktree", claim.Name, sourceClaimName, worktreePath)
	}

	if initializedPath := job.Annotations[repoobj.WorktreePathAnnotation]; initializedPath != "" {
		worktreePath = initializedPath
	}

	if condition := repoobj.JobCondition(job, batchv1.JobFailed); condition != nil && condition.Status == corev1.ConditionTrue {
		message := condition.Message
		if message == "" {
			message = "Worktree bootstrap Job failed"
		}

		return r.setWorktreeStatus(ctx, worktree, metav1.ConditionFalse, bootstrapFailedReason, message, claim.Name, sourceClaimName, worktreePath)
	}

	if condition := repoobj.JobCondition(job, batchv1.JobComplete); condition != nil && condition.Status == corev1.ConditionTrue {
		return r.setWorktreeStatus(ctx, worktree, metav1.ConditionTrue, "WorktreeReady", "Child volume and isolated Git checkout are ready", claim.Name, sourceClaimName, worktreePath)
	}

	return r.setWorktreeStatus(ctx, worktree, metav1.ConditionFalse, "Initializing", "Worktree bootstrap Job is running", claim.Name, sourceClaimName, worktreePath)
}

func (r *WorktreeReconciler) worktreesForWorkspace(_ context.Context, object client.Object) []ctrl.Request {
	workspace, ok := object.(*workspacesv1alpha1.Workspace)
	if !ok {
		return nil
	}

	names := make(map[string]struct{})

	for _, mount := range workspace.Spec.Mounts {
		if mount.WorktreeRef != nil {
			names[mount.WorktreeRef.Name] = struct{}{}
		}
	}

	requests := make([]ctrl.Request, 0, len(names))
	for name := range names {
		requests = append(requests, ctrl.Request{Name: name, Namespace: workspace.Namespace})
	}

	slices.SortFunc(requests, func(left, right ctrl.Request) int { return strings.Compare(left.Name, right.Name) })

	return requests
}

// worktreeForExec enqueues an exec's Worktree, so a deleted exec's holder is
// swept and a running one's legacy Lease is imported.
func worktreeForExec(_ context.Context, object client.Object) []ctrl.Request {
	exec, ok := object.(*repositoriesv1alpha1.WorktreeExec)
	if !ok || exec.Spec.WorktreeRef.Name == "" {
		return nil
	}

	return []ctrl.Request{{Namespace: exec.Namespace, Name: exec.Spec.WorktreeRef.Name}}
}

// allowsVolumeExpansion reports whether the StorageClass name sets
// allowVolumeExpansion. A missing class does not allow it.
func allowsVolumeExpansion(ctx context.Context, reader client.Reader, name string) (bool, error) {
	class := new(storagev1.StorageClass)

	err := reader.Get(ctx, client.ObjectKey{Name: name}, class)
	if err != nil {
		if errors.IsNotFound(err) {
			return false, nil
		}

		return false, fmt.Errorf("get StorageClass %s: %w", name, err)
	}

	return class.AllowVolumeExpansion != nil && *class.AllowVolumeExpansion, nil
}

func (r *WorktreeReconciler) setWorktreeVolumeReady(ctx context.Context, worktree *repositoriesv1alpha1.Worktree, claimName, sourceClaimName, path string) error {
	return reconcilex.PatchStatusOnConflict(
		ctx,
		r.Client,
		r.Status(),
		client.ObjectKeyFromObject(worktree),
		func() *repositoriesv1alpha1.Worktree { return new(repositoriesv1alpha1.Worktree) },
		func(current *repositoriesv1alpha1.Worktree) (bool, error) {
			before := current.Status.DeepCopy()
			current.Status.ObservedGeneration = current.Generation
			current.Status.SourceVolumeClaimName = sourceClaimName
			current.Status.VolumeClaimName = claimName
			current.Status.WorktreePath = path
			conditions.Set(&current.Status.Conditions, current.Generation, repositoriesv1alpha1.WorktreeConditionVolumeReady, metav1.ConditionTrue, "VolumeReady", "Child volume is bound and ready to mount")

			return current.Status.ObservedGeneration != before.ObservedGeneration ||
				current.Status.SourceVolumeClaimName != before.SourceVolumeClaimName ||
				current.Status.VolumeClaimName != before.VolumeClaimName ||
				current.Status.WorktreePath != before.WorktreePath ||
				!slices.Equal(current.Status.Conditions, before.Conditions), nil
		},
	)
}

func (r *WorktreeReconciler) setWorktreeStatus(ctx context.Context, worktree *repositoriesv1alpha1.Worktree, status metav1.ConditionStatus, reason, message, claimName, sourceClaimName, path string) error {
	return reconcilex.PatchStatusOnConflict(
		ctx,
		r.Client,
		r.Status(),
		client.ObjectKeyFromObject(worktree),
		func() *repositoriesv1alpha1.Worktree { return new(repositoriesv1alpha1.Worktree) },
		func(current *repositoriesv1alpha1.Worktree) (bool, error) {
			before := current.Status.DeepCopy()
			current.Status.ObservedGeneration = current.Generation

			current.Status.SourceVolumeClaimName = sourceClaimName

			if claimName != "" {
				current.Status.VolumeClaimName = claimName
			}

			current.Status.WorktreePath = path
			// Storage failures also withdraw VolumeReady: deferred Workspaces mount on
			// VolumeReady alone and must not mount a lost or foreign claim.
			if reason == repositoriesv1alpha1.WorktreeReasonVolumeClaimLost || reason == repositoriesv1alpha1.WorktreeReasonVolumeClaimConflict {
				conditions.Set(&current.Status.Conditions, current.Generation, repositoriesv1alpha1.WorktreeConditionVolumeReady, metav1.ConditionFalse, reason, message)
			}

			if claimName == "" || worktrees.Deferred(current) {
				current.Status.JobName = ""
			} else if current.Status.JobName == "" || status != metav1.ConditionTrue {
				current.Status.JobName = repoobj.WorktreeBootstrapJobName(current)
			}

			conditions.Set(&current.Status.Conditions, current.Generation, repositoriesv1alpha1.WorktreeConditionReady, status, reason, message)

			return current.Status.ObservedGeneration != before.ObservedGeneration ||
				current.Status.SourceVolumeClaimName != before.SourceVolumeClaimName ||
				current.Status.VolumeClaimName != before.VolumeClaimName ||
				current.Status.WorktreePath != before.WorktreePath ||
				current.Status.JobName != before.JobName ||
				!slices.Equal(current.Status.Conditions, before.Conditions), nil
		},
	)
}

// workspaceBootstrapOutcome derives readiness from Linux init containers
// or the Windows supervisor's readiness probe.
func workspaceBootstrapOutcome(worktree *repositoriesv1alpha1.Worktree, claimName string, pods *corev1.PodList) (metav1.ConditionStatus, string, string) {
	containerName := worktrees.ContainerName(worktree.Namespace, worktree.Name, worktree.UID)
	initializing := false
	failedMessage := ""
	generatedWorkspace := worktree.Labels[worktrees.GeneratedForLabel]

	for index := range pods.Items {
		pod := &pods.Items[index]
		if !repoobj.PodUsesPersistentVolumeClaim(pod, claimName) {
			continue
		}

		if generatedWorkspace != "" && pod.Spec.OS != nil && pod.Spec.OS.Name == corev1.Windows && pod.Labels["workspaces.rc.ayaka.io/workspace"] == generatedWorkspace {
			// Windows runs lifecycle initialization before starting rc-kube in
			// its main container, not in Kubernetes init containers. Its health
			// probe can succeed only after every initializer has completed.
			for _, condition := range pod.Status.Conditions {
				if condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue && pod.Status.Phase == corev1.PodRunning {
					return metav1.ConditionTrue, "WorktreeReady", "Windows Workspace initialized the isolated Git checkout"
				}
			}

			initializing = true
		}

		for _, status := range pod.Status.InitContainerStatuses {
			if status.Name != containerName {
				continue
			}

			terminated := status.State.Terminated
			if terminated == nil && status.State.Waiting != nil {
				terminated = status.LastTerminationState.Terminated
			}

			if terminated != nil {
				if terminated.ExitCode == 0 {
					return metav1.ConditionTrue, "WorktreeReady", "Workspace runtime initialized the isolated Git checkout"
				}

				failedMessage = fmt.Sprintf("Workspace bootstrap init container exited with code %d", terminated.ExitCode)

				continue
			}

			initializing = true
		}
	}

	if failedMessage != "" {
		return metav1.ConditionFalse, bootstrapFailedReason, failedMessage
	}

	if initializing {
		return metav1.ConditionFalse, "Initializing", "Workspace bootstrap init container is running"
	}

	return metav1.ConditionFalse, "WaitingForWorkspace", "Child volume is waiting for a Workspace runtime to initialize its Git branch"
}
