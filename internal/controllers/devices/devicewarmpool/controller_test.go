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

package devicewarmpoolctrl

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	configobj "github.com/nekomeowww/rc/internal/objects/configs"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func TestController(t *testing.T) {
	t.Parallel()

	ctl, err := newController(new(DeviceWarmPoolReconciler))
	require.NoError(t, err)
	require.NoError(t, ctl.Validate())
}

// poolHarness runs one DeviceWarmPool against a fake API server. The
// reconciler reads Pods through a cache that can lag, and counts cached and
// uncached calls apart.
type poolHarness struct {
	t      *testing.T
	pool   *devicesv1alpha1.DeviceWarmPool
	server client.WithWatch
	stale  *k8stest.StalePods
	cached *k8stest.CallCounter
	live   *k8stest.CallCounter
	r      *DeviceWarmPoolReconciler
}

func newPoolHarness(t *testing.T, replicas int32, objs ...client.Object) *poolHarness {
	t.Helper()

	pool := &devicesv1alpha1.DeviceWarmPool{
		Name:       testWarmPoolName,
		Namespace:  testNamespace,
		UID:        "pool-uid",
		Generation: 1,
		Spec: devicesv1alpha1.DeviceWarmPoolSpec{
			DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{Name: sampleDeviceDefinition().Name},
			Replicas:      replicas,
		},
	}

	server := k8stest.NewFakeClientBuilder(t, append([]client.Object{pool}, objs...)...).
		WithStatusSubresource(pool).
		Build()

	h := &poolHarness{
		t:      t,
		pool:   pool,
		server: server,
		stale:  k8stest.NewStalePods(server),
		cached: k8stest.NewCallCounter(),
		live:   k8stest.NewCallCounter(),
	}
	h.r = &DeviceWarmPoolReconciler{
		Client:    h.cached.Wrap(h.stale.Client()),
		APIReader: h.live.Wrap(server),
		Scheme:    server.Scheme(),
	}

	return h
}

func (h *poolHarness) reconcile() ctrl.Result {
	h.t.Helper()

	res, err := h.r.Reconcile(h.t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(h.pool)})
	require.NoError(h.t, err)

	return res
}

func (h *poolHarness) current() *devicesv1alpha1.DeviceWarmPool {
	h.t.Helper()

	pool := new(devicesv1alpha1.DeviceWarmPool)
	require.NoError(h.t, h.server.Get(h.t.Context(), client.ObjectKeyFromObject(h.pool), pool))

	return pool
}

func (h *poolHarness) condition(condType string) metav1.Condition {
	h.t.Helper()

	cond := meta.FindStatusCondition(h.current().Status.Conditions, condType)
	require.NotNil(h.t, cond, "condition %s", condType)

	return *cond
}

func (h *poolHarness) availablePods() []corev1.Pod {
	h.t.Helper()

	var list corev1.PodList
	require.NoError(h.t, h.server.List(h.t.Context(), &list, client.MatchingLabels{
		deviceobj.LabelWarmPoolName:  h.pool.Name,
		deviceobj.LabelWarmPoolState: deviceobj.WarmPoolStateAvailable,
	}))

	return list.Items
}

func (h *poolHarness) markReady() {
	h.t.Helper()

	for _, pod := range h.availablePods() {
		pod.Status.Phase = corev1.PodRunning
		pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		require.NoError(h.t, h.server.Status().Update(h.t.Context(), &pod))
	}
}

// claim moves pod to a new Device the way the Device controller does.
func (h *poolHarness) claim(pod *corev1.Pod, name string) *devicesv1alpha1.Device {
	h.t.Helper()

	dev := &devicesv1alpha1.Device{
		Name:      name,
		Namespace: testNamespace,
		UID:       types.UID(name + "-uid"),
	}
	require.NoError(h.t, h.server.Create(h.t.Context(), dev))

	claimed := pod.DeepCopy()
	claimed.OwnerReferences = nil
	require.NoError(h.t, controllerutil.SetControllerReference(dev, claimed, h.server.Scheme()))
	claimed.Labels[deviceobj.LabelWarmPoolState] = deviceobj.WarmPoolStateClaimed
	claimed.Labels[deviceobj.LabelDeviceName] = dev.Name
	require.NoError(h.t, h.server.Update(h.t.Context(), claimed))

	return dev
}

