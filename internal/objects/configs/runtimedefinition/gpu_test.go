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
