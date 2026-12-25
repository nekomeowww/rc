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

// WorktreeExecReason is a reason of the Succeeded condition of a
// WorktreeExec.
type WorktreeExecReason string

// Reasons with which a WorktreeExec fails after its command Job stopped.
const (
	// WorktreeExecReasonJobLost means the command Job disappeared before its
	// terminal result was recorded.
	// NOTICE: it equals the JobLost reason that RepositoryExec shares through
	// the controllers' oneshot package; clients match both by this value.
	WorktreeExecReasonJobLost WorktreeExecReason = "JobLost"
	// WorktreeExecReasonWorktreeUnavailable means the Worktree changed,
	// closed, or disappeared after it admitted the writer.
	WorktreeExecReasonWorktreeUnavailable WorktreeExecReason = "WorktreeUnavailable"
	// WorktreeExecReasonWriterLost means another writer holds the Worktree.
	WorktreeExecReasonWriterLost WorktreeExecReason = "WriterLost"
	// WorktreeExecReasonWriterVerificationFailed means the controller could
	// not verify that the exec still holds the Worktree writer.
	WorktreeExecReasonWriterVerificationFailed WorktreeExecReason = "WriterVerificationFailed"
)

// Reasons of a Succeeded=Unknown condition while the controller stops the
// command Job. Each one finishes the exec with the reason FinalReason
// returns once the Job and its Pods are gone.
const (
	// WorktreeExecReasonStoppingAfterJobLost means the Job disappeared and
	// its Pods are stopping.
	WorktreeExecReasonStoppingAfterJobLost WorktreeExecReason = "StoppingAfterJobLost"
	// WorktreeExecReasonStoppingAfterWorktreeUnavailable means the Job stops
	// because the Worktree is unavailable.
	WorktreeExecReasonStoppingAfterWorktreeUnavailable WorktreeExecReason = "StoppingAfterWorktreeUnavailable"
	// WorktreeExecReasonStoppingAfterWriterLost means the Job stops because
	// another writer holds the Worktree.
	WorktreeExecReasonStoppingAfterWriterLost WorktreeExecReason = "StoppingAfterWriterLost"
	// WorktreeExecReasonStoppingAfterWriterVerificationFailed means the Job
	// stops because its writer could not be verified.
	WorktreeExecReasonStoppingAfterWriterVerificationFailed WorktreeExecReason = "StoppingAfterWriterVerificationFailed"
)

// FinalReason returns the reason with which an exec that is stopping with
// reason r fails, and false when r is not a stopping reason.
func (r WorktreeExecReason) FinalReason() (WorktreeExecReason, bool) {
	switch r {
	case WorktreeExecReasonStoppingAfterJobLost:
		return WorktreeExecReasonJobLost, true
	case WorktreeExecReasonStoppingAfterWorktreeUnavailable:
		return WorktreeExecReasonWorktreeUnavailable, true
	case WorktreeExecReasonStoppingAfterWriterLost:
		return WorktreeExecReasonWriterLost, true
	case WorktreeExecReasonStoppingAfterWriterVerificationFailed:
		return WorktreeExecReasonWriterVerificationFailed, true
	default:
		return "", false
	}
}
