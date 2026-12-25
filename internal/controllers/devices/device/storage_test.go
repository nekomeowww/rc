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
	"fmt"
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
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	devicewarmpoolctrl "github.com/nekomeowww/rc/internal/controllers/devices/devicewarmpool"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
)

func TestDeviceSuspendStorage(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// RuntimeReady needed StorageReady also to suspend. A terminating state
	// PVC makes StorageReady unhealthy, and the PVC protection finalizer
	// keeps the PVC until no Pod mounts it. A suspend request on a Device
	// whose PVC was deleted therefore waited for the PVC while the PVC
	// waited for the Pod, and neither finished.
	//
	// Suspension no longer waits for healthy storage; only starting and
	// running the guest does.
	t.Run("deletes the Pod of a Device whose state PVC is terminating", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-suspend-pvc")
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), dev})
		running := runningDevice(t, h, dev.Name)

		var pvc corev1.PersistentVolumeClaim
		require.NoError(t, h.base.Get(h.ctx, client.ObjectKey{Namespace: testNamespace, Name: running.Status.StateVolumeClaimName}, &pvc))
		// NOTICE: the API server adds kubernetes.io/pvc-protection to every
		// PVC; the fake client does not, so the test adds it.
		pvc.Finalizers = append(pvc.Finalizers, "kubernetes.io/pvc-protection")
		require.NoError(t, h.base.Update(h.ctx, &pvc))
		require.NoError(t, h.base.Delete(h.ctx, &pvc))

		h.updateSpec(dev.Name, func(d *devicesv1alpha1.Device) {
			d.Spec.DesiredState = devicesv1alpha1.DeviceDesiredStateSuspended
		})
		h.mustReconcile(dev.Name)

		err := h.base.Get(h.ctx, client.ObjectKey{Namespace: testNamespace, Name: running.Status.RuntimePodName}, new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "the Pod that holds the PVC is deleted")
	})
}

func TestDeviceSuspendedWarmClaim(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// claimStorage ran whatever spec.desiredState said. A Device created
	// Suspended claimed a warm replica, and RuntimeReady deleted its Pod in
	// the same pass: the pool lost a replica it had to rebuild, and the
	// Device recorded the replica's PVC, so it could not claim a warm Pod
	// when it resumed.
	//
	// A suspended Device without storage now waits for its resume, which
	// claims a replica or creates its own PVC then.
	t.Run("leaves warm replicas to the pool until the Device resumes", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-suspended-warm")
		dev.Spec.WarmPoolName = testWarmPoolName
		dev.Spec.DesiredState = devicesv1alpha1.DeviceDesiredStateSuspended
		h := newHarness(t, []client.Object{sampleDeviceDefinition()})
		warmPod := newWarmPool(t, h)
		require.NoError(t, h.base.Create(h.ctx, dev))

		h.mustReconcile(dev.Name)
		h.mustReconcile(dev.Name)

		suspended := h.device(dev.Name)
		assert.Equal(t, devicesv1alpha1.DevicePhaseSuspended, suspended.Status.Phase)
		assert.Empty(t, suspended.Status.StateVolumeClaimName, "no storage is taken while suspended")
		assert.False(t, metav1.IsControlledBy(h.pod(warmPod.Name), suspended), "the warm Pod stays in the pool")

		h.updateSpec(dev.Name, func(d *devicesv1alpha1.Device) {
			d.Spec.DesiredState = devicesv1alpha1.DeviceDesiredStateRunning
		})
		h.mustReconcile(dev.Name)

		resumed := h.device(dev.Name)
		assert.True(t, metav1.IsControlledBy(h.pod(warmPod.Name), resumed), "the resume claims the warm Pod")
		assert.Equal(t, warmPod.Name, resumed.Status.RuntimePodName)
	})
}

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
		Client:      h.base,
		APIReader:   h.base,
		Scheme:      h.base.Scheme(),
		RCKubeImage: h.r.RCKubeImage,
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

func TestDeviceWarmClaimManifest(t *testing.T) {
	t.Parallel()

	t.Run("claims a warm Pod that runs the device Module", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-manifest")
		dev.Spec.WarmPoolName = testWarmPoolName
		h := newHarness(t, []client.Object{sampleDeviceDefinition()})
		h.r.RCKubeImage = testRCKubeImage
		warmPod := newWarmPool(t, h)
		require.NoError(t, h.base.Create(h.ctx, dev))

		h.mustReconcile(dev.Name)

		assert.Equal(t, warmPod.Name, h.device(dev.Name).Status.RuntimePodName)
	})

	t.Run("does not claim a warm Pod rendered before the device Module", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-serve-device")
		dev.Spec.WarmPoolName = testWarmPoolName
		h := newHarness(t, []client.Object{sampleDeviceDefinition()})
		h.r.RCKubeImage = testRCKubeImage
		warmPod := newWarmPool(t, h)

		// A Pod of an older manager ran serve-device with the same pool key.
		old := h.pod(warmPod.Name)
		old.Spec.Containers[0].Command = []string{deviceobj.RcKubeMountPath + "/rc-kube", "serve-device", "--auto-start"}
		old.Spec.Containers[0].Args = nil
		require.NoError(t, h.base.Update(h.ctx, old))
		require.NoError(t, h.base.Create(h.ctx, dev))

		h.mustReconcile(dev.Name)

		assert.Empty(t, claimedBy(t, h, h.device(dev.Name)))
		assert.Equal(t, deviceobj.DeviceStatePVCName(dev.Name), h.device(dev.Name).Status.StateVolumeClaimName)
	})
}

// testRCKubeImage makes the Device Pods run the device Module.
const testRCKubeImage = "registry.example.com/rc/rc-kube:test"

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
