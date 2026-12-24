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
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	devicewarmpoolctrl "github.com/nekomeowww/rc/internal/controllers/devices/devicewarmpool"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
)

// newWarmPool creates a DeviceWarmPool with one Ready warm Pod through the
// warm pool controller and returns that Pod.
func newWarmPool(t *testing.T, h *harness) *corev1.Pod {
	t.Helper()

	return newWarmPoolReplicas(t, h, 1)[0]
}

// newWarmPoolReplicas creates a DeviceWarmPool with replicas Ready warm Pods
// through the warm pool controller and returns them.
func newWarmPoolReplicas(t *testing.T, h *harness, replicas int32) []*corev1.Pod {
	t.Helper()

	return newWarmPoolWith(t, h, replicas, func(*devicesv1alpha1.DeviceWarmPool) {})
}

// newWarmPoolWith is newWarmPoolReplicas with mutate applied to the pool
// before it is created.
func newWarmPoolWith(t *testing.T, h *harness, replicas int32, mutate func(*devicesv1alpha1.DeviceWarmPool)) []*corev1.Pod {
	t.Helper()

	pool := &devicesv1alpha1.DeviceWarmPool{
		Name:       testWarmPoolName,
		Namespace:  testNamespace,
		UID:        types.UID("pool-uid-1"),
		Generation: 1,
		Spec: devicesv1alpha1.DeviceWarmPoolSpec{
			DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
				Name: sampleDeviceDefinition().Name,
			},
			Replicas:       replicas,
			PauseWhenReady: ptr.To(true),
		},
	}
	mutate(pool)
	require.NoError(t, h.base.Create(h.ctx, pool))

	poolReconciler := &devicewarmpoolctrl.DeviceWarmPoolReconciler{
		Client:    h.base,
		APIReader: h.base,
		Scheme:    h.base.Scheme(),
	}
	_, err := poolReconciler.Reconcile(h.ctx, ctrl.Request{Namespace: testNamespace, Name: testWarmPoolName})
	require.NoError(t, err)

	var pods corev1.PodList
	require.NoError(t, h.base.List(h.ctx, &pods, client.InNamespace(testNamespace)))
	require.Len(t, pods.Items, int(replicas))

	ready := make([]*corev1.Pod, 0, len(pods.Items))
	for i := range pods.Items {
		h.markPodReady(pods.Items[i].Name, fmt.Sprintf("192.0.2.%d", 88+i))
		ready = append(ready, h.pod(pods.Items[i].Name))
	}

	return ready
}

