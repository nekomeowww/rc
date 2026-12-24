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

package devices

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// ROOT CAUSE:
//
// planResources chose a DRA claim or extended resources from manager config
// gpu.mode alone and never read the GPU mode the resolver decided for the
// Device, so a decided mode that the configured GPU path cannot serve (VFIO
// under a host-device DRA driver) still got that driver's claim. This is the
// Device side of the Workspace bug in workspaces.PlanGPU.
//
// planResources now takes the decided mode and blocks a mode the configured
// path cannot serve; each served mode keeps today's rendering.
// Reference: docs/ai/references/workspaces/2026-12-25-pod-modules-design.md
// (slice M1).
func TestPlanResources(t *testing.T) {
	t.Parallel()

	store, err := managerconfig.NewStore(managerconfig.ManagerConfig{
		GPU: managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA:  &managerconfig.GPUDRAConfig{DeviceClassName: "gpu.example.com"},
		},
	}, nil, "")
	require.NoError(t, err)

	in := managerconfig.DeviceInput{
		Definition: sampleDeviceDefinition(),
		Device: &devicesv1alpha1.Device{
			Name:      testDeviceFast,
			Namespace: testNamespace,
			Spec:      devicesv1alpha1.DeviceSpec{GPU: &devicesv1alpha1.DeviceGPU{Count: 1}},
		},
	}
	cfg, err := store.Current().Resolved().ForDevice(in)
	require.NoError(t, err)

	t.Run("renders the DRA claim for a mode the host-device driver serves", func(t *testing.T) {
		t.Parallel()

		for _, mode := range []runtimedef.GPUMode{runtimedef.GPUModeHostDevice, runtimedef.GPUModeNVProxy} {
			_, tmpl, err := planResources(in, cfg, mode)
			require.NoError(t, err, mode)
			assert.NotNil(t, tmpl, "mode %s keeps the DRA claim", mode)
		}
	})

	t.Run("rejects a VFIO plan that the host-device driver cannot serve", func(t *testing.T) {
		t.Parallel()

		_, tmpl, err := planResources(in, cfg, runtimedef.GPUModeVFIO)

		rejection, ok := errors.AsType[*Rejection](err)
		require.True(t, ok, "expected a rejection, got %v", err)
		assert.Equal(t, runtimedefinition.ReasonGPUModeUnserved, rejection.Reason)
		assert.Nil(t, tmpl, "no claim is rendered for another GPU mode")
	})
}
