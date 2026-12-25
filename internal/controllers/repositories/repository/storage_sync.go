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
	batchv1 "k8s.io/api/batch/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// syncOutcome is what a RepositorySync that resets the parent volume makes of
// the Repository status. The Repository controller derives it from the
// sync's own status: the sync never writes the Repository.
type syncOutcome struct {
	status  metav1.ConditionStatus
	reason  repositoriesv1alpha1.RepositoryStorageReason
	message string
	// lastUpdatedAt is the completion of a successful sync, or nil.
	lastUpdatedAt *metav1.Time
	// submodules reports whether the sync result decides SubmodulesReady.
	submodules        bool
	submoduleFailures []string
	// ended reports that the sync no longer writes the volume, so its
	// reservation may go once the outcome is recorded.
	ended bool
}

// heldSync returns the RepositorySync that holds the Repository in the
// cached access Lease, with its holder, or nil. A holder whose sync is gone
// is left to the holder sweep.
func heldSync(req *pass) (*repositoriesv1alpha1.RepositorySync, holdset.Holder, error) {
	for _, holder := range req.reservations().Holders {
		if holder.Kind != volumeaccess.KindRepositorySync {
			continue
		}

		sync, err := req.Get[repositoriesv1alpha1.RepositorySync](client.ObjectKey{Namespace: req.Object().Namespace, Name: holder.Name})
		if err != nil || sync == nil || sync.UID != holder.UID {
			return nil, holdset.Holder{}, err
		}

		return sync, holder, nil
	}

	return nil, holdset.Holder{}, nil
}

// outcomeOf derives the outcome of sync for repository. It reports false for
// a sync that has not recorded its Job, or that started against another
// Repository incarnation or generation: such a sync does not decide the
// status of the current spec.
func outcomeOf(repository *repositoriesv1alpha1.Repository, sync *repositoriesv1alpha1.RepositorySync) (syncOutcome, bool) {
	if sync.Status.JobName == "" || sync.Status.RepositoryUID != string(repository.UID) || sync.Status.RepositoryGeneration != repository.Generation {
		return syncOutcome{}, false
	}

	succeeded := meta.FindStatusCondition(sync.Status.Conditions, repositoriesv1alpha1.RepositorySyncConditionSucceeded)

	switch {
	case succeeded != nil && succeeded.Status == metav1.ConditionTrue:
		return syncOutcome{
			status:            metav1.ConditionTrue,
			reason:            repositoriesv1alpha1.RepositoryStorageReasonRepositoryReady,
			message:           "Repository synchronization completed",
			lastUpdatedAt:     sync.Status.CompletedAt,
			submodules:        true,
			submoduleFailures: sync.Status.SubmoduleFailures,
			ended:             true,
		}, true
	case succeeded != nil && succeeded.Status == metav1.ConditionFalse:
		return syncOutcome{
			status:            metav1.ConditionFalse,
			reason:            repositoriesv1alpha1.RepositoryStorageReasonSyncFailed,
			message:           succeeded.Message,
			submodules:        len(sync.Status.SubmoduleFailures) > 0,
			submoduleFailures: sync.Status.SubmoduleFailures,
			ended:             true,
		}, true
	case !sync.DeletionTimestamp.IsZero():
		// The deleted sync stops its Job; the release waits for its Pods.
		return syncOutcome{status: metav1.ConditionFalse, reason: repositoriesv1alpha1.RepositoryStorageReasonSyncFailed, message: "Sync request was deleted", ended: true}, true
	default:
		return syncOutcome{status: metav1.ConditionFalse, reason: repositoriesv1alpha1.RepositoryStorageReasonSyncRunning, message: "Repository synchronization is running"}, true
	}
}

// observe records the retained parts of the outcome on repository and
// returns StorageReady.
func (o syncOutcome) observe(repository *repositoriesv1alpha1.Repository) reconcilex.Observation {
	if o.lastUpdatedAt != nil {
		repository.Status.LastUpdatedAt = o.lastUpdatedAt.DeepCopy()
	}

	if o.submodules {
		repoobj.SetSubmodulesReady(repository, repository.Generation, o.submoduleFailures)
	}

	if o.status == metav1.ConditionTrue {
		return reconcilex.Healthy(o.reason, "%s", o.message)
	}

	return reconcilex.Unhealthy(o.reason, "%s", o.message)
}

