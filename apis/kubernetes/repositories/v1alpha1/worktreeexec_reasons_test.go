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

func TestWorktreeExecReason(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		stopping WorktreeExecReason
		final    WorktreeExecReason
	}{
		"maps StoppingAfterJobLost to JobLost": {
			stopping: WorktreeExecReasonStoppingAfterJobLost,
			final:    WorktreeExecReasonJobLost,
		},
		"maps StoppingAfterWorktreeUnavailable to WorktreeUnavailable": {
			stopping: WorktreeExecReasonStoppingAfterWorktreeUnavailable,
			final:    WorktreeExecReasonWorktreeUnavailable,
		},
		"maps StoppingAfterWriterLost to WriterLost": {
			stopping: WorktreeExecReasonStoppingAfterWriterLost,
			final:    WorktreeExecReasonWriterLost,
		},
		"maps StoppingAfterWriterVerificationFailed to WriterVerificationFailed": {
			stopping: WorktreeExecReasonStoppingAfterWriterVerificationFailed,
			final:    WorktreeExecReasonWriterVerificationFailed,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			final, stopping := tt.stopping.FinalReason()
			assert.True(t, stopping)
			assert.Equal(t, tt.final, final)
		})
	}

	t.Run("does not map a final reason", func(t *testing.T) {
		t.Parallel()

		_, stopping := WorktreeExecReasonWriterLost.FinalReason()
		assert.False(t, stopping)
	})
}
