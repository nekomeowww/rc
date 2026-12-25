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

package repositoryctrl

import (
	"fmt"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/oneshot"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// credentialRetry is how long a Repository whose Credential is missing waits
// before it reads the Credential again.
const credentialRetry = 30 * time.Second

// Reasons of the StorageReady condition.
const (
	reasonPending                       = "Pending"
	reasonProvisioning                  = "Provisioning"
	reasonInitializing                  = "Initializing"
	reasonExpanding                     = "Expanding"
	reasonRepositoryReady               = "RepositoryReady"
	reasonVolumeClaimTerminating        = "VolumeClaimTerminating"
	reasonVolumeClaimConflict           = "VolumeClaimConflict"
	reasonStorageClassChangeUnsupported = "StorageClassChangeUnsupported"
	reasonVolumeShrinkUnsupported       = "VolumeShrinkUnsupported"
	reasonCredentialNotFound            = "CredentialNotFound"
	reasonBootstrapFailed               = "BootstrapFailed"
	reasonBootstrapJobConflict          = "BootstrapJobConflict"
)

// StoragePhase owns StorageReady: the parent volume, its bootstrap checkout,
// and the RepositorySync that resets it.
type StoragePhase struct {
	runnerImage string
}

// NewStoragePhaseParams are the dependencies of StoragePhase.
type NewStoragePhaseParams struct {
	// RunnerImage runs the bootstrap checkout.
	RunnerImage string
}

// NewStoragePhase returns the constructor of StoragePhase.
func NewStoragePhase() func(params NewStoragePhaseParams) (*StoragePhase, error) {
	return func(params NewStoragePhaseParams) (*StoragePhase, error) {
		return &StoragePhase{
			runnerImage: params.RunnerImage,
		}, nil
	}
}

// Observe reports the recorded StorageReady while it describes the
// current generation. Act re-derives it; a waiting Act keeps this.
func (p *StoragePhase) Observe(req *pass) (reconcilex.Observation, error) {
	repository := req.Object()

	recorded := meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)
	if recorded == nil || recorded.ObservedGeneration != repository.Generation {
		return reconcilex.Unknown(reasonPending, "Parent volume has not been reconciled for the current spec"), nil
	}

	switch recorded.Status {
	case metav1.ConditionTrue:
		return reconcilex.Healthy(recorded.Reason, "%s", recorded.Message), nil
	case metav1.ConditionFalse:
		return reconcilex.Unhealthy(recorded.Reason, "%s", recorded.Message), nil
	default:
		return reconcilex.Unknown(recorded.Reason, "%s", recorded.Message), nil
	}
}

// Act converges the parent volume, then bootstraps it once per
// generation. Each step that must be recorded before the next one returns,
// and the status write of this pass starts the next.
func (p *StoragePhase) Act(req *pass) (reconcilex.Observation, error) {
	repository := req.Object()

	// A RepositorySync that resets the volume decides StorageReady from the
	// moment it records its Job: an older bootstrap result must not turn a
	// running or failed sync back into StorageReady=True.
	observation, synced, err := syncStorage(req)
	if err != nil || synced {
		return observation, err
	}

	// Another consumer holds the Repository; its release changes the Lease,
	// which wakes this pass.
	if busy(req) {
		return reconcilex.Observation{}, nil
	}

	running, err := previousBootstrapRunning(req)
	if err != nil || running {
		return reconcilex.Observation{}, err
	}

	claimName, claim, err := volumeclaim.Resolve(req, req.cachedReader(), repository, volumeclaim.Repository, 0, repository.Status.VolumeClaimName)

	// Reading the resolved name through the pass also retires this
	// controller's create expectation once the cache shows the claim, so a
	// claim deleted later is not taken for one it just created.
	expected, getErr := req.Get[corev1.PersistentVolumeClaim](client.ObjectKey{Namespace: repository.Namespace, Name: claimName})
	if getErr != nil {
		return reconcilex.Observation{}, getErr
	}

	switch {
	case volumeclaim.IsTerminating(err):
		// A Repository recreated right after deletion finds the previous
		// parent volume still terminating; its deletion event starts the
		// pass that creates a new one.
		return reconcilex.Unhealthy(reasonVolumeClaimTerminating, "Waiting for the terminating PersistentVolumeClaim %s to be deleted", claimName), nil
	case volumeclaim.IsConflict(err):
		return reconcilex.Unhealthy(reasonVolumeClaimConflict, "%s", err.Error()), nil
	case err != nil:
		return reconcilex.Observation{}, fmt.Errorf("resolve parent PersistentVolumeClaim: %w", err)
	}

	if claim == nil {
		// The cache may not show a claim this controller just created.
		claim = expected
	}

	if claim == nil {
		claim = repoobj.ParentVolumeClaim(repository, claimName)

		err := req.Create(claim)
		if err != nil {
			return reconcilex.Observation{}, fmt.Errorf("create parent PersistentVolumeClaim: %w", err)
		}

		logf.FromContext(req).Info("Created parent PersistentVolumeClaim", "name", claim.Name)
		repository.Status.VolumeClaimName = claim.Name

		return reconcilex.Unhealthy(reasonProvisioning, "Parent volume is provisioning"), nil
	}

	// The access gate compares the whole recorded status with the API before
	// it admits a checkout, so a recovered claim name is recorded first.
	if repository.Status.VolumeClaimName != claim.Name {
		repository.Status.VolumeClaimName = claim.Name
		return reconcilex.Unhealthy(reasonProvisioning, "Recovered existing parent volume"), nil
	}

	if claim.Spec.StorageClassName == nil || *claim.Spec.StorageClassName != repository.Spec.Storage.StorageClassName {
		return reconcilex.Unhealthy(reasonStorageClassChangeUnsupported, "Changing storageClassName on an existing Repository is not supported"), nil
	}

	resized, observation, err := resize(req, claim)
	if err != nil || resized {
		return observation, err
	}

	if ready := meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady); ready != nil &&
		ready.Status == metav1.ConditionTrue && ready.ObservedGeneration == repository.Generation &&
		repository.Status.ObservedGeneration == repository.Generation && claim.Status.Phase == corev1.ClaimBound {
		return reconcilex.Observation{}, backfillLastUpdated(req)
	}

	return p.bootstrap(req)
}

