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

package gpu

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func TestRender(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		mode   runtimedef.GPUMode
		intent Intent
		want   *podmanifest.GPU
	}{
		{
			name:   "asks the Docker sidecar for a CDI spec of a HostDevice DRA claim",
			mode:   runtimedef.GPUModeHostDevice,
			intent: Intent{DockerClaim: true},
			want:   &podmanifest.GPU{Mode: runtimedef.GPUModeHostDevice, DockerCDI: true},
		},
		{
			name:   "asks the Docker sidecar for a CDI spec of an NVProxy DRA claim",
			mode:   runtimedef.GPUModeNVProxy,
			intent: Intent{DockerClaim: true},
			want:   &podmanifest.GPU{Mode: runtimedef.GPUModeNVProxy, DockerCDI: true},
		},
		{
			name: "records the mode of a GPU the Docker sidecar does not receive",
			mode: runtimedef.GPUModeHostDevice,
			want: &podmanifest.GPU{Mode: runtimedef.GPUModeHostDevice},
		},
		{
			name:   "never asks for a CDI spec in mode VFIO",
			mode:   runtimedef.GPUModeVFIO,
			intent: Intent{DockerClaim: true},
			want:   &podmanifest.GPU{Mode: runtimedef.GPUModeVFIO},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			entry, err := Render(runtimedef.EnabledFeature{Name: runtimedef.FeatureGPU, Mode: string(tc.mode)}, tc.intent)
			require.NoError(t, err)
			assert.Equal(t, tc.want, entry)
		})
	}

	t.Run("rejects a mode it does not render", func(t *testing.T) {
		t.Parallel()

		for _, mode := range []runtimedef.GPUMode{runtimedef.GPUModeUnset, runtimedef.GPUModeDisabled} {
			_, err := Render(runtimedef.EnabledFeature{Name: runtimedef.FeatureGPU, Mode: string(mode)}, Intent{})
			require.ErrorContains(t, err, "unsupported GPU mode", mode)
		}
	})

	t.Run("rejects another Feature", func(t *testing.T) {
		t.Parallel()

		_, err := Render(runtimedef.EnabledFeature{Name: runtimedef.FeatureDocker, Mode: "Privileged"}, Intent{})
		require.ErrorContains(t, err, `Feature "docker" is not "gpu"`)
	})
}
