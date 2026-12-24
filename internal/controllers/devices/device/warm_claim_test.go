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
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
)

// claimedBy returns the Pods of the warm pool that dev controls, as the
// server holds them.
func claimedBy(t *testing.T, h *harness, dev *devicesv1alpha1.Device) []corev1.Pod {
	t.Helper()

	var pods corev1.PodList
	require.NoError(t, h.base.List(h.ctx, &pods, client.MatchingLabels{deviceobj.LabelWarmPoolName: testWarmPoolName}))

	var claimed []corev1.Pod

	for i := range pods.Items {
		if metav1.IsControlledBy(&pods.Items[i], dev) {
			claimed = append(claimed, pods.Items[i])
		}
	}

	return claimed
}

// useStaleCache makes the Device controller read Pods through a cache that
// can lag, and returns it. funcs intercept the lagging client.
func useStaleCache(h *harness, funcs interceptor.Funcs) *k8stest.StalePods {
	stale := k8stest.NewStalePods(h.base)
	h.r.Client = h.cached.Wrap(interceptor.NewClient(stale.Client(), funcs))

	return stale
}

// conflictDeviceStatusOnce fails the first Device status write with a 409.
func conflictDeviceStatusOnce() interceptor.Funcs {
	var conflicted atomic.Bool

	return interceptor.Funcs{
		SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
			if _, isDevice := obj.(*devicesv1alpha1.Device); isDevice && conflicted.CompareAndSwap(false, true) {
				return apierrors.NewConflict(schema.GroupResource{Group: devicesv1alpha1.GroupVersion.Group, Resource: "devices"}, obj.GetName(), errors.New("injected conflict"))
			}

			return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
		},
	}
}

func TestDeviceWarmClaim(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// The Device claimed a warm Pod with Kube.AdoptInto, which records no
	// expectation. When the status write of the claiming pass conflicted,
	// the pass ended with status.runtimePodName unset, and the next pass,
	// reading a cache that still showed the claimed Pod as available, found
	// no Pod of its own and claimed a second replica.
	//
	// The claim now goes through Pass.Adopt, so findPods sees the claimed Pod
	// by label before the cache does.
	t.Run("does not claim a second warm Pod after the claim's status write conflicts", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-claim-conflict")
		dev.Spec.WarmPoolName = testWarmPoolName
		h := newHarness(t, []client.Object{sampleDeviceDefinition()})
		newWarmPoolReplicas(t, h, 2)
		require.NoError(t, h.base.Create(h.ctx, dev))

		stale := useStaleCache(h, conflictDeviceStatusOnce())
		stale.Freeze(t)

		h.mustReconcile(dev.Name)
		require.Empty(t, h.device(dev.Name).Status.RuntimePodName, "the claiming pass lost its status write")
		require.Len(t, claimedBy(t, h, dev), 1)

		h.mustReconcile(dev.Name)

		claimed := claimedBy(t, h, dev)
		require.Len(t, claimed, 1, "the second pass must not claim another replica")

		stale.Thaw()
		h.mustReconcile(dev.Name)

		assert.Equal(t, claimed[0].Name, h.device(dev.Name).Status.RuntimePodName)
		assert.Len(t, claimedBy(t, h, dev), 1)
	})

	t.Run("finishes a claim that crashed right after the claim update", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-claim-crash")
		dev.Spec.WarmPoolName = testWarmPoolName
		h := newHarness(t, []client.Object{sampleDeviceDefinition()})
		newWarmPoolReplicas(t, h, 2)
		require.NoError(t, h.base.Create(h.ctx, dev))

		// The process dies at the first write after the claim: moving the
		// state PVC to the Device.
		crash := errors.New("injected crash")
		crashing := &DeviceReconciler{
			Client: interceptor.NewClient(h.base, interceptor.Funcs{
				Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
					if _, isPVC := obj.(*corev1.PersistentVolumeClaim); isPVC {
						return crash
					}

					return c.Update(ctx, obj, opts...)
				},
			}),
			APIReader:          h.base,
			Scheme:             h.base.Scheme(),
			NewLifecycleClient: h.lc.open,
		}

		_, err := crashing.Reconcile(h.ctx, ctrl.Request{Namespace: testNamespace, Name: dev.Name})
		require.ErrorIs(t, err, crash)
		require.Len(t, claimedBy(t, h, dev), 1)

		claimed := claimedBy(t, h, dev)[0]
		pvcName := deviceobj.WarmPodPVCName(&claimed)

		// A restarted controller has only what the cluster recorded.
		h.mustReconcile(dev.Name)

		updated := h.device(dev.Name)
		assert.Equal(t, claimed.Name, updated.Status.RuntimePodName)
		assert.Equal(t, pvcName, updated.Status.StateVolumeClaimName)
		assert.Len(t, claimedBy(t, h, dev), 1)

		var pvc corev1.PersistentVolumeClaim
		require.NoError(t, h.base.Get(h.ctx, client.ObjectKey{Namespace: testNamespace, Name: pvcName}, &pvc))
		assert.True(t, metav1.IsControlledBy(&pvc, updated))
	})

	t.Run("lets one of two Devices win the last warm Pod", func(t *testing.T) {
		t.Parallel()

		first := sampleDevice("duo-race-first")
		first.Spec.WarmPoolName = testWarmPoolName
		second := sampleDevice("duo-race-second")
		second.Spec.WarmPoolName = testWarmPoolName
		h := newHarness(t, []client.Object{sampleDeviceDefinition()})
		warmPod := newWarmPool(t, h)
		require.NoError(t, h.base.Create(h.ctx, first))
		require.NoError(t, h.base.Create(h.ctx, second))

		// Both Devices see the warm Pod as available.
		stale := useStaleCache(h, interceptor.Funcs{})
		stale.Freeze(t)

		h.mustReconcile(first.Name)
		h.mustReconcile(second.Name)

		stale.Thaw()

		pod := h.pod(warmPod.Name)
		winner := h.device(first.Name)
		assert.True(t, metav1.IsControlledBy(pod, winner))
		assert.Equal(t, warmPod.Name, winner.Status.RuntimePodName)

		loser := h.device(second.Name)
		assert.Empty(t, claimedBy(t, h, loser))
		assert.Equal(t, deviceobj.DeviceStatePVCName(second.Name), loser.Status.StateVolumeClaimName, "the loser falls back to its own state PVC")
	})
}

