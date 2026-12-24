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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
)

func TestSyncResult(t *testing.T) {
	t.Parallel()

	completed := metav1.Now()

	t.Run("records readiness, the claim, and the update time of the synced generation", func(t *testing.T) {
		t.Parallel()

		repository := &repositoriesv1alpha1.Repository{Generation: 2}
		changed := SetStorageReady(repository, 2, metav1.ConditionTrue, "RepositoryReady", "ready", "claim", &completed)

		require.True(t, changed)
		assert.Equal(t, int64(2), repository.Status.ObservedGeneration)
		assert.Equal(t, "claim", repository.Status.VolumeClaimName)
		assert.Equal(t, &completed, repository.Status.LastUpdatedAt)
		assert.True(t, meta.IsStatusConditionTrue(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady))
		assert.False(t, SetStorageReady(repository, 2, metav1.ConditionTrue, "RepositoryReady", "ready", "claim", &completed), "the same result changes nothing")
	})

	t.Run("does not apply a result to a newer generation", func(t *testing.T) {
		t.Parallel()

		repository := &repositoriesv1alpha1.Repository{Generation: 3}
		assert.False(t, SetStorageReady(repository, 2, metav1.ConditionFalse, "SyncFailed", "failed", "", nil))
		assert.Empty(t, repository.Status.Conditions)
	})

	t.Run("reports failed submodules and removes the condition without a policy", func(t *testing.T) {
		t.Parallel()

		repository := &repositoriesv1alpha1.Repository{Generation: 1, Spec: repositoriesv1alpha1.RepositorySpec{Submodules: &repositoriesv1alpha1.RepositorySubmodulesSpec{}}}
		require.True(t, SetSubmodulesReady(repository, 1, []string{"vendor/lib"}))
		condition := meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionSubmodulesReady)
		require.NotNil(t, condition)
		assert.Equal(t, metav1.ConditionFalse, condition.Status)
		assert.Contains(t, condition.Message, "vendor/lib")

		repository.Spec.Submodules = nil
		require.True(t, SetSubmodulesReady(repository, 1, nil))
		assert.Nil(t, meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionSubmodulesReady))
	})
}
