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
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
)

// touchBeforeDelete makes another writer update every PVC and Secret right
// before the pool deletes it while touch is true, as a PVC binder or a label
// update would. It must run before the first pass, which builds the
// reconciler with its client.
func touchBeforeDelete(h *poolHarness, touch *atomic.Bool) {
	h.r.Client = h.cached.Wrap(interceptor.NewClient(h.stale.Client(), interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			switch obj.(type) {
			case *corev1.PersistentVolumeClaim, *corev1.Secret:
				if !touch.Load() {
					break
				}

				current, _ := obj.DeepCopyObject().(client.Object)
				require.NoError(h.t, h.server.Get(ctx, client.ObjectKeyFromObject(obj), current))
				current.SetAnnotations(map[string]string{"example.com/touched": "true"})
				require.NoError(h.t, h.server.Update(ctx, current))
			}

			return c.Delete(ctx, obj, opts...)
		},
	}))
}

func TestDeviceWarmPoolRecycleCompanions(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// deleteReplica deleted the warm Pod and then its state PVC and token
	// Secret with DeleteUnchanged, and dropped its "gone" result. When
	// another writer updated a companion between the read and the delete,
	// the delete returned (false, nil). The Pod was already terminating, so
	// no later pass listed it again, and the companions stayed until the
	// pool was deleted.
	//
	// Once the pool's Pod delete succeeded no Device can claim the replica,
	// so its companions are deleted by UID, not by resourceVersion.
	t.Run("deletes the companions of a recycled replica that changed since the read", func(t *testing.T) {
		t.Parallel()

		h := newPoolHarness(t, 1, sampleDeviceDefinition())

		var touch atomic.Bool
		touchBeforeDelete(h, &touch)
		h.reconcile()

		pods := h.availablePods()
		require.Len(t, pods, 1)

		scaled := h.current()
		scaled.Spec.Replicas = 0
		require.NoError(t, h.server.Update(t.Context(), scaled))

		touch.Store(true)
		h.reconcile()
		h.reconcile()

		err := h.server.Get(t.Context(), client.ObjectKey{Namespace: testNamespace, Name: deviceobj.WarmPodPVCName(&pods[0])}, new(corev1.PersistentVolumeClaim))
		assert.True(t, apierrors.IsNotFound(err), "the state PVC is deleted")

		err = h.server.Get(t.Context(), client.ObjectKey{Namespace: testNamespace, Name: deviceobj.WarmPodInternalTokenSecretName(&pods[0])}, new(corev1.Secret))
		assert.True(t, apierrors.IsNotFound(err), "the internal token Secret is deleted")
	})
}

func TestDeviceWarmPoolRecycleManifest(t *testing.T) {
	t.Parallel()

	t.Run("replaces a warm Pod rendered before the device Module", func(t *testing.T) {
		t.Parallel()

		h := newPoolHarness(t, 1, sampleDeviceDefinition())
		h.r.RCKubeImage = "registry.example.com/rc/rc-kube:test"
		h.reconcile()

		pods := h.availablePods()
		require.Len(t, pods, 1)

		manifest, err := deviceobj.DecodeManifest(&pods[0])
		require.NoError(t, err)
		require.NotNil(t, manifest, "the warm Pod runs the device Module")

		// A Pod of an older manager ran serve-device with the same pool key.
		old := pods[0].DeepCopy()
		old.Spec.Containers[0].Command = []string{deviceobj.RcKubeMountPath + "/rc-kube", "serve-device", "--auto-start"}
		old.Spec.Containers[0].Args = nil
		require.NoError(t, h.server.Update(t.Context(), old))

		h.reconcile()

		err = h.server.Get(t.Context(), client.ObjectKeyFromObject(old), new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "the warm Pod without a Pod Manifest is deleted")
	})
}

// failContainer records a terminated Device container run on the warm Pod,
// as the kubelet does after rc-kube wrote message and exited with exitCode.
func (h *poolHarness) failContainer(pod *corev1.Pod, exitCode int32, message string) {
	h.t.Helper()

	pod.Status.Phase = corev1.PodRunning
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name:         podmanifest.DeviceContainerName,
		RestartCount: 1,
		LastTerminationState: corev1.ContainerState{
			Terminated: &corev1.ContainerStateTerminated{ExitCode: exitCode, Message: message},
		},
	}}
	require.NoError(h.t, h.server.Status().Update(h.t.Context(), pod))
}

// ROOT CAUSE:
//
// recycle deleted only terminal warm Pods and Pods whose manifest drifted
// from the plan. A Device Pod restarts on failure, so a warm Pod whose
// required device Module failed at Start (for example on an empty lifecycle
// token file) stayed Running in CrashLoopBackOff with a matching manifest.
// The pool counted it as a replica and never created another, so it stayed
// at zero Ready replicas.
//
// recycle now replaces a warm Pod whose Device container last exited
// non-zero with a Module table that names the required Module that ended
// the run, as the WorkspaceWarmPool does (decision R10 of the Pod Modules
// design).
func TestDeviceWarmPoolRecycleModuleFailure(t *testing.T) {
	t.Parallel()

	// deviceModule is the name of the device Module in the Module table.
	const deviceModule = "device"

	failure := &podmanifest.ModuleReport{
		Cause: deviceModule,
		Modules: []podmanifest.ModuleStatus{
			{
				Name:    deviceModule,
				State:   podmanifest.ModuleFailed,
				Reason:  podmanifest.ReasonStartFailed,
				Message: "read lifecycle token file: token file is empty",
			},
		},
	}
	clean := &podmanifest.ModuleReport{
		Modules: []podmanifest.ModuleStatus{
			{
				Name:  deviceModule,
				State: podmanifest.ModuleRunning,
			},
		},
	}

	for _, tc := range []struct {
		name     string
		exitCode int32
		message  string
		replaced bool
	}{
		{
			name:     "replaces a warm Pod whose device Module failed",
			exitCode: 2,
			message:  string(failure.EncodeTerminationMessage()),
			replaced: true,
		},
		{
			name:     "keeps a warm Pod whose rc-kube stopped cleanly",
			exitCode: 0,
			message:  string(clean.EncodeTerminationMessage()),
		},
		{
			name:     "keeps a warm Pod whose termination message is a log tail",
			exitCode: 1,
			message:  "panic: runtime error",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newPoolHarness(t, 1, sampleDeviceDefinition())
			h.r.RCKubeImage = "registry.example.com/rc/rc-kube:test"
			h.reconcile()

			pods := h.availablePods()
			require.Len(t, pods, 1)

			first := pods[0]
			h.failContainer(&first, tc.exitCode, tc.message)
			h.reconcile()

			pods = h.availablePods()
			require.Len(t, pods, 1, "the pool keeps spec.replicas warm Pods")

			if tc.replaced {
				assert.NotEqual(t, first.Name, pods[0].Name, "the failed warm Pod is replaced")
			} else {
				assert.Equal(t, first.Name, pods[0].Name, "the warm Pod is kept")
			}
		})
	}
}
