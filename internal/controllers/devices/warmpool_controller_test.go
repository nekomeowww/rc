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
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
)

func TestDeviceWarmPoolScaleRolloverAndAdoption(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	def := sampleDeviceDefinition()
	pool := &devicesv1alpha1.DeviceWarmPool{
		Name:       testWarmPoolName,
		Namespace:  testNamespace,
		Generation: 1,
		Spec: devicesv1alpha1.DeviceWarmPoolSpec{
			DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
				Name: def.Name,
			},
			Replicas:       2,
			PauseWhenReady: ptr.To(true),
		},
	}

	fakeClient := k8stest.NewFakeClient(t, def, pool)
	poolReconciler := &DeviceWarmPoolReconciler{
		Client: fakeClient,
		Scheme: fakeClient.Scheme(),
	}

	poolReq := ctrl.Request{Namespace: testNamespace, Name: testWarmPoolName}
	_, err := poolReconciler.Reconcile(ctx, poolReq)
	require.NoError(t, err)

	var podList corev1.PodList
	require.NoError(t, fakeClient.List(ctx, &podList,
		client.InNamespace(testNamespace),
		client.MatchingLabels{
			labelWarmPoolName:  testWarmPoolName,
			labelWarmPoolState: warmPoolStateAvailable,
		},
	))
	require.Len(t, podList.Items, 2)

	// Mark first warm Pod Ready so a Device can claim it.
	warmPod := &podList.Items[0]
	warmPVCName := warmPod.Annotations[annotationWarmPoolPVC]
	warmPod.Status.Phase = corev1.PodRunning
	warmPod.Status.PodIP = "10.0.0.99"
	warmPod.Status.Conditions = []corev1.PodCondition{
		{
			Type:   corev1.PodReady,
			Status: corev1.ConditionTrue,
		},
	}
	require.NoError(t, fakeClient.Status().Update(ctx, warmPod))

	// Create a matching Device that claims from duo-warm.
	dev := &devicesv1alpha1.Device{
		Name:       testDeviceFast,
		Namespace:  testNamespace,
		Generation: 1,
		Spec: devicesv1alpha1.DeviceSpec{
			DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
				Name: def.Name,
			},
			WarmPoolName: testWarmPoolName,
		},
	}
	require.NoError(t, fakeClient.Create(ctx, dev))

	lc := &fakeLifecycleClient{}
	devReconciler := &DeviceReconciler{
		Client:          fakeClient,
		Scheme:          fakeClient.Scheme(),
		LifecycleClient: lc,
	}

	_, err = devReconciler.Reconcile(ctx, ctrl.Request{
		Namespace: testNamespace, Name: testDeviceFast,
	})
	require.NoError(t, err)

	var claimedDev devicesv1alpha1.Device
	require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: testDeviceFast}, &claimedDev))
	assert.Equal(t, warmPod.Name, claimedDev.Status.RuntimePodName)
	assert.Equal(t, warmPVCName, claimedDev.Status.StateVolumeClaimName)
	assert.Equal(t, 1, lc.resumeCalls, "claimed warm Pod should be resumed via internal gRPC")

	// Verify DeviceDefinition edit triggers rollover of remaining unclaimed warm Pod.
	def.Spec.Driver.X86Sim.Fidelity = devicedef.FidelityHigh
	require.NoError(t, fakeClient.Update(ctx, def))

	_, err = poolReconciler.Reconcile(ctx, poolReq)
	require.NoError(t, err)

	var afterRollover corev1.PodList
	require.NoError(t, fakeClient.List(ctx, &afterRollover,
		client.InNamespace(testNamespace),
		client.MatchingLabels{
			labelWarmPoolName:  testWarmPoolName,
			labelWarmPoolState: warmPoolStateAvailable,
		},
	))
	assert.Len(t, afterRollover.Items, 2, "pool should replenish back to 2 fresh replicas after rollover")

	for _, p := range afterRollover.Items {
		assert.NotEqual(t, podList.Items[1].Name, p.Name, "stale warm Pod should have been replaced")
	}
}

func TestDeviceWarmPoolBypassedWhenSidecarsSet(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	def := sampleDeviceDefinition()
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

	fakeClient := k8stest.NewFakeClient(t, def, pool)
	poolReconciler := &DeviceWarmPoolReconciler{
		Client: fakeClient,
		Scheme: fakeClient.Scheme(),
	}

	_, err := poolReconciler.Reconcile(ctx, ctrl.Request{
		Namespace: testNamespace, Name: testWarmPoolName,
	})
	require.NoError(t, err)

	var podList corev1.PodList
	require.NoError(t, fakeClient.List(ctx, &podList, client.InNamespace(testNamespace)))
	require.Len(t, podList.Items, 1)
	warmPod := &podList.Items[0]
	warmPod.Status.Phase = corev1.PodRunning
	warmPod.Status.Conditions = []corev1.PodCondition{
		{
			Type:   corev1.PodReady,
			Status: corev1.ConditionTrue,
		},
	}
	require.NoError(t, fakeClient.Status().Update(ctx, warmPod))

	// Device with sidecars MUST bypass DeviceWarmPool and cold-start.
	dev := &devicesv1alpha1.Device{
		Name:       testDeviceSidecar,
		Namespace:  testNamespace,
		Generation: 1,
		Spec: devicesv1alpha1.DeviceSpec{
			DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
				Name: def.Name,
			},
			WarmPoolName: testWarmPoolName,
			Sidecars: []corev1.Container{
				{
					Name:  "gateway-connector",
					Image: "registry.example.com/platform/connector:latest",
				},
			},
		},
	}
	require.NoError(t, fakeClient.Create(ctx, dev))

	devReconciler := &DeviceReconciler{
		Client:          fakeClient,
		Scheme:          fakeClient.Scheme(),
		LifecycleClient: &fakeLifecycleClient{},
	}
	_, err = devReconciler.Reconcile(ctx, ctrl.Request{
		Namespace: testNamespace, Name: testDeviceSidecar,
	})
	require.NoError(t, err)

	var updated devicesv1alpha1.Device
	require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: testDeviceSidecar}, &updated))
	assert.NotEqual(t, warmPod.Name, updated.Status.RuntimePodName, "Device with sidecars must bypass DeviceWarmPool")
}
