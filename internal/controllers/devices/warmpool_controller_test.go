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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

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

		def.Spec.Defaults.RuntimeClassName = new("simulator")
		runtimeDef := k8stest.AcceptRuntimeDefinition(&configsv1alpha1.RuntimeDefinition{
			Name: "placement",
			Spec: configsv1alpha1.RuntimeDefinitionSpec{
				Match: configsv1alpha1.RuntimeDefinitionMatch{
					RuntimeClasses: []string{"simulator"},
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
				deviceobj.LabelWarmPoolName: testWarmPoolName,
				labelWarmPoolState:          warmPoolStateAvailable,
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

		lc := &fakeLifecycleClient{}
		devReconciler := &DeviceReconciler{
			Client:             fakeClient,
			APIReader:          fakeClient,
			Scheme:             fakeClient.Scheme(),
			NewLifecycleClient: lc.open,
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

		// Verify DeviceDefinition edit triggers rollover of remaining unclaimed warm Pod, PVC, and Secret.
		def.Spec.Driver.X86Sim.Fidelity = devicedef.FidelityHigh
		require.NoError(t, fakeClient.Update(ctx, def))

		_, err = poolReconciler.Reconcile(ctx, poolReq)
		require.NoError(t, err)

		var afterRollover corev1.PodList
		require.NoError(t, fakeClient.List(ctx, &afterRollover,
			client.InNamespace(testNamespace),
			client.MatchingLabels{
				deviceobj.LabelWarmPoolName: testWarmPoolName,
				labelWarmPoolState:          warmPoolStateAvailable,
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

	t.Run("bypasses warm pool when Device specifies sidecars", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		def := sampleDeviceDefinition()
		pool := &devicesv1alpha1.DeviceWarmPool{
			Name:       testWarmPoolName,
			Namespace:  testNamespace,
			UID:        types.UID("warmpool-uid-2"),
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
			Client:             fakeClient,
			APIReader:          fakeClient,
			Scheme:             fakeClient.Scheme(),
			NewLifecycleClient: new(fakeLifecycleClient).open,
		}
		_, err = devReconciler.Reconcile(ctx, ctrl.Request{
			Namespace: testNamespace, Name: testDeviceSidecar,
		})
		require.NoError(t, err)

		var updated devicesv1alpha1.Device
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: testDeviceSidecar}, &updated))
		assert.NotEqual(t, warmPod.Name, updated.Status.RuntimePodName, "Device with sidecars must bypass DeviceWarmPool")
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
	// warmPoolStore.deleteReplica now verifies metav1.IsControlledBy(obj, pool)
	// before deleting companion PVCs and Secrets.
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
		sec.OwnerReferences = nil
		require.NoError(t, controllerutil.SetControllerReference(dev, &sec, fakeClient.Scheme()))
		require.NoError(t, fakeClient.Update(ctx, &sec))

		kube := reconcilex.NewKube(fakeClient, reconcilex.WithLiveReader(fakeClient), reconcilex.WithScheme(fakeClient.Scheme()))
		store := warmPoolStore{kube: kube}
		require.NoError(t, store.deleteReplica(ctx, pool, warmPod))

		// Adopted PVC and Secret MUST still exist.
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: pvcName}, &corev1.PersistentVolumeClaim{}))
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: secName}, &corev1.Secret{}))
	})
}
