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

package devices_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	devicescontroller "github.com/nekomeowww/rc/internal/controllers/devices"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
)

const (
	testWarmPoolName   = "duo-pool"
	testWarmDeviceName = "duo-fast-1"
)

func TestDeviceWarmPoolReconcilerAndAdoption(t *testing.T) {
	t.Parallel()

	t.Run("provisions warm Pod with ImageVolume and PAUSE_WHEN_READY env, then adopts it into a claiming Device", func(t *testing.T) {
		t.Parallel()

		def := sampleDefinition()
		pool := &devicesv1alpha1.DeviceWarmPool{
			Name:       testWarmPoolName,
			Namespace:  testNamespace,
			Generation: 1,
			Spec: devicesv1alpha1.DeviceWarmPoolSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
					Name: def.Name,
				},
				Replicas: 1,
			},
		}

		c := k8stest.NewFakeClient(t, def, pool)
		poolReconciler := &devicescontroller.DeviceWarmPoolReconciler{
			Client:      c,
			Scheme:      k8stest.NewScheme(t),
			RCKubeImage: testRCKubeImage,
		}

		_, err := poolReconciler.Reconcile(t.Context(), ctrl.Request{
			Namespace: testNamespace,
			Name:      testWarmPoolName,
		})
		require.NoError(t, err)

		var pods corev1.PodList
		require.NoError(t, c.List(t.Context(), &pods, client.InNamespace(testNamespace)))
		require.Len(t, pods.Items, 1)

		warmPod := &pods.Items[0]
		assert.Equal(t, testWarmPoolName, warmPod.Labels["rc.ayaka.io/device-warm-pool"])
		assert.Equal(t, "available", warmPod.Labels["rc.ayaka.io/device-warm-state"])

		var foundPauseEnv bool

		for _, env := range warmPod.Spec.Containers[0].Env {
			if env.Name == "RC_DEVICE_PAUSE_WHEN_READY" && env.Value == "true" {
				foundPauseEnv = true
			}
		}

		assert.True(t, foundPauseEnv, "expected RC_DEVICE_PAUSE_WHEN_READY=true on warm Pod")

		// Mark the warm Pod as Ready so adoption selects it immediately.
		warmPod.Status.Phase = corev1.PodRunning
		warmPod.Status.PodIP = "10.0.0.42"
		warmPod.Status.Conditions = []corev1.PodCondition{
			{
				Type:   corev1.PodReady,
				Status: corev1.ConditionTrue,
			},
		}
		require.NoError(t, c.Status().Update(t.Context(), warmPod))

		// Create a Device claiming from duo-pool.
		dev := &devicesv1alpha1.Device{
			Name:       testWarmDeviceName,
			Namespace:  testNamespace,
			Generation: 1,
			Spec: devicesv1alpha1.DeviceSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
					Name: def.Name,
				},
				WarmPoolName: testWarmPoolName,
			},
		}
		require.NoError(t, c.Create(t.Context(), dev))

		deviceReconciler := &devicescontroller.DeviceReconciler{
			Client:      c,
			Scheme:      k8stest.NewScheme(t),
			RCKubeImage: testRCKubeImage,
		}
		_, err = deviceReconciler.Reconcile(t.Context(), ctrl.Request{
			Namespace: testNamespace,
			Name:      testWarmDeviceName,
		})
		require.NoError(t, err)

		// Device should adopt the warm Pod directly instead of creating a second Pod.
		var updatedDev devicesv1alpha1.Device
		require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: testWarmDeviceName}, &updatedDev))
		assert.Equal(t, warmPod.Name, updatedDev.Status.RuntimePodName)
		assert.Equal(t, devicesv1alpha1.DevicePhaseRunning, updatedDev.Status.Phase)

		var claimedPod corev1.Pod
		require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: warmPod.Name}, &claimedPod))
		assert.Equal(t, "claimed", claimedPod.Labels["rc.ayaka.io/device-warm-state"])
		assert.Equal(t, testWarmDeviceName, claimedPod.Labels["rc.ayaka.io/device"])
	})
}
