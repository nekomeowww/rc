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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func TestResourcesResizingPhase(t *testing.T) {
	t.Parallel()

	t.Run("clears the allocated resources without a runtime Pod", func(t *testing.T) {
		t.Parallel()

		phase, err := NewResourcesResizingPhase()(NewResourcesResizingPhaseParams{})
		require.NoError(t, err)

		ws := newPhaseTestWorkspace()
		ws.Status.AllocatedResources = &corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")}}
		state := newPhaseTestState(t, ws)

		observed, err := phase.Observe(state)
		require.NoError(t, err)
		assert.True(t, observed.IsHealthy())
		assert.Equal(t, reasonNotResizing, observed.Reason())
		assert.Nil(t, state.raw().Status.AllocatedResources)
	})
}
