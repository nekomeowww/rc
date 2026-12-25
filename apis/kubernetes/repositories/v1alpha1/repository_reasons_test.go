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

package v1alpha1

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRepositoryStorageReason(t *testing.T) {
	t.Parallel()

	t.Run("blocks a sync on BootstrapFailed", func(t *testing.T) {
		t.Parallel()

		assert.True(t, RepositoryStorageReasonBootstrapFailed.BlocksSync())
		assert.True(t, RepositoryStorageReasonBootstrapFailed.BlocksConsumers())
	})

	t.Run("lets a sync retry after SyncFailed", func(t *testing.T) {
		t.Parallel()

		assert.False(t, RepositoryStorageReasonSyncFailed.BlocksSync())
	})

	t.Run("blocks consumers on SyncFailed", func(t *testing.T) {
		t.Parallel()

		assert.True(t, RepositoryStorageReasonSyncFailed.BlocksConsumers())
	})

	t.Run("blocks nothing while work is in progress", func(t *testing.T) {
		t.Parallel()

		for _, reason := range []RepositoryStorageReason{
			RepositoryStorageReasonPending,
			RepositoryStorageReasonProvisioning,
			RepositoryStorageReasonInitializing,
			RepositoryStorageReasonExpanding,
			RepositoryStorageReasonVolumeClaimTerminating,
			RepositoryStorageReasonSyncRunning,
			RepositoryStorageReasonRepositoryReady,
		} {
			assert.False(t, reason.BlocksSync(), reason)
			assert.False(t, reason.BlocksConsumers(), reason)
		}
	})
}
