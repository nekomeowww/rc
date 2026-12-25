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

package worktreectrl

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repotest"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex/reconcilextest"
)

// ROOT CAUSE:
//
// UsagePhase.Observe repeated the recorded InUse condition with True read as
// healthy, but InUse is declared FalseIsHealthy. When Act then kept the
// observation, as it does when it fails, the condition set wrote the healthy
// observation back as InUse=False, so a pass that failed to read the hold set
// reported a used Worktree as idle.
//
// Observe now reads the recorded InUse with its declared polarity, so the
// kept condition stays InUse=True.
func TestUsagePhase(t *testing.T) {
	t.Parallel()

	t.Run("keeps a recorded InUse=True", func(t *testing.T) {
		t.Parallel()

		worktree, _, _ := readyWorktree(t)
		meta.SetStatusCondition(&worktree.Status.Conditions, metav1.Condition{
			Type:               repositoriesv1alpha1.WorktreeConditionInUse,
			Status:             metav1.ConditionTrue,
			ObservedGeneration: worktree.Generation,
			Reason:             string(repositoriesv1alpha1.WorktreeReasonPodConsumer),
			Message:            "Pod consumer mounts the Worktree",
		})
		kube := repotest.FakeBuilder(t, worktree).Build()

		observation, err := new(UsagePhase).Observe(newPass(reconcilextest.NewPassFromClient(t, kube, worktree)))
		require.NoError(t, err)

		assert.False(t, observation.IsHealthy(), "InUse=True is unhealthy for a FalseIsHealthy condition")
		assert.Equal(t, string(repositoriesv1alpha1.WorktreeReasonPodConsumer), observation.Reason())
		assert.True(t, conditionSet.IsHealthy(metav1.Condition{
			Type:   repositoriesv1alpha1.WorktreeConditionInUse,
			Status: metav1.ConditionFalse,
		}), "the condition set declares InUse=False healthy")
	})
}
