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
	"slices"

	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
)

// StorageReady reasons that the Repository controller derives from the
// RepositorySync that holds the Repository.
const (
	ReasonSyncRunning = "SyncRunning"
	ReasonSyncFailed  = "SyncFailed"
)

// SetStorageReady records a checkout or sync result of generation on
// repository and reports whether status changed. A result for another
// generation changes nothing, so a late result cannot describe a newer spec.
// An empty claimName keeps the recorded claim; a nil lastUpdatedAt keeps the
// recorded time.
func SetStorageReady(
	repository *repositoriesv1alpha1.Repository,
	generation int64,
	status metav1.ConditionStatus,
	reason, message, claimName string,
	lastUpdatedAt *metav1.Time,
) bool {
	if repository.Generation != generation {
		return false
	}

	before := repository.Status.DeepCopy()

	repository.Status.ObservedGeneration = generation
	if claimName != "" {
		repository.Status.VolumeClaimName = claimName
	}

	if lastUpdatedAt != nil {
		repository.Status.LastUpdatedAt = lastUpdatedAt.DeepCopy()
	}

	conditions.Set(&repository.Status.Conditions, generation, repositoriesv1alpha1.RepositoryConditionStorageReady, status, reason, message)

	return !equality.Semantic.DeepEqual(*before, repository.Status)
}

// SetSubmodulesReady records the submodule outcome of a checkout of
// generation and reports whether status changed. The condition is removed
// when the Repository has no submodule policy.
func SetSubmodulesReady(repository *repositoriesv1alpha1.Repository, generation int64, failures []string) bool {
	if repository.Generation != generation {
		return false
	}

	before := slices.Clone(repository.Status.Conditions)

	switch {
	case repository.Spec.Submodules == nil:
		meta.RemoveStatusCondition(&repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionSubmodulesReady)
	case len(failures) == 0:
		conditions.Set(&repository.Status.Conditions, generation, repositoriesv1alpha1.RepositoryConditionSubmodulesReady, metav1.ConditionTrue, "SubmodulesUpdated", "Every submodule is at its recorded commit")
	default:
		conditions.Set(&repository.Status.Conditions, generation, repositoriesv1alpha1.RepositoryConditionSubmodulesReady, metav1.ConditionFalse, "SubmoduleUpdateFailed", SubmoduleFailureMessage(failures))
	}

	return !equality.Semantic.DeepEqual(before, repository.Status.Conditions)
}
