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

package managerconfig_test

import (
	"testing"

	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
)

func TestResolvedDevice(t *testing.T) {
	t.Parallel()

	defaults := devicesv1alpha1.DeviceRuntimeDefaults{
		StorageSize:      new(resource.MustParse("12Gi")),
		StorageClassName: new("standard"),
		VolumeMode:       new(corev1.PersistentVolumeFilesystem),
	}
	request := &devicesv1alpha1.DeviceStorageSpec{
		Size:             new(resource.MustParse("15Gi")),
		StorageClassName: new(""),
	}
	check := assert.New(t)
	def := sampleDeviceDefinition()
	def.Spec.Defaults = defaults
	dev := new(devicesv1alpha1.Device)
	dev.Spec.Storage = request
	in := managerconfig.DeviceInput{Definition: def, Device: dev}
	cfg := new(managerconfig.Snapshot).Resolved()
	result, err := cfg.ForDevice(in)
	require.NoError(t, err)
	check.Equal([]managerconfig.DeviceSource{managerconfig.DeviceBuiltin, managerconfig.DeviceDefinition, managerconfig.DeviceRequest}, result.StorageSize.Sources())
	check.Equal(managerconfig.DeviceRequest, result.StorageSize.Source())
	check.Equal(new(""), result.StorageClassName.ToPtr())
	check.Equal(managerconfig.DeviceDefinition, result.VolumeMode.Source())
	check.Equal([]managerconfig.DeviceSource{managerconfig.DeviceDefinition}, result.VolumeMode.Sources())

	def.Spec.Defaults.StorageSize = new(resource.MustParse("13Gi"))
	request.Size = nil
	inherited, err := cfg.ForDevice(in)
	require.NoError(t, err)
	check.Equal(managerconfig.DeviceDefinition, inherited.StorageSize.Source())
	check.Equal("13Gi", inherited.StorageSize.ToPtr().String())
	check.Equal("15Gi", result.StorageSize.ToPtr().String())

	def.Spec.Defaults = devicesv1alpha1.DeviceRuntimeDefaults{}
	base, err := cfg.ForDevice(managerconfig.DeviceInput{Definition: def, WarmPool: new(devicesv1alpha1.DeviceWarmPool)})
	require.NoError(t, err)
	check.Equal(managerconfig.DeviceBuiltin, base.StorageSize.Source())
	check.Equal("10Gi", base.StorageSize.ToPtr().String())
	check.Nil(base.StorageClassName.ToPtr())
	check.Nil(base.VolumeMode.ToPtr())
}

func TestDeviceInput(t *testing.T) {
	t.Parallel()

	cfg := new(managerconfig.Snapshot).Resolved()
	in := managerconfig.DeviceInput{Definition: sampleDeviceDefinition()}
	_, err := cfg.ForDevice(in)
	require.ErrorContains(t, err, "exactly one")

	in.Device = new(devicesv1alpha1.Device)
	in.WarmPool = new(devicesv1alpha1.DeviceWarmPool)
	_, err = cfg.ForDevice(in)
	require.ErrorContains(t, err, "exactly one")
}

// sampleDeviceDefinition returns a DeviceDefinition without defaults, so each
// test sets only the layer it resolves.
func sampleDeviceDefinition() *devicesv1alpha1.DeviceDefinition {
	return &devicesv1alpha1.DeviceDefinition{
		Name:       "phone-definition",
		Generation: 1,
		Spec: devicesv1alpha1.DeviceDefinitionSpec{
			Driver: devicedef.DriverConfig{X86Sim: new(devicedef.X86SimDriverConfig)},
		},
	}
}