// recordedOn reports whether repository's status already records the outcome.
func (o syncOutcome) recordedOn(repository *repositoriesv1alpha1.Repository) bool {
	next := repository.DeepCopy()

	changed := repoobj.SetStorageReady(next, repository.Generation, o.status, o.reason, o.message, "", o.lastUpdatedAt)
	if o.submodules && repoobj.SetSubmodulesReady(next, repository.Generation, o.submoduleFailures) {
		changed = true
	}

	return !changed
}

// syncStorage derives StorageReady from the RepositorySync that holds the
// Repository. It reports false when no sync decides StorageReady.
func syncStorage(req *pass) (reconcilex.Observation, bool, error) {
	repository := req.Object()

	sync, _, err := heldSync(req)
	if err != nil {
		return reconcilex.Observation{}, true, err
	}

	if sync != nil {
		if outcome, ok := outcomeOf(repository, sync); ok {
			return outcome.observe(repository), true, nil
		}
	}

	recorded := meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)
	if recorded == nil || recorded.ObservedGeneration != repository.Generation {
		return reconcilex.Observation{}, false, nil
	}

	switch repositoriesv1alpha1.RepositoryStorageReason(recorded.Reason) {
	case repositoriesv1alpha1.RepositoryStorageReasonSyncFailed:
		// A failed sync left the volume partly reset: an older bootstrap
		// result must not make it ready. A new sync may retry it.
		return reconcilex.Observation{}, true, nil
	case repositoriesv1alpha1.RepositoryStorageReasonSyncRunning:
		// The sync lost its reservation without a recorded result, for
		// example when it was removed without its finalizer.
		return reconcilex.Unhealthy(repositoriesv1alpha1.RepositoryStorageReasonSyncFailed, "Sync ended before its result was recorded"), true, nil
	default:
		return reconcilex.Observation{}, false, nil
	}
}

// releaseSync releases the reservation of a RepositorySync that ended, once
// the persisted status records its outcome and its Pods have stopped:
// consumers admit against the recorded status, so a release before the
// status write would let them use a volume whose reset failed.
func releaseSync(req *pass) (reconcilex.Observation, error) {
	sync, holder, err := heldSync(req)
	if err != nil || sync == nil {
		return reconcilex.Observation{}, err
	}

	outcome, decides := outcomeOf(req.persisted, sync)

	switch {
	case decides && (!outcome.ended || !outcome.recordedOn(req.persisted)):
		return reconcilex.Observation{}, nil
	case !decides && sync.DeletionTimestamp.IsZero() && !syncTerminal(sync):
		// The sync has not started yet, or still runs against an older spec.
		return reconcilex.Observation{}, nil
	}

	// NOTICE: the release lets another writer in, so the stopped Job and
	// Pods of the sync are confirmed outside the cache: a Job the cache has
	// not delivered yet can still start a Pod.
	if sync.Status.JobName != "" {
		job, err := req.GetLive[batchv1.Job](client.ObjectKey{Namespace: sync.Namespace, Name: sync.Status.JobName})
		if err != nil || (job != nil && metav1.IsControlledBy(job, sync) && !repoobj.JobFinished(job)) {
			return reconcilex.Observation{}, err
		}
	}

	stopped, err := req.gate().ConsumersStopped(req, req.persisted)
	if err != nil || !stopped {
		return reconcilex.Observation{}, err
	}

	return reconcilex.Observation{}, req.gate().Release(req, req.persisted, holder.Key())
}

func syncTerminal(sync *repositoriesv1alpha1.RepositorySync) bool {
	succeeded := meta.FindStatusCondition(sync.Status.Conditions, repositoriesv1alpha1.RepositorySyncConditionSucceeded)

	return succeeded != nil && succeeded.Status != metav1.ConditionUnknown
}
