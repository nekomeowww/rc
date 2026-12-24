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
)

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