func TestDeviceWarmPoolConditions(t *testing.T) {
	t.Parallel()

	t.Run("reports a missing DeviceDefinition and creates nothing", func(t *testing.T) {
		t.Parallel()

		h := newPoolHarness(t, 1)
		h.reconcile()

		definition := h.condition(devicesv1alpha1.DeviceWarmPoolConditionDefinitionResolved)
		assert.Equal(t, metav1.ConditionFalse, definition.Status)
		assert.Equal(t, deviceobj.ReasonDefinitionNotFound, definition.Reason)

		runtime := h.condition(devicesv1alpha1.DeviceWarmPoolConditionRuntimeResolved)
		assert.Equal(t, "Blocked", runtime.Reason)

		assert.Equal(t, deviceobj.ReasonDefinitionNotFound, h.condition(devicesv1alpha1.DeviceConditionReady).Reason)
		assert.Empty(t, h.availablePods())
	})

	t.Run("reports Warming until the replicas are Ready", func(t *testing.T) {
		t.Parallel()

		h := newPoolHarness(t, 2, sampleDeviceDefinition())
		h.reconcile()

		assert.Equal(t, metav1.ConditionTrue, h.condition(devicesv1alpha1.DeviceWarmPoolConditionDefinitionResolved).Status)

		resolved := h.condition(devicesv1alpha1.DeviceWarmPoolConditionRuntimeResolved)
		assert.Equal(t, metav1.ConditionTrue, resolved.Status)
		assert.Equal(t, "Warm Pods use the RuntimeClass preset", resolved.Message)

		replicas := h.condition(devicesv1alpha1.DeviceWarmPoolConditionReplicasReady)
		assert.Equal(t, reasonWarming, replicas.Reason)
		assert.Equal(t, "0/2 warm replicas ready", replicas.Message)

		h.markReady()
		h.reconcile()

		pool := h.current()
		assert.Equal(t, int32(2), pool.Status.TotalReplicas)
		assert.Equal(t, int32(2), pool.Status.ReadyReplicas)
		assert.Equal(t, int64(1), pool.Status.ObservedGeneration)
		assert.Equal(t, metav1.ConditionTrue, h.condition(devicesv1alpha1.DeviceConditionReady).Status)
	})

	t.Run("reports a runtime rejection and still drains surplus replicas", func(t *testing.T) {
		t.Parallel()

		def := sampleDeviceDefinition()
		def.Spec.Defaults.RuntimeClassName = new(testRuntimeClass)
		h := newPoolHarness(t, 1, def)
		h.reconcile()
		require.Len(t, h.availablePods(), 1)

		// Two definitions tie at the top priority, so the resolver rejects.
		for _, name := range []string{"tie-a", "tie-b"} {
			require.NoError(t, h.server.Create(t.Context(), k8stest.AcceptRuntimeDefinition(&configsv1alpha1.RuntimeDefinition{
				Name: name,
				Spec: configsv1alpha1.RuntimeDefinitionSpec{
					Match: configsv1alpha1.RuntimeDefinitionMatch{RuntimeClasses: []string{testRuntimeClass}},
				},
			})))
		}

		scaled := h.current()
		scaled.Spec.Replicas = 0
		require.NoError(t, h.server.Update(t.Context(), scaled))

		h.reconcile()

		resolved := h.condition(devicesv1alpha1.DeviceWarmPoolConditionRuntimeResolved)
		assert.Equal(t, metav1.ConditionFalse, resolved.Status)
		assert.Equal(t, "RuntimeDefinitionTie", resolved.Reason)
		assert.Empty(t, h.availablePods(), "scale-down runs while the runtime is rejected")
	})
}

