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

package v1alpha1_test

import (
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func TestRuntimeDefinitionSpecToDefinition(t *testing.T) {
	t.Parallel()

	t.Run("nil receiver returns zero Definition", func(t *testing.T) {
		t.Parallel()

		var spec *configsv1alpha1.RuntimeDefinitionSpec
		assert.Equal(t, runtimedef.Definition{}, spec.ToDefinition())
	})

	t.Run("deep-copies Pod and Capabilities so mutations do not alias spec", func(t *testing.T) {
		t.Parallel()

		spec := &configsv1alpha1.RuntimeDefinitionSpec{
			Pod: &runtimedef.PodRequirements{
				HostUsers:    lo.ToPtr(false),
				NodeSelector: map[string]string{"runtime": "sysbox"},
			},
			Capabilities: &runtimedef.Capabilities{
				Docker: runtimedef.NewDockerCapabilityUnprivileged(),
			},
		}

		def := spec.ToDefinition()
		require.NotNil(t, def.Pod)
		require.NotNil(t, def.Capabilities)
		assert.Equal(t, runtimedef.DockerModeUnprivileged, def.DockerMode())
		assert.NotSame(t, spec.Pod, def.Pod)
		assert.NotSame(t, spec.Capabilities, def.Capabilities)

		def.Pod.NodeSelector["runtime"] = "mutated"
		assert.Equal(t, "sysbox", spec.Pod.NodeSelector["runtime"])
	})
}
