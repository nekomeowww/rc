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
	"context"
	"errors"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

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
	testPoolUID        = "pool-uid"
	testDeviceUID      = "device-uid"
)

// ROOT CAUSE:
// Adoption created cold resources before claiming a warm Pod, then overwrote
// the mounted resource names on the next reconcile. Only the Pod changed owner,
// and suspension looked up the Device name instead of the adopted Pod name.
// Keep the mounted resources and their ownership throughout the Device lifecycle.
func TestDeviceWarmPoolReconcilerAndAdoption(t *testing.T) {
	t.Parallel()

	t.Run("provisions warm Pod with ImageVolume and PAUSE_WHEN_READY env, then adopts it into a claiming Device", func(t *testing.T) {
		t.Parallel()

		def := sampleDefinition()
		pool := &devicesv1alpha1.DeviceWarmPool{
			UID:        testPoolUID,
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
			UID:        testDeviceUID,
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

		var (
			secret corev1.Secret
			pvc    corev1.PersistentVolumeClaim
		)

		require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: testNamespace, Name: updatedDev.Status.AccessTokenSecretName}, &secret))
		require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: testNamespace, Name: updatedDev.Status.StateVolumeClaimName}, &pvc))
		assert.True(t, metav1.IsControlledBy(&secret, &updatedDev), "warm Secret must belong to the adopting Device")
		assert.True(t, metav1.IsControlledBy(&pvc, &updatedDev), "warm PVC must belong to the adopting Device")
		tokenName, pvcName := secret.Name, pvc.Name

		_, err = deviceReconciler.Reconcile(t.Context(), ctrl.Request{Namespace: testNamespace, Name: dev.Name})
		require.NoError(t, err)
		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(dev), &updatedDev))
		assert.Equal(t, tokenName, updatedDev.Status.AccessTokenSecretName, "second reconcile must retain the mounted token")
		assert.Equal(t, pvcName, updatedDev.Status.StateVolumeClaimName, "second reconcile must retain the mounted state")

		var (
			secrets corev1.SecretList
			pvcs    corev1.PersistentVolumeClaimList
		)

		require.NoError(t, c.List(t.Context(), &secrets))
		require.NoError(t, c.List(t.Context(), &pvcs))
		assert.Len(t, secrets.Items, 1, "adoption must not create an unused cold token")
		assert.Len(t, pvcs.Items, 1, "adoption must not create unused cold storage")

		updatedDev.Spec.DesiredState = devicesv1alpha1.DeviceDesiredStateSuspended
		require.NoError(t, c.Update(t.Context(), &updatedDev))
		_, err = deviceReconciler.Reconcile(t.Context(), ctrl.Request{Namespace: testNamespace, Name: dev.Name})
		require.NoError(t, err)
		err = c.Get(t.Context(), client.ObjectKeyFromObject(warmPod), &claimedPod)
		assert.True(t, apierrors.IsNotFound(err), "suspension must delete the warm Pod")
		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(&secret), &secret))
		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(&pvc), &pvc))
	})
}

// ROOT CAUSE:
// trimExcessPods deletes the sorted prefix, but Reconcile counted that prefix as
// survivors. Deletion also omitted slot resources and resourceVersion guards.
// Count the surviving suffix and clean up only pool-owned resources after a
// successful, conditional Pod delete.
func TestDeviceWarmPoolScaleDown(t *testing.T) {
	t.Parallel()

	for _, scenario := range []string{
		"cleans slot resources and counts surviving ready pods",
		"preserves a concurrently claimed slot",
		"preserves resources controlled by a Device",
	} {
		concurrentClaim := scenario == "preserves a concurrently claimed slot"
		foreignResources := scenario == "preserves resources controlled by a Device"
		name := scenario
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			def := sampleDefinition()
			pool := &devicesv1alpha1.DeviceWarmPool{
				Name:      testWarmPoolName,
				Namespace: testNamespace,
				UID:       testPoolUID,
				Spec: devicesv1alpha1.DeviceWarmPoolSpec{
					DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{Name: def.Name},
					Replicas:      2,
				},
			}

			var deleteOptions []*client.DeleteOptions

			c := k8stest.NewFakeClientBuilder(t, def, pool).WithInterceptorFuncs(interceptor.Funcs{
				Delete: func(ctx context.Context, base client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					options := (&client.DeleteOptions{}).ApplyOptions(opts)
					deleteOptions = append(deleteOptions, options)

					if concurrentClaim {
						pod, ok := obj.(*corev1.Pod)
						if ok {
							claimed := pod.DeepCopy()
							claimed.Labels["rc.ayaka.io/device-warm-state"] = "claimed"

							err := base.Update(ctx, claimed)
							if err != nil {
								return err
							}
						}
					}

					return base.Delete(ctx, obj, opts...)
				},
			}).Build()
			r := &devicescontroller.DeviceWarmPoolReconciler{Client: c, Scheme: k8stest.NewScheme(t), RCKubeImage: testRCKubeImage}
			req := ctrl.Request{Namespace: pool.Namespace, Name: pool.Name}
			_, err := r.Reconcile(t.Context(), req)
			require.NoError(t, err)
			_, err = r.Reconcile(t.Context(), req)
			require.NoError(t, err)

			var pods corev1.PodList
			require.NoError(t, c.List(t.Context(), &pods))
			require.Len(t, pods.Items, 2)
			pods.Items[0].Status.Phase = corev1.PodRunning
			pods.Items[0].Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
			require.NoError(t, c.Status().Update(t.Context(), &pods.Items[0]))
			require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(pool), pool))

			if foreignResources {
				var (
					secrets corev1.SecretList
					pvcs    corev1.PersistentVolumeClaimList
				)

				require.NoError(t, c.List(t.Context(), &secrets))
				require.NoError(t, c.List(t.Context(), &pvcs))

				owner := metav1.OwnerReference{
					APIVersion: devicesv1alpha1.GroupVersion.String(),
					Kind:       "Device",
					Name:       testWarmDeviceName,
					UID:        testDeviceUID,
					Controller: new(true),
				}
				for i := range secrets.Items {
					secrets.Items[i].OwnerReferences = []metav1.OwnerReference{owner}
					require.NoError(t, c.Update(t.Context(), &secrets.Items[i]))
				}

				for i := range pvcs.Items {
					pvcs.Items[i].OwnerReferences = []metav1.OwnerReference{owner}
					require.NoError(t, c.Update(t.Context(), &pvcs.Items[i]))
				}
			}

			pool.Spec.Replicas = 1
			require.NoError(t, c.Update(t.Context(), pool))
			_, err = r.Reconcile(t.Context(), req)
			require.NoError(t, err)
			require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(pool), pool))

			var (
				secrets corev1.SecretList
				pvcs    corev1.PersistentVolumeClaimList
			)

			require.NoError(t, c.List(t.Context(), &pods))
			require.NoError(t, c.List(t.Context(), &secrets))
			require.NoError(t, c.List(t.Context(), &pvcs))

			switch {
			case concurrentClaim:
				assert.Len(t, pods.Items, 2, "a changed Pod cannot be deleted with a stale resourceVersion")
				assert.Len(t, secrets.Items, 2)
				assert.Len(t, pvcs.Items, 2)
			case foreignResources:
				assert.Len(t, pods.Items, 1)
				assert.Len(t, secrets.Items, 2, "never delete a Device-owned token")
				assert.Len(t, pvcs.Items, 2, "never delete Device-owned storage")
			default:
				assert.Equal(t, int32(1), pool.Status.ReadyReplicas, "count the ready survivor, not the deleted unready Pod")
				assert.Len(t, pods.Items, 1)
				assert.Len(t, secrets.Items, 1, "delete only the trimmed slot token")
				assert.Len(t, pvcs.Items, 1, "delete only the trimmed slot storage")
			}

			require.NotEmpty(t, deleteOptions)

			for _, options := range deleteOptions {
				require.NotNil(t, options.Preconditions, "every slot delete must carry a resourceVersion precondition")
				require.NotNil(t, options.Preconditions.ResourceVersion)
				assert.NotEmpty(t, *options.Preconditions.ResourceVersion)
			}
		})
	}
}

