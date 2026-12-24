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

package warmpoolctrl

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/nekomeowww/rc/internal/common/podmanifest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// touchBeforeDelete makes another writer update every PVC right before the
// pool deletes it while touch is true, as a PVC binder would. It must run
// before the first pass, which builds the reconciler with its client.
func touchBeforeDelete(h *poolHarness, touch *atomic.Bool) {
	h.r.Client = h.cached.Wrap(interceptor.NewClient(h.stale.Client(), interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			if pvc, isPVC := obj.(*corev1.PersistentVolumeClaim); isPVC && touch.Load() {
				current := new(corev1.PersistentVolumeClaim)
				require.NoError(h.t, h.server.Get(ctx, client.ObjectKeyFromObject(pvc), current))
				current.Annotations = map[string]string{"example.com/touched": "true"}
				require.NoError(h.t, h.server.Update(ctx, current))
			}

			return c.Delete(ctx, obj, opts...)
		},
	}))
}

func TestWorkspaceWarmPoolRecycleCompanions(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// deleteReplica deleted the warm Pod and then its PVCs with
	// DeleteUnchanged, and dropped its "gone" result. When a PVC binder
	// updated a PVC between the read and the delete, the delete returned
	// (false, nil). The Pod was already terminating, so no later pass listed
	// it again, and the PVC stayed allocated until the pool was deleted.
	//
	// Once the pool's Pod delete succeeded no Workspace can claim the
	// replica, so its PVCs are deleted by UID, not by resourceVersion.
	t.Run("deletes the PVCs of a recycled warm Pod that changed since the read", func(t *testing.T) {
		t.Parallel()

		h := newPoolHarness(t, 1)

		var touch atomic.Bool
		touchBeforeDelete(h, &touch)
		h.reconcile()

		var pvcs corev1.PersistentVolumeClaimList
		require.NoError(t, h.server.List(t.Context(), &pvcs))
		require.NotEmpty(t, pvcs.Items)

		scaled := h.current()
		scaled.Spec.Replicas = 0
		require.NoError(t, h.server.Update(t.Context(), scaled))

		touch.Store(true)
		h.reconcile()
		h.reconcile()

		require.NoError(t, h.server.List(t.Context(), &pvcs))
		assert.Empty(t, pvcs.Items, "the recycled warm Pod's PVCs are deleted")
	})
}

// failContainer records a terminated rc-kube container run on the warm Pod,
// as the kubelet does after rc-kube wrote message and exited with exitCode.
func (h *poolHarness) failContainer(pod *corev1.Pod, exitCode int32, message string) {
	h.t.Helper()

	pod.Status.Phase = corev1.PodRunning
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name:         podmanifest.RuntimeContainerName,
		RestartCount: 1,
		LastTerminationState: corev1.ContainerState{
			Terminated: &corev1.ContainerStateTerminated{ExitCode: exitCode, Message: message},
		},
	}}
	require.NoError(h.t, h.server.Status().Update(h.t.Context(), pod))
}

func TestWorkspaceWarmPoolRecycleModuleFailure(t *testing.T) {
	t.Parallel()

	failure := &podmanifest.ModuleReport{
		Cause: "dataplane-identity",
		Modules: []podmanifest.ModuleStatus{
			{Name: "dataplane-identity", State: podmanifest.ModuleFailed, Reason: podmanifest.ReasonStartFailed, Message: "no SVID"},
			{Name: "supervisor", State: podmanifest.ModuleUnavailable, Reason: podmanifest.ReasonDependencyUnavailable},
		},
	}
	clean := &podmanifest.ModuleReport{
		Modules: []podmanifest.ModuleStatus{{Name: "supervisor", State: podmanifest.ModuleRunning}},
	}

	for _, tc := range []struct {
		name     string
		exitCode int32
		message  string
		replaced bool
	}{
		{
			name:     "replaces a warm Pod whose rc-kube reports a required Module failure",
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

			h := newPoolHarness(t, 1)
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
