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

package worktreectrl

import (
	"fmt"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/metrics"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// Reasons of the VolumeReady condition. A storage failure also withdraws
// Ready through it: deferred Workspaces mount on VolumeReady alone and must
// not mount a lost or foreign claim.
const (
	reasonPending              = "Pending"
	reasonVolumeReady          = "VolumeReady"
	reasonProvisioning         = "Provisioning"
	reasonExpanding            = "Expanding"
	reasonRepositoryNotReady   = "RepositoryNotReady"
	reasonVolumeDeleting       = "VolumeDeleting"
	reasonVolumeDeletionFenced = "VolumeDeletionFenced"
)

// VolumePhase owns VolumeReady: the child volume, cloned once from the
// Repository.
type VolumePhase struct {
	metrics *metrics.RepositoryMetrics
}

// NewVolumePhaseParams are the dependencies of VolumePhase.
type NewVolumePhaseParams struct {
	Metrics *metrics.RepositoryMetrics
}

// NewVolumePhase returns the constructor of VolumePhase.
func NewVolumePhase() func(NewVolumePhaseParams) (*VolumePhase, error) {
	return func(params NewVolumePhaseParams) (*VolumePhase, error) {
		return &VolumePhase{metrics: params.Metrics}, nil
	}
}

// Observe reports the recorded VolumeReady. Act re-derives it; an Act
// that waits for an event keeps this.
func (p *VolumePhase) Observe(req *pass) (reconcilex.Observation, error) {
	return recorded(req.Object(), repositoriesv1alpha1.WorktreeConditionVolumeReady, reconcilex.TrueIsHealthy), nil
}

// recorded returns the condition recorded on worktree as an observation,
// read with polarity, or Unknown when worktree has not recorded it.
func recorded(worktree *repositoriesv1alpha1.Worktree, conditionType string, polarity reconcilex.Polarity) reconcilex.Observation {
	observation, ok := reconcilex.NewObservationFromCondition(meta.FindStatusCondition(worktree.Status.Conditions, conditionType), polarity)
	if !ok {
		return reconcilex.Unknown(reasonPending, "Condition %s has not been reconciled", conditionType)
	}

	return observation
}

// Act converges the child volume: it clones the Repository once,
// then protects, and expands the clone. A Worktree whose storage was deleted
// never clones again.
func (p *VolumePhase) Act(req *pass) (reconcilex.Observation, error) {
	worktree := req.Object()

	claimName, claim, err := volumeclaim.Resolve(req, req.cachedReader(), worktree, volumeclaim.Worktree, 0, worktree.Status.VolumeClaimName)

	// Reading the resolved name through the pass also retires this
	// controller's create expectation once the cache shows the claim, so a
	// claim deleted later is not taken for one it just created.
	expected, getErr := req.Get[corev1.PersistentVolumeClaim](client.ObjectKey{Namespace: worktree.Namespace, Name: claimName})
	if getErr != nil {
		return reconcilex.Observation{}, getErr
	}

	if claim == nil && err == nil {
		// The cache may not show a claim this controller just created.
		claim = expected
	}

	if recloneRetry, ok := pendingReclone(req); ok && !claimMatchesBootstrapRetry(claim, worktree, recloneRetry.Raw) {
		return reconcileReclone(req, claimName, claim)
	}

	// The storage is deleting or gone once the fence is closed, once a
	// recorded child is missing, or once the owned child is terminating.
	// Its loss must not silently authorize a new clone from today's
	// Repository under the same Worktree.
	if worktreeobj.MountsClosed(worktree) ||
		(claim == nil && err == nil && worktree.Status.VolumeClaimName != "") ||
		(claim != nil && metav1.IsControlledBy(claim, worktree) && !claim.DeletionTimestamp.IsZero()) {
		return reconcileStorageDeletion(req, claimName)
	}

	if volumeclaim.IsConflict(err) {
		return reconcilex.Unhealthy(repositoriesv1alpha1.WorktreeReasonVolumeClaimConflict, "%s", err.Error()), nil
	}

	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("resolve Worktree PersistentVolumeClaim: %w", err)
	}

	if claim == nil {
		return createClone(req, claimName, false)
	}

	// Existing child storage records its creation-time defaults; parent
	// expansion and default changes cannot alter a clone. Status is a
	// repairable projection of this owned child's immutable source.
	sourceClaimName, sourceErr := worktreeobj.CloneSourceName(claim)
	if sourceErr != nil {
		recordVolume(worktree, claim.Name, "")
		return reconcilex.Unhealthy(repositoriesv1alpha1.WorktreeReasonVolumeClaimSpecChanged, "%s", sourceErr.Error()), nil
	}

	recordVolume(worktree, claim.Name, sourceClaimName)

	err = worktreeobj.EnsureVolumeProtection(req, req.Kube().Client(), claim)
	if apierrors.IsConflict(err) {
		// The claim changed; its update event starts the next pass.
		return reconcilex.Observation{}, nil
	}

	if err != nil {
		return reconcilex.Observation{}, err
	}

	if !repoobj.WorktreeClaimMatches(claim, worktree.Spec.Storage) {
		return reconcilex.Unhealthy(repositoriesv1alpha1.WorktreeReasonVolumeClaimSpecChanged, "Changing the Worktree child volume specification is not supported"), nil
	}

	if claim.Status.Phase != corev1.ClaimBound {
		return reconcilex.Unhealthy(reasonProvisioning, "Child volume is provisioning"), nil
	}

	// A Bound CSI clone is an independent volume. Pending claims retain
	// admission through source capture.
	// See https://kubernetes.io/docs/concepts/storage/volume-pvc-datasource/
	err = releaseClone(req.Pass)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	expanding, observation, err := expand(req, claim)
	if err != nil || expanding {
		return observation, err
	}

	req.claim = claim

	if !meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionVolumeReady) && !claim.CreationTimestamp.IsZero() {
		p.metrics.RecordWorktreeCloneDuration(req, metrics.WorktreeOutcomeSuccess, req.Now().Sub(claim.CreationTimestamp.Time))
	}

	return reconcilex.Healthy(reasonVolumeReady, "Child volume is bound and ready to mount"), nil
}