func TestDeviceWarmClaimOwnership(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// claimWarmPod picked candidates by the pool labels, readiness, the pool
	// key digest, and the PVC annotation, but never checked that the
	// requested DeviceWarmPool controls the Pod. Pass.Adopt replaces the
	// owner references, so a Pod of another controller that carried the same
	// labels and annotations was taken from it.
	//
	// A candidate must now be controlled by the DeviceWarmPool the Device
	// names.
	t.Run("does not claim a Pod the requested DeviceWarmPool does not control", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-foreign-pod")
		dev.Spec.WarmPoolName = testWarmPoolName
		h := newHarness(t, []client.Object{sampleDeviceDefinition()})
		warmPod := newWarmPool(t, h)

		foreign := h.pod(warmPod.Name)
		foreign.OwnerReferences = []metav1.OwnerReference{
			{
				APIVersion: "apps/v1",
				Kind:       "ReplicaSet",
				Name:       "someone-else",
				UID:        types.UID("foreign-uid"),
				Controller: ptr.To(true),
			},
		}
		require.NoError(t, h.base.Update(h.ctx, foreign))
		require.NoError(t, h.base.Create(h.ctx, dev))

		h.mustReconcile(dev.Name)

		pod := h.pod(warmPod.Name)
		owner := metav1.GetControllerOf(pod)
		require.NotNil(t, owner)
		assert.Equal(t, "someone-else", owner.Name, "the foreign Pod keeps its controller")
		assert.Empty(t, claimedBy(t, h, h.device(dev.Name)))
		assert.Equal(t, deviceobj.DeviceStatePVCName(dev.Name), h.device(dev.Name).Status.StateVolumeClaimName)
	})
}

func TestDeviceWarmClaimPaused(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// runRuntime assumed every newly claimed warm Pod was paused and set
	// status.phase to Paused, and pause() skips the Pause RPC when the phase
	// already says Paused. A pool with pauseWhenReady: false keeps its
	// guests running, so a Device claimed from it with desiredState Paused
	// reported Paused and Ready while its guest ran.
	//
	// pause() now always asks the guest to pause in the pass that claimed it.
	t.Run("pauses a running guest claimed from a pool that does not pause when ready", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-claim-paused")
		dev.Spec.WarmPoolName = testWarmPoolName
		dev.Spec.DesiredState = devicesv1alpha1.DeviceDesiredStatePaused
		h := newHarness(t, []client.Object{sampleDeviceDefinition()})
		newWarmPoolWith(t, h, 1, func(pool *devicesv1alpha1.DeviceWarmPool) {
			pool.Spec.PauseWhenReady = ptr.To(false)
		})
		require.NoError(t, h.base.Create(h.ctx, dev))

		h.mustReconcile(dev.Name)

		require.Equal(t, devicesv1alpha1.DevicePhasePaused, h.device(dev.Name).Status.Phase)
		assert.Equal(t, 1, h.lc.pauseCalls, "the claimed guest is asked to pause")
	})
}
