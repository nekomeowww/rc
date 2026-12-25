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

package devicectrl

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
)

func TestDeviceRuntimeReadyModuleFailure(t *testing.T) {
	t.Parallel()

	t.Run("names the device Module that ended the container run", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-module-failed")
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), dev})
		h.mustReconcile(dev.Name)

		pod := h.pod(h.device(dev.Name).Status.RuntimePodName)
		pod.Status.ContainerStatuses = []corev1.ContainerStatus{
			{
				Name: podmanifest.DeviceContainerName,
				State: corev1.ContainerState{
					Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"},
				},
				LastTerminationState: corev1.ContainerState{
					Terminated: &corev1.ContainerStateTerminated{
						ExitCode: 1,
						Message:  `{"v":1,"cause":"device","modules":[["device","Failed","StartFailed","read lifecycle token file: token file /run/rc-internal/token is empty"]]}`,
					},
				},
			},
		}
		require.NoError(t, h.base.Status().Update(h.ctx, pod))

		h.mustReconcile(dev.Name)

		runtime := condition(h.device(dev.Name), devicesv1alpha1.DeviceConditionRuntimeReady)
		require.NotNil(t, runtime)
		assert.Equal(t, reasonPodNotReady, runtime.Reason)
		assert.Equal(t, "Waiting for Device Pod to become Ready: Module device is Failed (StartFailed): read lifecycle token file: token file /run/rc-internal/token is empty", runtime.Message)
	})

	t.Run("keeps the plain message while the container has not failed", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-module-starting")
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), dev})
		h.mustReconcile(dev.Name)
		h.mustReconcile(dev.Name)

		runtime := condition(h.device(dev.Name), devicesv1alpha1.DeviceConditionRuntimeReady)
		require.NotNil(t, runtime)
		assert.Equal(t, "Waiting for Device Pod to become Ready", runtime.Message)
		assert.Empty(t, deviceobj.DescribeModuleFailure(h.pod(h.device(dev.Name).Status.RuntimePodName)))
	})
}