// recordVolume records the child volume and its source in status. The
// checkout path stays as recorded: a checkout started by an older
// controller may use the legacy nested path.
func recordVolume(worktree *repositoriesv1alpha1.Worktree, claimName, sourceClaimName string) {
	worktree.Status.VolumeClaimName = claimName
	worktree.Status.SourceVolumeClaimName = sourceClaimName
	worktree.Status.WorktreePath = repoobj.WorktreePath(worktree)
}

// expand grows a bound clone to the size recorded at creation. It reports
// whether the expansion is still in progress.
func expand(req *pass, claim *corev1.PersistentVolumeClaim) (bool, reconcilex.Observation, error) {
	target, ok := repoobj.WorktreeClaimExpandTarget(claim)
	if !ok {
		return false, reconcilex.Observation{}, nil
	}

	current := claim.Spec.Resources.Requests[corev1.ResourceStorage]
	if current.Cmp(target) < 0 {
		next := claim.DeepCopy()
		next.Spec.Resources.Requests[corev1.ResourceStorage] = target

		err := req.Kube().Client().Patch(req, next, client.MergeFromWithOptions(claim, client.MergeFromWithOptimisticLock{}))
		if apierrors.IsConflict(err) {
			// The claim changed; its update event starts the next pass.
			return true, reconcilex.Observation{}, nil
		}

		if err != nil {
			return true, reconcilex.Observation{}, fmt.Errorf("expand Worktree PersistentVolumeClaim: %w", err)
		}

		logf.FromContext(req).Info("Expanded Worktree PersistentVolumeClaim", "name", claim.Name, "from", current.String(), "to", target.String())

		claim = next
	}

	if message, expanding := repoobj.WorktreeClaimExpanding(claim, target); expanding {
		return true, reconcilex.Unhealthy(reasonExpanding, "%s", message), nil
	}

	return false, reconcilex.Observation{}, nil
}

// planFailure reports a clone that cannot be planned. A retryable failure
// waits for the source volume's events.
func planFailure(planErr *worktreeobj.PlanError) reconcilex.Observation {
	if planErr.Retryable() {
		return reconcilex.Unknown(planErr.Reason, "%s", planErr.Message)
	}

	return reconcilex.Unhealthy(planErr.Reason, "%s", planErr.Message)
}