func TestDeviceWarmPoolCallBudget(t *testing.T) {
	t.Parallel()

	h := newPoolHarness(t, 2, sampleDeviceDefinition())
	h.reconcile()
	h.markReady()
	h.reconcile()
	require.Equal(t, metav1.ConditionTrue, h.condition(devicesv1alpha1.DeviceConditionReady).Status)

	h.cached.Reset()
	h.live.Reset()

	res := h.reconcile()

	cached := h.cached.Snapshot()

	assert.Equal(t, ctrl.Result{}, res, "no requeue in the steady state")
	assert.Zero(t, cached.ObjectWrites(), "object writes")
	assert.Zero(t, cached.StatusWrites(), "status writes")
	assert.Equal(t, k8stest.CallCounts{}, h.live.Snapshot(), "uncached calls")
	// The pool, the DeviceDefinition, the available Pods, and the
	// RuntimeDefinitions.
	assert.Equal(t, k8stest.CallCounts{Gets: 2, Lists: 2}, cached)
}

func TestDeviceWarmPoolStaleCache(t *testing.T) {
	t.Parallel()

	t.Run("creates each missing replica once while the cache lags", func(t *testing.T) {
		t.Parallel()

		h := newPoolHarness(t, 2, sampleDeviceDefinition())
		h.stale.Freeze(t)

		for range 3 {
			h.reconcile()
		}

		assert.Len(t, h.availablePods(), 2)

		var pvcs corev1.PersistentVolumeClaimList
		require.NoError(t, h.server.List(t.Context(), &pvcs))
		assert.Len(t, pvcs.Items, 2, "one state PVC per replica")
	})

	// ROOT CAUSE:
	//
	// The pool lists available warm Pods from the cache, which can still
	// show a Pod that a Device claimed a moment ago. Deleting it then would
	// remove the claimed Pod under the Device.
	//
	// DeleteUnchanged locks the delete on the resourceVersion the pass read,
	// so the claim wins.
	t.Run("does not delete a warm Pod that a Device claimed after the read", func(t *testing.T) {
		t.Parallel()

		h := newPoolHarness(t, 1, sampleDeviceDefinition())
		h.reconcile()

		pods := h.availablePods()
		require.Len(t, pods, 1)

		h.stale.Freeze(t)
		dev := h.claim(&pods[0], "claimer")

		scaled := h.current()
		scaled.Spec.Replicas = 0
		require.NoError(t, h.server.Update(t.Context(), scaled))

		h.reconcile()

		var pod corev1.Pod
		require.NoError(t, h.server.Get(t.Context(), client.ObjectKeyFromObject(&pods[0]), &pod))
		assert.Nil(t, pod.DeletionTimestamp)
		assert.True(t, metav1.IsControlledBy(&pod, dev))
	})
}

