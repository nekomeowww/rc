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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	needyv1 "github.com/nekomeowww/rc/apis/sdk/go/needy/v1"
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
