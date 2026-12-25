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

package workspacectrl

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestExecutionClockPhase(t *testing.T) {
	t.Parallel()

	t.Run("records the latest execution completion as the idle clock", func(t *testing.T) {
		t.Parallel()

		phase, err := NewExecutionClockPhase()(NewExecutionClockPhaseParams{})
		require.NoError(t, err)

		state := newPhaseTestState(t, newPhaseTestWorkspace())
		completed := metav1.NewTime(time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC))
		state.processes.LastCompletion = &completed

		observed, err := phase.Act(state)
		require.NoError(t, err)
		assert.True(t, observed.IsZero(), "a housekeeping phase reports no condition")
		require.NotNil(t, state.raw().Status.LastExecutionCompletedAt)
		assert.True(t, completed.Equal(state.raw().Status.LastExecutionCompletedAt))
	})

	t.Run("keeps the idle clock without a completed execution", func(t *testing.T) {
		t.Parallel()

		phase, err := NewExecutionClockPhase()(NewExecutionClockPhaseParams{})
		require.NoError(t, err)

		state := newPhaseTestState(t, newPhaseTestWorkspace())

		_, err = phase.Act(state)
		require.NoError(t, err)
		assert.Nil(t, state.raw().Status.LastExecutionCompletedAt)
	})
}
