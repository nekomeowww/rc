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

package execctrl

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

// stalePodCache makes the cached client answer Pod reads from a fixed view
// once armed: a missing Pod when stale is nil, otherwise a copy of stale.
func stalePodCache(armed *bool, stale **corev1.Pod) interceptor.Funcs {
	return interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			pod, isPod := obj.(*corev1.Pod)
			if !*armed || !isPod {
				return c.Get(ctx, key, obj, opts...)
			}

			if *stale == nil {
				return apierrors.NewNotFound(corev1.Resource("pods"), key.Name)
			}

			(*stale).DeepCopyInto(pod)

			return nil
		},
	}
}

func TestWorkspaceExecStalePodCache(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// Finalization read the claimed runtime Pod from the cache. A cache that
	// had not seen the Pod reported it as lost, and the WorkspaceExec was
	// finalized without stopping the command that still ran in it.
	//
	// Finalization now reads the claimed Pod live before it decides.
	t.Run("stops the command on deletion when the cache misses the claimed Pod", func(t *testing.T) {
		t.Parallel()

		armed := false

		var stale *corev1.Pod

		f := newExecFixture(t, withInterceptor(stalePodCache(&armed, &stale)))
		f.reconcile(t)
		require.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseRunning, f.get(t).Status.Phase)

		armed = true

		require.NoError(t, f.base.Delete(f.ctx, f.get(t)))
		f.reconcile(t)

		assert.Equal(t, f.process.Name, f.runtime.stoppedID, "the running command is stopped before finalization")
	})

	// ROOT CAUSE:
	//
	// A stop read the claimed runtime Pod from the cache. When the Pod was
	// replaced under the same name before the cache saw it, the cached UID
	// still matched the claim, and the Stop RPC, which addresses the Pod by
	// name, went to the replacement Pod.
	//
	// A stop now checks the claimed Pod live first.
	t.Run("does not send a stop to a Pod that replaced the claimed one", func(t *testing.T) {
		t.Parallel()

		armed := false

		var stale *corev1.Pod

		f := newExecFixture(t, withInterceptor(stalePodCache(&armed, &stale)))
		f.reconcile(t)
		require.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseRunning, f.get(t).Status.Phase)

		stale = new(corev1.Pod)
		require.NoError(t, f.base.Get(f.ctx, client.ObjectKeyFromObject(f.pod), stale))

		armed = true

		require.NoError(t, f.base.Delete(f.ctx, stale.DeepCopy()))
		replacement := stale.DeepCopy()
		replacement.ResourceVersion = ""
		replacement.UID = types.UID("replacement-pod-uid")
		require.NoError(t, f.base.Create(f.ctx, replacement))

		process := f.get(t)
		process.Spec.DesiredState = workspacesv1alpha1.WorkspaceExecDesiredStateStopped
		require.NoError(t, f.base.Update(f.ctx, process))
		f.reconcile(t)

		assert.Empty(t, f.runtime.stoppedID, "no stop reaches the replacement Pod")
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseLost, f.get(t).Status.Phase)
	})
}
