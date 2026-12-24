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

package repositorysyncctrl

import (
	"fmt"

	batchv1 "k8s.io/api/batch/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/oneshot"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/internal/repositoryaccess"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// Reasons of the Succeeded condition and of the parent's StorageReady.
const (
	reasonRepositoryNotFound   = "RepositoryNotFound"
	reasonRepositoryNotReady   = "RepositoryNotReady"
	reasonWaitingForRepository = "WaitingForRepository"
	reasonCredentialNotFound   = "CredentialNotFound"
	reasonResultUnavailable    = "ResultUnavailable"
	reasonSyncSucceeded        = "SyncSucceeded"

	// ReasonSyncRunning and ReasonSyncFailed are the parent's StorageReady
	// reasons while this sync owns it. The Repository controller leaves them
	// alone.
	ReasonSyncRunning = "SyncRunning"
	ReasonSyncFailed  = "SyncFailed"
	reasonParentReady = "RepositoryReady"
)

// failureReasons are the parent StorageReady reasons that stay false until
// the Repository spec or its cluster state changes. A failed sync is not
// one: a new request may retry it.
var failureReasons = map[string]bool{
	"VolumeClaimConflict":           true,
	"StorageClassChangeUnsupported": true,
	"VolumeShrinkUnsupported":       true,
	"CredentialNotFound":            true,
	"BootstrapFailed":               true,
	"BootstrapJobConflict":          true,
}

func observeSucceeded(req *pass) (reconcilex.Observation, error) {
	return req.record.Observe(), nil
}

// run reflects the Job of an accepted sync, or admits the writer and creates
// the Job. A terminal result is never rewritten.
func run(req *pass) (reconcilex.Observation, error) {
	if req.record.Terminal() != nil {
		req.record.Backfill()
		return reconcilex.Observation{}, nil
	}

	if req.repository == nil {
		// NOTICE: a missing Repository fails the sync for good, so a cache
		// that has not seen a new Repository yet must not cause it.
		live, err := req.GetLive[repositoriesv1alpha1.Repository](client.ObjectKey{Namespace: req.Object().Namespace, Name: req.Object().Spec.RepositoryRef.Name})
		if err != nil {
			return reconcilex.Observation{}, err
		}

		req.repository = live
	}

	if req.repository == nil {
		req.record.Finish(nil, req.Now())
		return reconcilex.Unhealthy(reasonRepositoryNotFound, "Referenced Repository does not exist"), nil
	}

	job, state, err := oneshot.FindJob(req.Pass, req.Object().Status.JobName)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	switch state {
	case oneshot.JobPresent:
		if !repoobj.JobFinished(job) {
			return reconcilex.Observation{}, nil
		}

		return complete(req, job)
	case oneshot.JobLost:
		const message = "Sync Job disappeared before its result was recorded"

		err := markParent(req, func(repository *repositoriesv1alpha1.Repository, generation int64) bool {
			return repoobj.SetStorageReady(repository, generation, metav1.ConditionFalse, ReasonSyncFailed, message, "", nil)
		})
		if err != nil {
			return reconcilex.Observation{}, err
		}

		req.record.Finish(nil, req.Now())

		return reconcilex.Unhealthy(oneshot.ReasonJobLost, message), nil
	case oneshot.JobConflict:
		req.record.Finish(nil, req.Now())
		return reconcilex.Unhealthy(oneshot.ReasonJobConflict, "A Job with this request name already exists"), nil
	default:
		return start(req)
	}
}

// start admits the sync as the Repository's writer, records the Repository
// incarnation it syncs, marks the parent as syncing, and creates the Job.
func start(req *pass) (reconcilex.Observation, error) {
	request, repository := req.Object(), req.repository

	// Bootstrap must have completed for the current spec. A failed sync stays
	// retryable with a new request even though it made StorageReady false. A
	// Repository that failed otherwise cannot become ready by waiting.
	ready := meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)
	if ready != nil && ready.Status == metav1.ConditionFalse && ready.ObservedGeneration == repository.Generation && failureReasons[ready.Reason] {
		detail := ready.Message
		if ready.Reason == "BootstrapFailed" {
			detail = repoobj.CheckoutDiagnostic(detail)
		}

		message := fmt.Sprintf("Repository %s failed (%s)", repository.Name, ready.Reason)
		if detail != "" {
			message += ": " + detail
		}

		req.record.Finish(nil, req.Now())

		return reconcilex.Unhealthy(repositoryaccess.FailedReason, "%s", message), nil
	}

	if repository.Status.ObservedGeneration != repository.Generation || ready == nil || ready.ObservedGeneration != repository.Generation ||
		(ready.Status != metav1.ConditionTrue && ready.Reason != ReasonSyncFailed) || repository.Status.VolumeClaimName == "" {
		return reconcilex.Unknown(reasonRepositoryNotReady, "Waiting for Repository bootstrap"), nil
	}

	holder := repositoryaccess.Holder(repositoryaccess.KindRepositorySync, request, repositoryaccess.Write)

	admission, err := oneshot.Gate(req.Pass).Acquire(req, repository, holder, false)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if admission != repositoryaccess.Admitted {
		return reconcilex.Unknown(reasonWaitingForRepository, "Waiting for parent writers, mounts, or clones"), nil
	}

	credential, found, err := oneshot.Credential(req.Pass, repository)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if !found {
		req.record.Finish(nil, req.Now())
		return reconcilex.Unhealthy(reasonCredentialNotFound, "Referenced Credential does not exist"), nil
	}

	job := repoobj.BuildCheckoutJob(repository, request.Name, req.runnerImage, credential)
	request.Status.RepositoryGeneration = repository.Generation
	request.Status.RepositoryUID = string(repository.UID)

	err = oneshot.RecordJob(req.Pass, req.record, job.Name, "Sync Job is scheduled for creation")
	if err != nil {
		return reconcilex.Observation{}, err
	}

	err = markParent(req, func(repository *repositoriesv1alpha1.Repository, generation int64) bool {
		return repoobj.SetStorageReady(repository, generation, metav1.ConditionFalse, ReasonSyncRunning, "Repository synchronization is running", "", nil)
	})
	if err != nil {
		return reconcilex.Observation{}, err
	}

	err = oneshot.CreateJob(req.Pass, job)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	return reconcilex.Unknown(oneshot.ReasonJobCreated, "Sync Job was created"), nil
}