func TestDeviceReconcilerWarmClaim(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// Warm Pods mount a pool-created internal-token Secret, NOT the adopting
	// Device's cold-boot internal-token Secret. Previously, tryAdoptWarmPod
	// called Resume with the cold-boot token (auth failure), never transferred
	// Secret ownership (leaving it to be deleted with the pool), and swallowed
	// Resume errors.
	//
	// Claiming now transfers Secret ownership to the Device, reads the Pod's
	// mounted warm Secret token for Resume, and returns Resume errors without
	// falling back to a duplicate cold Pod.
	t.Run("transfers warm Secret ownership, uses warm token for Resume, and propagates Resume errors", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-adopt-retry")
		dev.Spec.WarmPoolName = testWarmPoolName
		lc := &fakeLifecycleClient{
			resumeErr: errors.New("transient rpc timeout"),
		}
		h := newHarness(t, []client.Object{sampleDeviceDefinition()}, withLifecycle(lc))
		warmPod := newWarmPool(t, h)

		warmSecretName := deviceobj.WarmPodInternalTokenSecretName(warmPod)
		require.NotEmpty(t, warmSecretName)

		var warmSecret corev1.Secret
		require.NoError(t, h.base.Get(h.ctx, types.NamespacedName{Namespace: testNamespace, Name: warmSecretName}, &warmSecret))
		expectedWarmToken := string(warmSecret.Data[deviceobj.InternalTokenSecretKey])
		require.NotEmpty(t, expectedWarmToken)

		require.NoError(t, h.base.Create(h.ctx, dev))

		// First pass: the Resume error ends the pass, Phase is kept as Paused,
		// the warm Secret is owned by the Device, and no cold Pod is created.
		_, err := h.reconcile(dev.Name)
		require.ErrorContains(t, err, "resume Device "+dev.Name)
		assert.Equal(t, 1, lc.resumeCalls)
		assert.Equal(t, expectedWarmToken, lc.lastAuthTok)

		afterErr := h.device(dev.Name)
		assert.Equal(t, devicesv1alpha1.DevicePhasePaused, afterErr.Status.Phase)
		assert.Equal(t, warmPod.Name, afterErr.Status.RuntimePodName)

		claimed := h.pod(warmPod.Name)
		assert.True(t, metav1.IsControlledBy(claimed, afterErr))
		assert.Equal(t, deviceobj.WarmPoolStateClaimed, claimed.Labels[deviceobj.LabelWarmPoolState])

		require.NoError(t, h.base.Get(h.ctx, client.ObjectKeyFromObject(&warmSecret), &warmSecret))
		assert.True(t, metav1.IsControlledBy(&warmSecret, afterErr), "warm Secret must be owned by the claiming Device")

		var pods corev1.PodList
		require.NoError(t, h.base.List(h.ctx, &pods, client.InNamespace(testNamespace)))
		assert.Len(t, pods.Items, 1, "must not cold-boot a duplicate Pod when Resume fails after the claim")

		// Second pass: Resume is retried and Phase becomes Running.
		lc.mu.Lock()
		lc.resumeErr = nil
		lc.mu.Unlock()

		h.mustReconcile(dev.Name)
		assert.Equal(t, 2, lc.resumeCalls, "Resume must be retried on the pass after a failed warm Resume")
		assert.Equal(t, lc.openCalls, lc.closeCalls)
		assert.Equal(t, expectedWarmToken, lc.lastAuthTok)

		updated := h.device(dev.Name)
		assert.Equal(t, warmPod.Name, updated.Status.RuntimePodName)
		assert.Equal(t, devicesv1alpha1.DevicePhaseRunning, updated.Status.Phase)
		assert.NotNil(t, updated.Status.Runtime, "a claimed Pod records its Resolved Runtime")
	})

	t.Run("bypasses warm pool when Device specifies sidecars", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-sidecar")
		dev.Spec.WarmPoolName = testWarmPoolName
		dev.Spec.Sidecars = []corev1.Container{
			{
				Name:  "gateway-connector",
				Image: "registry.example.com/platform/connector:latest",
			},
		}
		h := newHarness(t, []client.Object{sampleDeviceDefinition()})
		warmPod := newWarmPool(t, h)
		require.NoError(t, h.base.Create(h.ctx, dev))

		h.mustReconcile(dev.Name)

		updated := h.device(dev.Name)
		assert.Equal(t, deviceobj.DevicePodName(dev.Name), updated.Status.RuntimePodName)
		assert.Equal(t, deviceobj.DeviceStatePVCName(dev.Name), updated.Status.StateVolumeClaimName)

		untouched := h.pod(warmPod.Name)
		assert.Equal(t, deviceobj.WarmPoolStateAvailable, untouched.Labels[deviceobj.LabelWarmPoolState])
		assert.False(t, metav1.IsControlledBy(untouched, updated))
	})

	// ROOT CAUSE:
	//
	// ensureAdoptedWarmResourcesOwned previously called scope.Adopt on any PVC
	// or internal-token Secret referenced by a Pod without verifying that the
	// Pod carried warm-pool provenance and that the target resource was
	// controlled by the expected DeviceWarmPool, allowing adoption to steal
	// resources controlled by unrelated owners.
	//
	// Adoption now verifies warm-pool provenance and controller ownership
	// (Kind=DeviceWarmPool matching the Pod's warmpool label) before adopting.
	t.Run("rejects adopting warm companion PVC or Secret controlled by an unrelated owner", func(t *testing.T) {
		t.Parallel()

		otherDev := sampleDevice("duo-other")
		dev := sampleDevice("duo-adopt-guard")
		foreignPVC := &corev1.PersistentVolumeClaim{
			Name:      "foreign-pvc",
			Namespace: testNamespace,
		}
		foreignSecret := &corev1.Secret{
			Name:      "foreign-internal-token",
			Namespace: testNamespace,
			Type:      corev1.SecretTypeOpaque,
			Data: map[string][]byte{
				deviceobj.InternalTokenSecretKey: []byte("foreign-secret"),
			},
		}
		claimedPod := &corev1.Pod{
			Name:      "warm-claimed-pod",
			Namespace: testNamespace,
			Labels: map[string]string{
				deviceobj.LabelDeviceName:    dev.Name,
				deviceobj.LabelWarmPoolName:  testWarmPoolName,
				deviceobj.LabelWarmPoolState: deviceobj.WarmPoolStateClaimed,
			},
			Annotations: map[string]string{
				deviceobj.AnnotationWarmPoolPVC:                 foreignPVC.Name,
				deviceobj.AnnotationWarmPoolInternalTokenSecret: foreignSecret.Name,
			},
		}
		dev.Status.RuntimePodName = claimedPod.Name
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), otherDev, dev})

		scheme := h.base.Scheme()
		require.NoError(t, controllerutil.SetControllerReference(otherDev, foreignPVC, scheme))
		require.NoError(t, h.base.Create(h.ctx, foreignPVC))
		require.NoError(t, controllerutil.SetControllerReference(otherDev, foreignSecret, scheme))
		require.NoError(t, h.base.Create(h.ctx, foreignSecret))
		require.NoError(t, controllerutil.SetControllerReference(dev, claimedPod, scheme))
		require.NoError(t, h.base.Create(h.ctx, claimedPod))
		h.markPodReady(claimedPod.Name, "10.0.0.99")

		_, err := h.reconcile(dev.Name)
		require.ErrorContains(t, err, "refusing to adopt PVC")

		var checkPVC corev1.PersistentVolumeClaim
		require.NoError(t, h.base.Get(h.ctx, client.ObjectKeyFromObject(foreignPVC), &checkPVC))
		assert.True(t, metav1.IsControlledBy(&checkPVC, otherDev), "foreign PVC must remain owned by original controller")

		storage := condition(h.device(dev.Name), devicesv1alpha1.DeviceConditionStorageReady)
		require.NotNil(t, storage)
		assert.Equal(t, reasonWarmClaimRefused, storage.Reason)

		// Hand the PVC to the Device so the Secret check is reached.
		checkPVC.OwnerReferences = nil
		require.NoError(t, controllerutil.SetControllerReference(dev, &checkPVC, scheme))
		require.NoError(t, h.base.Update(h.ctx, &checkPVC))

		_, err = h.reconcile(dev.Name)
		require.ErrorContains(t, err, "refusing to adopt Secret")

		var checkSec corev1.Secret
		require.NoError(t, h.base.Get(h.ctx, client.ObjectKeyFromObject(foreignSecret), &checkSec))
		assert.True(t, metav1.IsControlledBy(&checkSec, otherDev), "foreign Secret must remain owned by original controller")
	})
}
