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
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// releaseBootstrap releases the bootstrap reservation once the bootstrap
// result is recorded: consumers admit against the recorded status, so a
// release before the status write would let them read the old one. It
// costs no API call while the cached Lease does not show the reservation.
func releaseBootstrap(req *pass) (reconcilex.Observation, error) {
	if !volumeaccess.Holds(req.lease, req.holder.Key()) || !recordedResult(req.persisted) {
		return reconcilex.Observation{}, nil
	}

	// NOTICE: releasing the bootstrap Write reservation lets Worktree clones
	// snapshot the parent volume immediately. Confirm outside the cache that
	// bootstrap Pods have stopped and the VolumeAttachment has detached first.
	stopped, err := req.gate().ConsumersStopped(req, req.persisted)
	if err != nil || !stopped {
		return reconcilex.Observation{}, err
	}

	return reconcilex.Observation{}, req.gate().Release(req, req.persisted, req.holder.Key())
}

// recordedResult reports whether StorageReady records the end of a
// bootstrap for the current generation.
func recordedResult(repository *repositoriesv1alpha1.Repository) bool {
	condition := meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)
	if condition == nil || condition.ObservedGeneration != repository.Generation {
		return false
	}

	switch {
	case condition.Status == metav1.ConditionTrue:
		return repository.Status.ObservedGeneration == repository.Generation
	case condition.Reason == string(repositoriesv1alpha1.RepositoryStorageReasonBootstrapFailed),
		condition.Reason == string(repositoriesv1alpha1.RepositoryStorageReasonCredentialNotFound):
		return true
	default:
		return false
	}
}