// busy reports a reservation held by a consumer other than the bootstrap.
func busy(req *pass) bool {
	for _, holder := range req.reservations().Holders {
		if holder.Key() != req.holder.Key() {
			return true
		}
	}

	return false
}

// previousBootstrapRunning reports a bootstrap Job of an earlier generation
// that still runs: two checkouts must not write the volume at once.
func previousBootstrapRunning(req *pass) (bool, error) {
	repository := req.Object()

	jobs, err := req.List[batchv1.JobList](client.InNamespace(repository.Namespace))
	if err != nil {
		return false, err
	}

	for index := range jobs.Items {
		job := &jobs.Items[index]
		if metav1.IsControlledBy(job, repository) && job.Name != repoobj.RepositoryBootstrapJobName(repository) && !repoobj.JobFinished(job) {
			return true, nil
		}
	}

	return false, nil
}

// resize rejects a shrink and starts an expansion. It reports whether the
// size is not converged yet.
func resize(req *pass, claim *corev1.PersistentVolumeClaim) (bool, reconcilex.Observation, error) {
	current := claim.Spec.Resources.Requests[corev1.ResourceStorage]
	desired := req.Object().Spec.Storage.Size

	switch desired.Cmp(current) {
	case -1:
		return true, reconcilex.Unhealthy(reasonVolumeShrinkUnsupported, "Shrinking a Repository volume is not supported"), nil
	case 1:
		next := claim.DeepCopy()
		next.Spec.Resources.Requests[corev1.ResourceStorage] = desired

		err := req.Kube().Client().Patch(req, next, client.MergeFromWithOptions(claim, client.MergeFromWithOptimisticLock{}))
		if apierrors.IsConflict(err) {
			// The claim changed; its update event starts the next pass.
			return true, reconcilex.Observation{}, nil
		}

		if err != nil {
			return true, reconcilex.Observation{}, fmt.Errorf("expand parent PersistentVolumeClaim: %w", err)
		}

		return true, reconcilex.Unhealthy(reasonExpanding, "Parent volume is expanding"), nil
	default:
		return false, reconcilex.Observation{}, nil
	}
}