// complete records a finished Job's result on the parent first, then on the
// sync. The reservation is released only after both, by retire.
func complete(req *pass, job *batchv1.Job) (reconcilex.Observation, error) {
	request := req.Object()
	status, reason, message, _ := repoobj.TerminalJobOutcome(job)

	result, found, err := oneshot.CheckoutResult(req.Pass, job)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if status != metav1.ConditionTrue {
		message = repoobj.CheckoutFailureMessage(job, result)
	}

	if status == metav1.ConditionTrue {
		request.Status.Commit = result.Commit
		if request.Status.Commit == "" {
			status = metav1.ConditionFalse
			reason = reasonResultUnavailable
			message = "Sync completed but the resolved commit is unavailable"
		}
	}

	parentReason := ReasonSyncFailed
	if status == metav1.ConditionTrue {
		parentReason = reasonParentReady
		reason = reasonSyncSucceeded
		message = "Repository synchronization completed"
	}

	completed := job.Status.CompletionTime
	if completed == nil {
		completed = new(metav1.NewTime(req.Now()))
	}

	parentMessage := message

	err = markParent(req, func(repository *repositoriesv1alpha1.Repository, generation int64) bool {
		updatedAt := completed
		if status != metav1.ConditionTrue {
			updatedAt = nil
		}

		changed := repoobj.SetStorageReady(repository, generation, status, parentReason, parentMessage, "", updatedAt)
		if found && repoobj.SetSubmodulesReady(repository, generation, result.SubmoduleFailures) {
			changed = true
		}

		return changed
	})
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if status == metav1.ConditionTrue && len(result.SubmoduleFailures) > 0 {
		message += "; " + repoobj.SubmoduleFailureMessage(result.SubmoduleFailures)
	}

	req.record.Finish(completed, req.Now())

	if status == metav1.ConditionTrue {
		return reconcilex.Healthy(reason, "%s", message), nil
	}

	return reconcilex.Unhealthy(reason, "%s", message), nil
}
