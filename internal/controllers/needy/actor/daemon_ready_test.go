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
	"testing"

	"github.com/stretchr/testify/assert"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

func TestActorWaitsForTheDaemon(t *testing.T) {
	t.Parallel()

	// The token exists before the daemon is available.
	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret())
	result := harness.reconcile()

	actor := harness.actor()
	assert.Equal(t, workspacesv1alpha1.ActorPhasePending, actor.Status.Phase)
	assert.Equal(t, workspacesv1alpha1.ActorReasonWaitingForDaemon, readyReason(actor))
	assert.Contains(t, actor.Finalizers, Finalizer)
	assert.Zero(t, result.RequeueAfter, "a watch event starts the next pass")
	assert.Empty(t, harness.daemon.minted)
}
