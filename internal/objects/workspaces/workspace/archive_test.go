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

package workspace

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/types"
	clocktesting "k8s.io/utils/clock/testing"
)

func TestArchiverFailureBackoff(t *testing.T) {
	t.Parallel()

	t.Run("doubles from 30s to a 15m cap and counts attempts", func(t *testing.T) {
		t.Parallel()

		start := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
		clk := clocktesting.NewFakePassiveClock(start)
		archiver := NewArchiver(nil, clk)
		uid := types.UID("uid-1")

		_, pending := archiver.pendingFailureBackoff(uid, archiveRetryPhasePush)
		assert.False(t, pending)
		assert.Zero(t, archiver.failureAttempts(uid, archiveRetryPhasePush))

		want := []time.Duration{
			30 * time.Second,
			time.Minute,
			2 * time.Minute,
			4 * time.Minute,
			8 * time.Minute,
			15 * time.Minute,
			15 * time.Minute,
		}
		for i, delay := range want {
			assert.Equal(t, delay, archiver.recordFailureBackoff(uid, archiveRetryPhasePush))
			assert.Equal(t, i+1, archiver.failureAttempts(uid, archiveRetryPhasePush))
		}

		clk.SetTime(start.Add(time.Minute))

		remaining, pending := archiver.pendingFailureBackoff(uid, archiveRetryPhasePush)
		assert.True(t, pending)
		assert.Equal(t, 14*time.Minute, remaining)
	})

	t.Run("keeps push and restore apart and clears both with the Workspace", func(t *testing.T) {
		t.Parallel()

		clk := clocktesting.NewFakePassiveClock(time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC))
		archiver := NewArchiver(nil, clk)
		uid := types.UID("uid-1")

		archiver.recordFailureBackoff(uid, archiveRetryPhasePush)
		archiver.recordFailureBackoff(uid, archiveRetryPhasePush)
		archiver.recordFailureBackoff(uid, archiveRetryPhaseRestore)
		assert.Equal(t, 2, archiver.failureAttempts(uid, archiveRetryPhasePush))
		assert.Equal(t, 1, archiver.failureAttempts(uid, archiveRetryPhaseRestore))

		archiver.clearFailureBackoff(uid, archiveRetryPhasePush)
		assert.Zero(t, archiver.failureAttempts(uid, archiveRetryPhasePush))
		assert.Equal(t, 1, archiver.failureAttempts(uid, archiveRetryPhaseRestore))

		archiver.clearAllState(uid)
		_, pending := archiver.pendingFailureBackoff(uid, archiveRetryPhaseRestore)
		assert.False(t, pending)
	})

	t.Run("starts a new series long after the last failure", func(t *testing.T) {
		t.Parallel()

		start := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
		clk := clocktesting.NewFakePassiveClock(start)
		archiver := NewArchiver(nil, clk)
		uid := types.UID("uid-1")

		archiver.recordFailureBackoff(uid, archiveRetryPhasePush)
		archiver.recordFailureBackoff(uid, archiveRetryPhasePush)

		clk.SetTime(start.Add(time.Hour))

		assert.Equal(t, 30*time.Second, archiver.recordFailureBackoff(uid, archiveRetryPhasePush))
		assert.Equal(t, 1, archiver.failureAttempts(uid, archiveRetryPhasePush))
	})
}
