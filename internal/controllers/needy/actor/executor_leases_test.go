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

package actorctrl

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	needyv1 "github.com/nekomeowww/rc/apis/sdk/go/needy/v1"
	"github.com/nekomeowww/rc/internal/objects/workspaces/admission"
	"github.com/nekomeowww/rc/pkg/needy"
)

func TestActorLeaseCleanup(t *testing.T) {
	t.Parallel()

	for _, scenario := range []string{"fails", "deletes"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
			harness.reconcile()
			actor := harness.actor()

			switch scenario {
			case "fails":
				harness.daemon.runs[testRunID] = needy.Run{ID: testRunID, State: needyv1.RunState_RUN_STATE_FAILED}
			case "deletes":
				require.NoError(t, harness.client.Delete(context.Background(), actor))
			}

			harness.reconcile()

			var workspace workspacesv1alpha1.Workspace
			require.NoError(t, harness.client.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: testExecutorName}, &workspace))
			assert.Empty(t, workspace.Annotations, "only the ending Actor lease is released")
		})
	}
}

// ROOT CAUSE:
//
// RunCreatedPhase acquires a long executor lease covering CreateTimeout before
// EnsureRun. Once the run starts, RunningPhase relies on isLeaseDue and
// ExecutorLeaseRenewAt to skip writes while the lease is fresh. Because
// ExecutorLeaseRenewAt only checked ExpiresAt-LeaseDuration/2, a 21-minute
// CreateRun lease looked fresh for 20m30s and was never tightened back to
// LeaseDuration (1m), pinning idle compute after controller loss.
//
// Regular reconciliation now detects a lease extending past now+LeaseDuration
// and immediately tightens it back to LeaseDuration.
func TestActorLeaseTightensAfterCreateRun(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
	// Pass 1: runner is not connected yet, so ExecutorsPhase acquires the
	// initial 1-minute lease while RunCreatedPhase stays blocked.
	harness.daemon.offline[testActorRunner] = true
	harness.reconcile()
	require.Empty(t, harness.daemon.created)

	// Pass 2: runner connects; RunCreatedPhase extends the lease across
	// CreateRun (21 minutes by default) and starts the run.
	harness.daemon.offline[testActorRunner] = false
	harness.now = harness.now.Add(5 * time.Second)
	harness.reconcile()
	require.Len(t, harness.daemon.created, 1)

	// Pass 3: regular reconciliation runs after CreateRun finishes and must
	// restore the short LeaseDuration grace rather than leaving the long lease.
	harness.now = harness.now.Add(runPoll)
	harness.reconcile()

	var workspace workspacesv1alpha1.Workspace
	require.NoError(t, harness.client.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: testExecutorName}, &workspace))

	expired, nextExpiry, err := admission.FindExpiredExecutorLeases(context.Background(), harness.client, &workspace, harness.now)
	require.NoError(t, err)
	assert.Empty(t, expired)
	require.False(t, nextExpiry.IsZero())
	assert.False(t, nextExpiry.After(harness.now.Add(admission.LeaseDuration)), "lease expiry %s must be tightened to %s", nextExpiry, harness.now.Add(admission.LeaseDuration))
}