// createClone admits the clone against the Repository, plans the child
// volume from the actual source volume, and creates it. Repository state is
// an input to creation only: an existing child recovers even when its
// Repository was replaced or removed.
func createClone(req *pass, claimName string, allowReplace bool) (reconcilex.Observation, error) {
	worktree := req.Object()
	worktree.Status.WorktreePath = repoobj.WorktreePath(worktree)

	repository, err := req.Get[repositoriesv1alpha1.Repository](client.ObjectKey{Namespace: worktree.Namespace, Name: worktree.Spec.RepositoryRef.Name})
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if repository == nil {
		worktree.Status.SourceVolumeClaimName = ""
		return reconcilex.Unhealthy(repositoriesv1alpha1.WorktreeReasonRepositoryNotFound, "Referenced Repository does not exist"), nil
	}

	worktree.Status.SourceVolumeClaimName = repository.Status.VolumeClaimName

	// A failed parent needs a user action. Report it instead of waiting, and
	// drop any reservation so it cannot block the RepositorySync that fixes
	// it. The Repository watch resumes creation once the parent recovers.
	if message, failed := volumeaccess.Failure(repository); failed {
		err := releaseClone(req.Pass)
		if err != nil {
			return reconcilex.Observation{}, err
		}

		return reconcilex.Unhealthy(volumeaccess.FailedReason, "%s", message), nil
	}

	// A clone the cached source already rejects is reported without the
	// reservation: acquiring and releasing it for an unchanged spec would
	// change the Lease, and that change would start the same pass again. A
	// change of the source, the Repository, or the Worktree wakes this pass.
	cachedSource, err := req.Get[corev1.PersistentVolumeClaim](client.ObjectKey{Namespace: worktree.Namespace, Name: repository.Status.VolumeClaimName})
	if err != nil {
		return reconcilex.Observation{}, err
	}

	_, cachedPlanErr := worktreeobj.PlanClone(cachedSource, repository, worktree.Spec.Storage)
	if cachedPlanErr != nil {
		err := releaseClone(req.Pass)
		if err != nil {
			return reconcilex.Observation{}, err
		}

		return planFailure(cachedPlanErr), nil
	}

	holder := repoobj.CloneHolder(worktree)
	gate := cloneGate(req.Pass)

	admission, err := gate.Acquire(req, repository, holder, true)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if admission != volumeaccess.Admitted {
		// The Repository or its access Lease changes when the parent is
		// ready and free, which wakes this pass.
		return reconcilex.Unknown(reasonRepositoryNotReady, "Repository is busy or not ready for cloning"), nil
	}

	// NOTICE: admission stabilizes rc-managed Repository mutations, and the
	// clone copies whatever the source holds now, so the actual source is
	// read outside the cache, after admission.
	source, err := req.GetLive[corev1.PersistentVolumeClaim](client.ObjectKey{Namespace: worktree.Namespace, Name: repository.Status.VolumeClaimName})
	if err != nil {
		return reconcilex.Observation{}, err
	}

	plan, planErr := worktreeobj.PlanClone(source, repository, worktree.Spec.Storage)
	if planErr != nil {
		// No child was created: a rejected plan must not keep a reservation
		// that would stop a Repository sync or expansion. The reservation
		// was taken in this pass, so the cache may not show it yet.
		err := gate.Release(req, repository, holder.Key())
		if err != nil {
			return reconcilex.Observation{}, fmt.Errorf("release Worktree clone reservation: %w", err)
		}

		return planFailure(planErr), nil
	}

	expandable, err := allowsVolumeExpansion(req.Pass, plan.StorageClassName)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	// NOTICE: a recorded child is the only evidence that this Worktree
	// already cloned. A cached Worktree from before an earlier creation must
	// not create a second clone after the first one was lost, so the record
	// and the child's absence are confirmed outside the cache.
	live, err := req.GetLive[repositoriesv1alpha1.Worktree](client.ObjectKeyFromObject(worktree))
	if err != nil || live == nil || live.UID != worktree.UID {
		// A newer Worktree wakes the next pass.
		return reconcilex.Observation{}, err
	}

	if !allowReplace && live.Status.VolumeClaimName != "" {
		return reconcilex.Observation{}, nil
	}

	if allowReplace && (checkedOut(live) || worktreeobj.MountsClosed(live)) {
		return reconcilex.Observation{}, nil
	}

	existing, err := req.GetLive[corev1.PersistentVolumeClaim](client.ObjectKey{Namespace: worktree.Namespace, Name: claimName})
	if err != nil || existing != nil {
		// The claim's create event wakes the next pass.
		return reconcilex.Observation{}, err
	}

	claim := repoobj.WorktreeVolumeClaim(worktree, claimName, source.Name, plan, expandable)

	err = req.Create(claim)
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("create Worktree PersistentVolumeClaim: %w", err)
	}

	logf.FromContext(req).Info("Created Worktree PersistentVolumeClaim", "name", claim.Name, "repository", repository.Name)

	// The created claim, not this status write, commits the clone identity:
	// a lost status write is recovered from the claim's source reference.
	recordVolume(worktree, claim.Name, source.Name)

	return reconcilex.Unhealthy(reasonProvisioning, "Child volume is provisioning"), nil
}

func pendingReclone(req *pass) (worktreeobj.BootstrapRetry, bool) {
	worktree := req.Object()
	if checkedOut(worktree) || worktreeobj.MountsClosed(worktree) {
		return worktreeobj.BootstrapRetry{}, false
	}

	retry, ok := worktreeobj.PendingBootstrapRetry(worktree)
	if !ok || !retry.Reclone {
		return worktreeobj.BootstrapRetry{}, false
	}

	return retry, true
}

func claimMatchesBootstrapRetry(claim *corev1.PersistentVolumeClaim, worktree *repositoriesv1alpha1.Worktree, raw string) bool {
	return claim != nil && metav1.IsControlledBy(claim, worktree) && claim.Annotations[worktreeobj.BootstrapRetryAnnotation] == raw
}