func TestDeviceWarmPoolRecycle(t *testing.T) {
	t.Parallel()

	for _, policy := range []configsv1alpha1.RuntimeDefinitionUpdatePolicy{
		configsv1alpha1.RuntimeDefinitionUpdatePolicyPin,
		configsv1alpha1.RuntimeDefinitionUpdatePolicyReplaceWhenIdle,
	} {
		t.Run("replaces idle replicas of an older plan and keeps claimed Pods under "+string(policy), func(t *testing.T) {
			t.Parallel()

			def := sampleDeviceDefinition()
			def.Spec.Defaults.RuntimeClassName = new(testRuntimeClass)
			h := newPoolHarness(t, 1, def)
			h.reconcile()
			h.markReady()

			claimed := h.availablePods()
			require.Len(t, claimed, 1)

			dev := h.claim(&claimed[0], "runner")

			h.reconcile()

			idle := h.availablePods()
			require.Len(t, idle, 1, "the pool replenishes after the claim")

			require.NoError(t, h.server.Create(t.Context(), k8stest.AcceptRuntimeDefinition(&configsv1alpha1.RuntimeDefinition{
				Name: "new-placement",
				Spec: configsv1alpha1.RuntimeDefinitionSpec{
					Match:        configsv1alpha1.RuntimeDefinitionMatch{RuntimeClasses: []string{testRuntimeClass}},
					UpdatePolicy: policy,
					Pod:          &runtimedef.PodRequirements{NodeSelector: map[string]string{"hardware": "new"}},
				},
			})))

			h.reconcile()

			replaced := h.availablePods()
			require.Len(t, replaced, 1)
			assert.NotEqual(t, idle[0].Name, replaced[0].Name, "the idle replica of the older plan is replaced")
			assert.Equal(t, "new", replaced[0].Spec.NodeSelector["hardware"])

			err := h.server.Get(t.Context(), client.ObjectKeyFromObject(&idle[0]), new(corev1.Pod))
			assert.True(t, apierrors.IsNotFound(err))

			var running corev1.Pod
			require.NoError(t, h.server.Get(t.Context(), client.ObjectKeyFromObject(&claimed[0]), &running))
			assert.Nil(t, running.DeletionTimestamp, "the claimed Pod is the Device's")
			assert.True(t, metav1.IsControlledBy(&running, dev))
		})
	}
}

