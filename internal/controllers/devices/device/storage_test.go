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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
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