// bootstrap runs the checkout Job of this generation once and records its
// result.
func (p *StoragePhase) bootstrap(req *pass) (reconcilex.Observation, error) {
	repository := req.Object()
	key := client.ObjectKey{Namespace: repository.Namespace, Name: repoobj.RepositoryBootstrapJobName(repository)}

	job, err := req.Get[batchv1.Job](key)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if job == nil {
		return p.startBootstrap(req)
	}

	if !metav1.IsControlledBy(job, repository) {
		return reconcilex.Unhealthy(reasonBootstrapJobConflict, "A bootstrap Job with the expected name is not owned by this Repository"), nil
	}

	if repoobj.JobFinished(job) {
		// A failed Job of this generation stays failed: acquiring the
		// reservation again for the recorded failure would release it, and
		// the Lease change would start the same pass again.
		if recordedBootstrapFailure(req.persisted) {
			return reconcilex.Observation{}, nil
		}

		// The result changes the volume's readiness, so the bootstrap must
		// hold the Repository while it records it.
		admission, err := req.gate().Acquire(req, req.persisted, req.holder, false)
		if err != nil || admission != volumeaccess.Admitted {
			return reconcilex.Observation{}, err
		}
	}

	result, found, err := oneshot.ReadCheckoutResult(req.Pass, job)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if condition := repoobj.JobCondition(job, batchv1.JobFailed); condition != nil && condition.Status == corev1.ConditionTrue {
		if found {
			repoobj.SetSubmodulesReady(repository, repository.Generation, result.SubmoduleFailures)
		}

		return reconcilex.Unhealthy(reasonBootstrapFailed, "%s", repoobj.CheckoutFailureMessage(job, result)), nil
	}

	if condition := repoobj.JobCondition(job, batchv1.JobComplete); condition != nil && condition.Status == corev1.ConditionTrue {
		if found {
			repoobj.SetSubmodulesReady(repository, repository.Generation, result.SubmoduleFailures)
		}

		if job.Status.CompletionTime != nil {
			repository.Status.LastUpdatedAt = job.Status.CompletionTime.DeepCopy()
		}

		return reconcilex.Healthy(reasonRepositoryReady, "Repository Git content is ready"), nil
	}

	message := "Repository bootstrap Job is running"
	if job.Status.Failed > 0 {
		message = fmt.Sprintf("Repository bootstrap Job is retrying after %d failed attempt(s)", job.Status.Failed)
		if result.Diagnostic != "" {
			message += ": " + result.Diagnostic
		}
	}

	return reconcilex.Unhealthy(reasonInitializing, "%s", message), nil
}

// startBootstrap admits the bootstrap as the Repository's writer and
// creates its checkout Job.
func (p *StoragePhase) startBootstrap(req *pass) (reconcilex.Observation, error) {
	repository := req.Object()

	// The Credential is checked before the reservation: a missing one would
	// otherwise acquire and release the reservation on every pass.
	credential, found, err := oneshot.ReadCredential(req.Pass, repository)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if !found {
		// NOTICE: rc may only get Credentials, not watch them, so a created
		// Credential is found by retrying after credentialRetry.
		req.RequeueAt(req.Now().Add(credentialRetry))

		return reconcilex.Unhealthy(reasonCredentialNotFound, "Referenced Credential does not exist"), nil
	}

	admission, err := req.gate().Acquire(req, req.persisted, req.holder, false)
	if err != nil || admission != volumeaccess.Admitted {
		// A reservation that is not admitted yet changes the Lease when its
		// consumers stop or the cache catches up, which wakes this pass.
		return reconcilex.Observation{}, err
	}

	job := repoobj.BuildCheckoutJob(repository, repoobj.RepositoryBootstrapJobName(repository), p.runnerImage, credential)

	err = oneshot.CreateJob(req.Pass, job)
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("create Repository bootstrap Job: %w", err)
	}

	return reconcilex.Unhealthy(reasonInitializing, "Repository bootstrap Job is running"), nil
}

// recordedBootstrapFailure reports whether StorageReady records a failed
// bootstrap Job of the current generation.
func recordedBootstrapFailure(repository *repositoriesv1alpha1.Repository) bool {
	condition := meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)

	return condition != nil && condition.Status == metav1.ConditionFalse && condition.Reason == reasonBootstrapFailed &&
		condition.ObservedGeneration == repository.Generation
}

// backfillLastUpdated records the completion time of a bootstrap that was
// ready before status.lastUpdatedAt existed.
func backfillLastUpdated(req *pass) error {
	repository := req.Object()
	if repository.Status.LastUpdatedAt != nil {
		return nil
	}

	job, err := req.Get[batchv1.Job](client.ObjectKey{Namespace: repository.Namespace, Name: repoobj.RepositoryBootstrapJobName(repository)})
	if err != nil || job == nil || job.Status.CompletionTime == nil {
		return err
	}

	if condition := repoobj.JobCondition(job, batchv1.JobComplete); condition != nil && condition.Status == corev1.ConditionTrue {
		repository.Status.LastUpdatedAt = job.Status.CompletionTime.DeepCopy()
	}

	return nil
}