func TestDeviceWarmPoolReconciler(t *testing.T) {
	t.Parallel()

	t.Run("scales replicas, supports Device adoption, and rolls over stale replicas including Secrets", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		def := sampleDeviceDefinition()
		pool := &devicesv1alpha1.DeviceWarmPool{
			Name:       testWarmPoolName,
			Namespace:  testNamespace,
			UID:        types.UID("warmpool-uid-1"),
			Generation: 1,
			Spec: devicesv1alpha1.DeviceWarmPoolSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
					Name: def.Name,
				},
				Replicas:       2,
				PauseWhenReady: ptr.To(true),
			},
		}

		def.Spec.Defaults.RuntimeClassName = new(testRuntimeClass)
		runtimeDef := k8stest.AcceptRuntimeDefinition(&configsv1alpha1.RuntimeDefinition{
			Name: "placement",
			Spec: configsv1alpha1.RuntimeDefinitionSpec{
				Match: configsv1alpha1.RuntimeDefinitionMatch{
					RuntimeClasses: []string{testRuntimeClass},
					Namespaces:     []string{testNamespace},
				},
				Pod: &runtimedef.PodRequirements{NodeSelector: map[string]string{"hardware": "sim"}},
			},
		})
		fakeClient := k8stest.NewFakeClient(t, def, pool, runtimeDef)
		poolReconciler := &DeviceWarmPoolReconciler{
			Client:    fakeClient,
			APIReader: fakeClient,
			Scheme:    fakeClient.Scheme(),
		}

		poolReq := ctrl.Request{Namespace: testNamespace, Name: testWarmPoolName}
		_, err := poolReconciler.Reconcile(ctx, poolReq)
		require.NoError(t, err)

		var podList corev1.PodList
		require.NoError(t, fakeClient.List(ctx, &podList,
			client.InNamespace(testNamespace),
			client.MatchingLabels{
				deviceobj.LabelWarmPoolName:  testWarmPoolName,
				deviceobj.LabelWarmPoolState: deviceobj.WarmPoolStateAvailable,
			},
		))
		require.Len(t, podList.Items, 2)

		// Mark first warm Pod Ready so a Device can claim it.
		warmPod := &podList.Items[0]
		assert.Equal(t, "sim", warmPod.Spec.NodeSelector["hardware"])
		warmPVCName := deviceobj.WarmPodPVCName(warmPod)
		warmPod.Status.Phase = corev1.PodRunning
		warmPod.Status.PodIP = "10.0.0.99"
		warmPod.Status.Conditions = []corev1.PodCondition{
			{
				Type:   corev1.PodReady,
				Status: corev1.ConditionTrue,
			},
		}
		require.NoError(t, fakeClient.Status().Update(ctx, warmPod))

		stalePod := &podList.Items[1]
		stalePVCName := deviceobj.WarmPodPVCName(stalePod)
		staleSecretName := deviceobj.WarmPodInternalTokenSecretName(stalePod)

		// Create a matching Device that claims from duo-warm.
		dev := &devicesv1alpha1.Device{
			Name:       testDeviceFast,
			Namespace:  testNamespace,
			UID:        types.UID("dev-fast-uid"),
			Generation: 1,
			Spec: devicesv1alpha1.DeviceSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
					Name: def.Name,
				},
				WarmPoolName: testWarmPoolName,
			},
		}
		require.NoError(t, fakeClient.Create(ctx, dev))

		// Claim the warm Pod the way the Device controller does (see
		// internal/controllers/devices/device, which tests the claim itself).
		require.NoError(t, fakeClient.Get(ctx, client.ObjectKeyFromObject(warmPod), warmPod))
		warmPod.OwnerReferences = nil
		require.NoError(t, controllerutil.SetControllerReference(dev, warmPod, fakeClient.Scheme()))
		warmPod.Labels[deviceobj.LabelWarmPoolState] = deviceobj.WarmPoolStateClaimed
		warmPod.Labels[deviceobj.LabelDeviceName] = dev.Name
		require.NoError(t, fakeClient.Update(ctx, warmPod))
		assert.NotEmpty(t, warmPVCName)

		// Verify DeviceDefinition edit triggers rollover of remaining unclaimed warm Pod, PVC, and Secret.
		def.Spec.Driver.X86Sim.Fidelity = devicedef.FidelityHigh
		require.NoError(t, fakeClient.Update(ctx, def))

		_, err = poolReconciler.Reconcile(ctx, poolReq)
		require.NoError(t, err)

		var afterRollover corev1.PodList
		require.NoError(t, fakeClient.List(ctx, &afterRollover,
			client.InNamespace(testNamespace),
			client.MatchingLabels{
				deviceobj.LabelWarmPoolName:  testWarmPoolName,
				deviceobj.LabelWarmPoolState: deviceobj.WarmPoolStateAvailable,
			},
		))
		assert.Len(t, afterRollover.Items, 2, "pool should replenish back to 2 fresh replicas after rollover")

		for _, p := range afterRollover.Items {
			assert.NotEqual(t, stalePod.Name, p.Name, "stale warm Pod should have been replaced")
		}

		err = fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: stalePVCName}, &corev1.PersistentVolumeClaim{})
		assert.True(t, apierrors.IsNotFound(err), "stale warm PVC should be deleted on rollover")

		err = fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: staleSecretName}, &corev1.Secret{})
		assert.True(t, apierrors.IsNotFound(err), "stale warm Secret should be deleted on rollover")
	})

	// ROOT CAUSE:
	//
	// DeviceWarmPoolReconciler previously counted terminal (PodFailed) warm Pods
	// as active replicas, preventing the pool from replenishing crashed standby
	// Pods.
	//
	// Filtering out conditions.IsPodTerminal recycles crashed warm Pods along
	// with their PVC and Secret and creates a fresh replacement.
	t.Run("recycles terminal warm Pods", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		def := sampleDeviceDefinition()
		pool := &devicesv1alpha1.DeviceWarmPool{
			Name:       "duo-warm-crash",
			Namespace:  testNamespace,
			UID:        types.UID("warmpool-uid-3"),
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
			Client:    fakeClient,
			APIReader: fakeClient,
			Scheme:    fakeClient.Scheme(),
		}
		req := ctrl.Request{Namespace: testNamespace, Name: pool.Name}

		_, err := poolReconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		var pods corev1.PodList
		require.NoError(t, fakeClient.List(ctx, &pods, client.InNamespace(testNamespace)))
		require.Len(t, pods.Items, 1)

		crashedPod := pods.Items[0]
		crashedPod.Status.Phase = corev1.PodFailed
		require.NoError(t, fakeClient.Status().Update(ctx, &crashedPod))

		_, err = poolReconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		var after corev1.PodList
		require.NoError(t, fakeClient.List(ctx, &after, client.InNamespace(testNamespace)))
		require.Len(t, after.Items, 1)
		assert.NotEqual(t, crashedPod.Name, after.Items[0].Name, "terminal warm Pod should be recycled")
	})

	// ROOT CAUSE:
	//
	// deleteWarmReplica previously deleted warm PVCs unconditionally without
	// checking metav1.IsControlledBy(obj, pool) or ResourceVersion preconditions,
	// risking deletion of resources concurrently adopted by a Device.
	//
	// deleteReplica now verifies metav1.IsControlledBy(obj, pool) before
	// deleting companion PVCs and Secrets.
	t.Run("does not delete warm PVC or Secret already adopted by a Device", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		def := sampleDeviceDefinition()
		pool := &devicesv1alpha1.DeviceWarmPool{
			Name:       "duo-warm-guard",
			Namespace:  testNamespace,
			UID:        types.UID("warmpool-uid-4"),
			Generation: 1,
			Spec: devicesv1alpha1.DeviceWarmPoolSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
					Name: def.Name,
				},
				Replicas: 1,
			},
		}
		dev := &devicesv1alpha1.Device{
			Name:      "adopting-dev",
			Namespace: testNamespace,
			UID:       types.UID("adopting-dev-uid"),
		}

		fakeClient := k8stest.NewFakeClient(t, def, pool, dev)
		poolReconciler := &DeviceWarmPoolReconciler{
			Client:    fakeClient,
			APIReader: fakeClient,
			Scheme:    fakeClient.Scheme(),
		}

		_, err := poolReconciler.Reconcile(ctx, ctrl.Request{
			Namespace: testNamespace, Name: pool.Name,
		})
		require.NoError(t, err)

		var pods corev1.PodList
		require.NoError(t, fakeClient.List(ctx, &pods, client.InNamespace(testNamespace)))
		require.Len(t, pods.Items, 1)

		warmPod := &pods.Items[0]
		pvcName := deviceobj.WarmPodPVCName(warmPod)
		secName := deviceobj.WarmPodInternalTokenSecretName(warmPod)

		// Transfer PVC and Secret ownership to dev as if adoption is in flight.
		var pvc corev1.PersistentVolumeClaim
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: pvcName}, &pvc))
		pvc.OwnerReferences = nil
		require.NoError(t, controllerutil.SetControllerReference(dev, &pvc, fakeClient.Scheme()))
		require.NoError(t, fakeClient.Update(ctx, &pvc))

		var sec corev1.Secret
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: secName}, &sec))
		assert.Equal(t, configobj.SecretConsumerDevices, sec.Labels[metadata.LabelSecretConsumer], "the label-filtered cache must hold the warm token Secret")
		sec.OwnerReferences = nil
		require.NoError(t, controllerutil.SetControllerReference(dev, &sec, fakeClient.Scheme()))
		require.NoError(t, fakeClient.Update(ctx, &sec))

		// Scale the pool to zero: the warm Pod is surplus and is deleted.
		require.NoError(t, fakeClient.Get(ctx, client.ObjectKeyFromObject(pool), pool))
		pool.Spec.Replicas = 0
		require.NoError(t, fakeClient.Update(ctx, pool))

		_, err = poolReconciler.Reconcile(ctx, ctrl.Request{Namespace: testNamespace, Name: pool.Name})
		require.NoError(t, err)

		err = fakeClient.Get(ctx, client.ObjectKeyFromObject(warmPod), new(corev1.Pod))
		require.True(t, apierrors.IsNotFound(err), "the surplus warm Pod is deleted")

		// Adopted PVC and Secret MUST still exist.
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: pvcName}, &corev1.PersistentVolumeClaim{}))
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: secName}, &corev1.Secret{}))
	})
}