// reconcileReclone safely replaces an unused child PVC that never completed
// checkout after an explicit reclone bootstrap retry request, without closing
// the Worktree admission fence.
func reconcileReclone(req *pass, claimName string, claim *corev1.PersistentVolumeClaim) (reconcilex.Observation, error) {
	worktree := req.Object()

	job, err := req.Get[batchv1.Job](client.ObjectKey{Namespace: worktree.Namespace, Name: repoobj.WorktreeBootstrapJobName(worktree)})
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if job != nil && metav1.IsControlledBy(job, worktree) {
		if !jobFailed(job) && job.DeletionTimestamp.IsZero() {
			return reconcilex.Unhealthy(reasonProvisioning, "Waiting for active bootstrap Job to finish before recloning child volume"), nil
		}

		if job.DeletionTimestamp.IsZero() {
			err := req.Kube().Client().Delete(req, job, client.PropagationPolicy(metav1.DeletePropagationBackground))
			if err != nil && !apierrors.IsNotFound(err) {
				return reconcilex.Observation{}, fmt.Errorf("delete failed bootstrap Job before reclone: %w", err)
			}
		}

		return reconcilex.Unhealthy(reasonProvisioning, "Deleting failed bootstrap Job before recloning child volume"), nil
	}

	// NOTICE: replacing a child PVC is irreversible, so confirm outside the
	// cache that the Worktree has never checked out, is not fenced, and has
	// no active holders.
	live, err := req.GetLive[repositoriesv1alpha1.Worktree](client.ObjectKeyFromObject(worktree))
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if live == nil || live.UID != worktree.UID || checkedOut(live) || worktreeobj.MountsClosed(live) {
		return reconcilex.Observation{}, nil
	}

	state, err := worktreeobj.Decode(live)
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("decode Worktree holders before reclone: %w", err)
	}

	if len(state.Holders) > 0 {
		return reconcilex.Unhealthy(reasonProvisioning, "Waiting for Worktree holders to release before recloning"), nil
	}

	if claim != nil {
		return deleteClaimForReclone(req, claim)
	}

	// NOTICE: confirm the old PVC is gone outside the cache before creating
	// the replacement clone under the same deterministic claim name.
	liveClaim, err := req.GetLive[corev1.PersistentVolumeClaim](client.ObjectKey{Namespace: worktree.Namespace, Name: claimName})
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if liveClaim != nil {
		return reconcilex.Unhealthy(reasonProvisioning, "Waiting for old child volume removal to propagate"), nil
	}

	return createClone(req, claimName, true)
}

func deleteClaimForReclone(req *pass, claim *corev1.PersistentVolumeClaim) (reconcilex.Observation, error) {
	worktree := req.Object()
	if !metav1.IsControlledBy(claim, worktree) {
		return reconcilex.Unhealthy(repositoriesv1alpha1.WorktreeReasonVolumeClaimConflict, "A PersistentVolumeClaim with the expected name is not owned by this Worktree"), nil
	}

	// NOTICE: releasing the volume guard lets Kubernetes delete the old child
	// PVC, so confirm outside the cache that no Pod or VolumeAttachment still
	// uses it.
	wait, err := podsWait(req.Pass, req.Kube().LiveReader(), claim.Name)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	attached, err := volumeclaim.ClaimHasVolumeAttachment(req, req.Kube().LiveReader(), claim)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if wait != nil || attached {
		return reconcilex.Unhealthy(reasonProvisioning, "Waiting for Pods and volume attachment to detach before recloning child volume"), nil
	}

	if claim.DeletionTimestamp.IsZero() {
		err := req.Kube().Client().Delete(req, claim, client.Preconditions{UID: &claim.UID})
		if err != nil && !apierrors.IsNotFound(err) {
			return reconcilex.Observation{}, fmt.Errorf("delete Worktree child PersistentVolumeClaim for reclone: %w", err)
		}

		fresh := new(corev1.PersistentVolumeClaim)

		getErr := req.Kube().Client().Get(req, client.ObjectKeyFromObject(claim), fresh)
		if apierrors.IsNotFound(getErr) {
			return reconcilex.Unhealthy(reasonProvisioning, "Replacing child volume for bootstrap retry"), nil
		}

		if getErr != nil {
			return reconcilex.Observation{}, fmt.Errorf("get deleting Worktree PersistentVolumeClaim for reclone: %w", getErr)
		}

		claim = fresh
	}

	err = worktreeobj.ReleaseVolumeProtection(req, req.Kube().Client(), claim)
	if err != nil && !apierrors.IsConflict(err) && !apierrors.IsNotFound(err) {
		return reconcilex.Observation{}, err
	}

	return reconcilex.Unhealthy(reasonProvisioning, "Replacing child volume for bootstrap retry"), nil
}
