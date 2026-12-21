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

package devicedef

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"
)

func TestDriverConfigValidate(t *testing.T) {
	t.Parallel()

	t.Run("accepts single valid x86Sim branch", func(t *testing.T) {
		t.Parallel()

		cfg := &DriverConfig{
			X86Sim: &X86SimDriverConfig{
				Fidelity:    FidelityFast,
				DisplayPort: 7380,
				NonRoot:     ptr.To(true),
			},
		}
		assert.Equal(t, DriverKindX86Sim, cfg.Kind())
		assert.Empty(t, cfg.ValidateRequired(field.NewPath("spec", "driver")))
	})

	t.Run("rejects empty DriverConfig when required", func(t *testing.T) {
		t.Parallel()

		cfg := &DriverConfig{}
		assert.Equal(t, DriverKindUnset, cfg.Kind())
		assert.NotEmpty(t, cfg.ValidateRequired(field.NewPath("spec", "driver")))
		assert.Empty(t, cfg.Validate(field.NewPath("spec", "driverOverride")))
	})

	t.Run("rejects multiple branches in oneof union", func(t *testing.T) {
		t.Parallel()

		cfg := &DriverConfig{
			X86Sim:  &X86SimDriverConfig{},
			Android: &AndroidDriverConfig{},
		}
		assert.Equal(t, DriverKindUnset, cfg.Kind())
		errs := cfg.Validate(field.NewPath("spec", "driver"))
		require.Len(t, errs, 1)
		assert.Contains(t, errs[0].Error(), "at most one driver branch")
	})

	t.Run("rejects out-of-range port and unsupported fidelity", func(t *testing.T) {
		t.Parallel()

		cfg := &DriverConfig{
			X86Sim: &X86SimDriverConfig{
				Fidelity:    Fidelity("Ultra"),
				DisplayPort: 70000,
			},
		}
		errs := cfg.Validate(field.NewPath("spec", "driver"))
		assert.Len(t, errs, 2)
	})
}

func TestDriverConfigApplyOverride(t *testing.T) {
	t.Parallel()

	base := &DriverConfig{
		X86Sim: &X86SimDriverConfig{
			Model:        "iPhone Duo",
			RuntimeBuild: "24B91016s",
			Fidelity:     FidelityFast,
			DisplayPort:  7380,
			NonRoot:      ptr.To(true),
		},
	}

	t.Run("merges same-driver override without mutating base", func(t *testing.T) {
		t.Parallel()

		merged, err := base.ApplyOverride(&DriverConfig{
			X86Sim: &X86SimDriverConfig{
				Model:        "iPhone 17",
				RuntimeBuild: "24B8117",
				Fidelity:     FidelityHigh,
			},
		})
		require.NoError(t, err)
		require.NotNil(t, merged.X86Sim)
		assert.Equal(t, "iPhone 17", merged.X86Sim.Model)
		assert.Equal(t, "24B8117", merged.X86Sim.RuntimeBuild)
		assert.Equal(t, FidelityHigh, merged.X86Sim.Fidelity)
		assert.Equal(t, int32(7380), merged.X86Sim.DisplayPort)
		assert.True(t, *merged.X86Sim.NonRoot)
		assert.Equal(t, "iPhone Duo", base.X86Sim.Model)
		assert.Equal(t, "24B91016s", base.X86Sim.RuntimeBuild)
		assert.Equal(t, FidelityFast, base.X86Sim.Fidelity)
	})

	t.Run("returns ErrDriverMismatch on cross-driver override", func(t *testing.T) {
		t.Parallel()

		_, err := base.ApplyOverride(&DriverConfig{
			Android: &AndroidDriverConfig{
				ADBPort: 5555,
			},
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrDriverMismatch)
	})
}

func TestValidateEndpointsAndAssets(t *testing.T) {
	t.Parallel()

	t.Run("rejects duplicate endpoint names and invalid ports", func(t *testing.T) {
		t.Parallel()

		errs := ValidateEndpoints(field.NewPath("spec", "endpoints"), []EndpointSpec{
			{
				Name:      string(EndpointProtocolStream),
				Protocol:  EndpointProtocolStream,
				Transport: EndpointTransportWebSocket,
				Port:      7380,
			},
			{
				Name:      string(EndpointProtocolStream),
				Protocol:  EndpointProtocolStream,
				Transport: EndpointTransportWebSocket,
				Port:      0,
			},
		})
		assert.Len(t, errs, 2)
	})

	t.Run("rejects duplicate ports and reserved internal lifecycle port", func(t *testing.T) {
		t.Parallel()

		errs := ValidateEndpoints(field.NewPath("spec", "endpoints"), []EndpointSpec{
			{
				Name:      string(EndpointProtocolStream),
				Protocol:  EndpointProtocolStream,
				Transport: EndpointTransportWebSocket,
				Port:      7380,
			},
			{
				Name:      "stream-alt",
				Protocol:  EndpointProtocolStream,
				Transport: EndpointTransportWebSocket,
				Port:      7380,
			},
			{
				Name:      "internal",
				Protocol:  EndpointProtocolCustom,
				Transport: EndpointTransportGRPC,
				Port:      44774,
			},
		})
		require.Len(t, errs, 2)
		assert.Contains(t, errs[0].Error(), "Duplicate value: 7380")
		assert.Contains(t, errs[1].Error(), "44774")
	})

	t.Run("rejects duplicate asset names, missing mountPath, and duplicate mountPath", func(t *testing.T) {
		t.Parallel()

		errs := ValidateAssets(field.NewPath("spec", "assets"), []ImageAsset{
			{
				Name:      "applesim",
				Kind:      AssetKindSimulatorParts,
				Image:     "registry.example.com/apple/applesim:latest",
				MountPath: "/mnt/applesim",
			},
			{
				Name:  "applesim",
				Kind:  AssetKindDeviceModels,
				Image: "registry.example.com/apple/models:latest",
			},
			{
				Name:      "models-dup-mount",
				Kind:      AssetKindDeviceModels,
				Image:     "registry.example.com/apple/models:latest",
				MountPath: "/mnt/applesim",
			},
		})
		require.Len(t, errs, 3)
		assert.Contains(t, errs[2].Error(), "Duplicate value: \"/mnt/applesim\"")
	})
}
