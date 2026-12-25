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
	"golang.org/x/exp/collection/set"
	batchv1 "k8s.io/api/batch/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/oneshot"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// Reasons of the Succeeded condition.
const (
	reasonRepositoryNotFound   = "RepositoryNotFound"
	reasonRepositoryNotReady   = "RepositoryNotReady"
	reasonWaitingForRepository = "WaitingForRepository"
	reasonCredentialNotFound   = "CredentialNotFound"
	reasonResultUnavailable    = "ResultUnavailable"
	reasonSyncSucceeded        = "SyncSucceeded"
)

// failureReasons are the parent StorageReady reasons that stay false until
// the Repository spec or its cluster state changes. A failed sync is not
// one: a new request may retry it.
var failureReasons = set.Of[string](
	"VolumeClaimConflict",
	"StorageClassChangeUnsupported",
	"VolumeShrinkUnsupported",
	"CredentialNotFound",
	"BootstrapFailed",
	"BootstrapJobConflict",
)

// SucceededPhase owns Succeeded: it admits the writer, runs the checkout Job once,
// and records its result on the sync.
type SucceededPhase struct {
	runnerImage string
}

// NewSucceededPhaseParams are the dependencies of SucceededPhase.
type NewSucceededPhaseParams struct {
	// RunnerImage runs the checkout.
	RunnerImage string
}

// NewSucceededPhase returns the constructor of SucceededPhase.
func NewSucceededPhase() func(params NewSucceededPhaseParams) (*SucceededPhase, error) {
	return func(params NewSucceededPhaseParams) (*SucceededPhase, error) {
		return &SucceededPhase{
			runnerImage: params.RunnerImage,
		}, nil
	}
}

// Observe reports the recorded result.
func (p *SucceededPhase) Observe(req *pass) (reconcilex.Observation, error) {
	return req.record.Observe(), nil
}

// Act reflects the Job of an accepted sync, or admits the writer and creates
// the Job. A terminal result is never rewritten.
func (p *SucceededPhase) Act(req *pass) (reconcilex.Observation, error) {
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
		req.record.Finish(nil, req.Now())
		return reconcilex.Unhealthy(oneshot.ReasonJobLost, "Sync Job disappeared before its result was recorded"), nil
	case oneshot.JobConflict:
		req.record.Finish(nil, req.Now())
		return reconcilex.Unhealthy(oneshot.ReasonJobConflict, "A Job with this request name already exists"), nil
	default:
		return p.start(req)
	}
}

// start admits the sync as the Repository's writer, records the Repository
// incarnation it syncs, marks the parent as syncing, and creates the Job.
func (p *SucceededPhase) start(req *pass) (reconcilex.Observation, error) {
	request, repository := req.Object(), req.repository

	// Bootstrap must have completed for the current spec. A failed sync stays
	// retryable with a new request even though it made StorageReady false. A
	// Repository that failed otherwise cannot become ready by waiting.
	ready := meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)
	if ready != nil && ready.Status == metav1.ConditionFalse && ready.ObservedGeneration == repository.Generation && failureReasons.Contains(ready.Reason) {
		detail := ready.Message
		if ready.Reason == "BootstrapFailed" {
			detail = repoobj.CheckoutDiagnostic(detail)
		}

		message := "Repository " + repository.Name + " failed (" + ready.Reason + ")"
		if detail != "" {
			message += ": " + detail
		}

		req.record.Finish(nil, req.Now())

		return reconcilex.Unhealthy(volumeaccess.FailedReason, "%s", message), nil
	}

	if repository.Status.ObservedGeneration != repository.Generation || ready == nil || ready.ObservedGeneration != repository.Generation ||
		(ready.Status != metav1.ConditionTrue && ready.Reason != repoobj.ReasonSyncFailed) || repository.Status.VolumeClaimName == "" {
		return reconcilex.Unknown(reasonRepositoryNotReady, "Waiting for Repository bootstrap"), nil
	}

	holder := volumeaccess.Holder(volumeaccess.KindRepositorySync, request, volumeaccess.Write)

	admission, err := oneshot.Gate(req.Pass).Acquire(req, repository, holder, false)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if admission != volumeaccess.Admitted {
		return reconcilex.Unknown(reasonWaitingForRepository, "Waiting for parent writers, mounts, or clones"), nil
	}

	credential, found, err := oneshot.ReadCredential(req.Pass, repository)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if !found {
		req.record.Finish(nil, req.Now())
		return reconcilex.Unhealthy(reasonCredentialNotFound, "Referenced Credential does not exist"), nil
	}

	job := repoobj.BuildCheckoutJob(repository, request.Name, p.runnerImage, credential)
	request.Status.RepositoryGeneration = repository.Generation
	request.Status.RepositoryUID = string(repository.UID)

	// The recorded Job name tells the Repository controller that this sync
	// resets the parent volume, so it reports SyncRunning from now on.
	err = oneshot.RecordJob(req.Pass, req.record, job.Name, "Sync Job is scheduled for creation")
	if err != nil {
		return reconcilex.Observation{}, err
	}

	err = oneshot.CreateJob(req.Pass, job)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	return reconcilex.Unknown(oneshot.ReasonJobCreated, "Sync Job was created"), nil
}

// complete records a finished Job's result on the sync. The Repository
// controller derives its own status from it and then releases the
// reservation.
func complete(req *pass, job *batchv1.Job) (reconcilex.Observation, error) {
	request := req.Object()
	status, reason, _, _ := repoobj.TerminalJobOutcome(job)

	result, found, err := oneshot.ReadCheckoutResult(req.Pass, job)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if found {
		request.Status.SubmoduleFailures = result.SubmoduleFailures
	}

	completed := job.Status.CompletionTime
	if completed == nil {
		completed = new(metav1.NewTime(req.Now()))
	}

	req.record.Finish(completed, req.Now())

	if status != metav1.ConditionTrue {
		return reconcilex.Unhealthy(reason, "%s", repoobj.CheckoutFailureMessage(job, result)), nil
	}

	request.Status.Commit = result.Commit
	if request.Status.Commit == "" {
		return reconcilex.Unhealthy(reasonResultUnavailable, "Sync completed but the resolved commit is unavailable"), nil
	}

	message := "Repository synchronization completed"
	if len(result.SubmoduleFailures) > 0 {
		message += "; " + repoobj.SubmoduleFailureMessage(result.SubmoduleFailures)
	}

	return reconcilex.Healthy(reasonSyncSucceeded, "%s", message), nil
}
