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

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func TestEligibleForWarmPool(t *testing.T) {
	t.Parallel()

	pooled := func(mutate func(*devicesv1alpha1.Device)) *devicesv1alpha1.Device {
		dev := &devicesv1alpha1.Device{Spec: devicesv1alpha1.DeviceSpec{WarmPoolName: "pool"}}
		if mutate != nil {
			mutate(dev)
		}

		return dev
	}

	tests := []struct {
		name string
		dev  *devicesv1alpha1.Device
		want bool
	}{
		{name: "accepts a new Device that names a pool", dev: pooled(nil), want: true},
		{name: "rejects a Device without a pool", dev: &devicesv1alpha1.Device{}, want: false},
		{
			name: "rejects a Device that resumes a state PVC",
			dev:  pooled(func(dev *devicesv1alpha1.Device) { dev.Status.StateVolumeClaimName = "state" }),
			want: false,
		},
		{
			name: "rejects a Device with resource claims",
			dev: pooled(func(dev *devicesv1alpha1.Device) {
				dev.Spec.ResourceClaims = []corev1.PodResourceClaim{{Name: "gpu"}}
			}),
			want: false,
		},
		{
			name: "rejects a Device with sidecars",
			dev:  pooled(func(dev *devicesv1alpha1.Device) { dev.Spec.Sidecars = []corev1.Container{{Name: "proxy"}} }),
			want: false,
		},
		{
			name: "rejects a Device with Pod requirements",
			dev:  pooled(func(dev *devicesv1alpha1.Device) { dev.Spec.Pod = new(runtimedef.PodRequirements) }),
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tt.want, EligibleForWarmPool(tt.dev))
		})
	}
}
