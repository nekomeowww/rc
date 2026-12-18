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
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
)

func TestResolveDefaults(t *testing.T) {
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
	result := resolveDefaults(&defaults, &devicesv1alpha1.DeviceSpec{Storage: request})
	check.Equal([]source{builtin, definition, requested}, result.size.Sources())
	check.Equal(requested, result.size.Source())
	check.Equal(new(""), result.class.ToPtr())
	check.Equal(definition, result.mode.Source())
	check.Equal([]source{definition}, result.mode.Sources())

	defaults.StorageSize = new(resource.MustParse("13Gi"))
	request.Size = nil
	inherited := resolveDefaults(&defaults, &devicesv1alpha1.DeviceSpec{Storage: request})
	check.Equal(definition, inherited.size.Source())
	check.Equal("13Gi", inherited.size.ToPtr().String())
	check.Equal("15Gi", result.size.ToPtr().String())

	base := resolveDefaults(new(devicesv1alpha1.DeviceRuntimeDefaults), new(devicesv1alpha1.DeviceSpec))
	check.Equal(builtin, base.size.Source())
	check.Equal("10Gi", base.size.ToPtr().String())
	check.Nil(base.class.ToPtr())
	check.Nil(base.mode.ToPtr())
}
