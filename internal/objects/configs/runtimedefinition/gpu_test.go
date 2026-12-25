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

package runtimedefinition_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func TestGPUModes(t *testing.T) {
	t.Parallel()

	t.Run("accepts any mode for device-plugin GPUs", func(t *testing.T) {
		t.Parallel()

		assert.Nil(t, runtimedefinition.GPUModes(nil))
		assert.Nil(t, runtimedefinition.GPUModes(new(managerconfig.GPUConfig)))
	})

	t.Run("needs VFIO passthrough for a VFIO DRA driver", func(t *testing.T) {
		t.Parallel()

		cfg := &managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA:  &managerconfig.GPUDRAConfig{DriverType: managerconfig.DRADriverTypeVFIO},
		}
		assert.Equal(t, []string{string(runtimedef.GPUModeVFIO)}, runtimedefinition.GPUModes(cfg))
	})

	t.Run("needs host device access for another DRA driver", func(t *testing.T) {
		t.Parallel()

		cfg := &managerconfig.GPUConfig{Mode: managerconfig.GPUModeDRA}
		assert.Equal(t, []string{string(runtimedef.GPUModeHostDevice), string(runtimedef.GPUModeNVProxy)}, runtimedefinition.GPUModes(cfg))
	})
}

func TestCheckGPUModeServed(t *testing.T) {
	t.Parallel()

	hostDeviceDRA := &managerconfig.GPUConfig{Mode: managerconfig.GPUModeDRA}
	vfioDRA := &managerconfig.GPUConfig{
		Mode: managerconfig.GPUModeDRA,
		DRA:  &managerconfig.GPUDRAConfig{DriverType: managerconfig.DRADriverTypeVFIO},
	}
	devicePlugin := &managerconfig.GPUConfig{Mode: managerconfig.GPUModeExtended}

	cases := []struct {
		name   string
		cfg    *managerconfig.GPUConfig
		mode   runtimedef.GPUMode
		served bool
	}{
		{name: "serves no GPU Feature on any path", cfg: hostDeviceDRA, mode: runtimedef.GPUModeUnset, served: true},
		{name: "serves HostDevice with a host-device DRA driver", cfg: hostDeviceDRA, mode: runtimedef.GPUModeHostDevice, served: true},
		{name: "serves NVProxy with a host-device DRA driver", cfg: hostDeviceDRA, mode: runtimedef.GPUModeNVProxy, served: true},
		{name: "does not serve VFIO with a host-device DRA driver", cfg: hostDeviceDRA, mode: runtimedef.GPUModeVFIO},
		{name: "serves VFIO with a VFIO DRA driver", cfg: vfioDRA, mode: runtimedef.GPUModeVFIO, served: true},
		{name: "does not serve HostDevice with a VFIO DRA driver", cfg: vfioDRA, mode: runtimedef.GPUModeHostDevice},
		{name: "serves every mode with device-plugin GPUs", cfg: devicePlugin, mode: runtimedef.GPUModeVFIO, served: true},
		{name: "never serves a disabled mode", cfg: devicePlugin, mode: runtimedef.GPUModeDisabled},
		{name: "never serves an unknown mode", cfg: devicePlugin, mode: "MIG"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			err := runtimedefinition.CheckGPUModeServed(testCase.cfg, testCase.mode)
			if testCase.served {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}