// ROOT CAUSE:
// Pod ownership can persist before the PVC/Secret transfer or Device status
// update succeeds. Retrying must finish that same claim instead of consuming
// another slot and leaving the first Pod and its resources stranded.
func TestDeviceWarmAdoptionRetry(t *testing.T) {
	t.Parallel()

	def := sampleDefinition()
	pool := &devicesv1alpha1.DeviceWarmPool{
		Name:      testWarmPoolName,
		Namespace: testNamespace,
		UID:       testPoolUID,
		Spec: devicesv1alpha1.DeviceWarmPoolSpec{
			DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{Name: def.Name},
			Replicas:      2,
		},
	}
	failTransfer := true
	c := k8stest.NewFakeClientBuilder(t, def, pool).WithInterceptorFuncs(interceptor.Funcs{
		Update: func(ctx context.Context, base client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			_, isSecret := obj.(*corev1.Secret)
			if isSecret && failTransfer {
				failTransfer = false
				return errors.New("injected Secret transfer failure")
			}

			return base.Update(ctx, obj, opts...)
		},
	}).Build()
	poolReconciler := &devicescontroller.DeviceWarmPoolReconciler{Client: c, Scheme: k8stest.NewScheme(t), RCKubeImage: testRCKubeImage}
	req := ctrl.Request{Namespace: pool.Namespace, Name: pool.Name}
	_, err := poolReconciler.Reconcile(t.Context(), req)
	require.NoError(t, err)
	_, err = poolReconciler.Reconcile(t.Context(), req)
	require.NoError(t, err)

	dev := &devicesv1alpha1.Device{
		Name:      testWarmDeviceName,
		Namespace: testNamespace,
		UID:       testDeviceUID,
		Spec: devicesv1alpha1.DeviceSpec{
			DefinitionRef: pool.Spec.DefinitionRef,
			WarmPoolName:  pool.Name,
		},
	}
	require.NoError(t, c.Create(t.Context(), dev))
	r := &devicescontroller.DeviceReconciler{Client: c, Scheme: k8stest.NewScheme(t), RCKubeImage: testRCKubeImage}
	req.Name = dev.Name
	_, err = r.Reconcile(t.Context(), req)
	require.ErrorContains(t, err, "injected Secret transfer failure")

	var claimed corev1.PodList
	require.NoError(t, c.List(t.Context(), &claimed, client.MatchingLabels{"rc.ayaka.io/device": dev.Name}))
	require.Len(t, claimed.Items, 1)
	_, err = r.Reconcile(t.Context(), req)
	require.NoError(t, err)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(dev), dev))
	assert.Equal(t, claimed.Items[0].Name, dev.Status.RuntimePodName)
	require.NoError(t, c.List(t.Context(), &claimed, client.MatchingLabels{"rc.ayaka.io/device": dev.Name}))
	assert.Len(t, claimed.Items, 1)

	var (
		secret corev1.Secret
		pvc    corev1.PersistentVolumeClaim
	)

	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: dev.Namespace, Name: dev.Status.AccessTokenSecretName}, &secret))
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: dev.Namespace, Name: dev.Status.StateVolumeClaimName}, &pvc))
	assert.True(t, metav1.IsControlledBy(&secret, dev))
	assert.True(t, metav1.IsControlledBy(&pvc, dev))
}
