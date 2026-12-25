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
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

func TestWorkspaceExecRuntimeClaim(t *testing.T) {
	t.Parallel()

	crashAfterClaim := func(armed *bool) interceptor.Funcs {
		return interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				err := c.SubResource(sub).Patch(ctx, obj, patch, opts...)
				if err != nil {
					return err
				}

				process, ok := obj.(*workspacesv1alpha1.WorkspaceExec)
				if *armed && ok && process.Status.Phase == workspacesv1alpha1.WorkspaceExecPhaseStarting {
					*armed = false
					return errInjectedCrash
				}

				return nil
			},
		}
	}

	t.Run("persists the claim before rc-kube starts the command", func(t *testing.T) {
		t.Parallel()

		armed := true
		f := newExecFixture(t, withInterceptor(crashAfterClaim(&armed)))

		_, err := f.reconciler.Reconcile(f.ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.process)})
		require.ErrorIs(t, err, errInjectedCrash)
		assert.Zero(t, f.runtime.starts, "the claim is written before Start")

		got := f.get(t)
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseStarting, got.Status.Phase)
		assert.Equal(t, string(f.pod.UID), got.Status.RuntimePodUID)

		f.reconcile(t)
		assert.Equal(t, 1, f.runtime.starts, "the retry starts the command once")
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseRunning, f.get(t).Status.Phase)
	})

	// ROOT CAUSE:
	//
	// The runtime claim records which Pod incarnation may run the command.
	// Without it, a crash after the claim and a Pod replacement before the
	// retry would start the at-most-once command a second time, in the new
	// Pod.
	//
	// The claim is a named write-ahead record, so the retry sees the UID it
	// claimed and reports Lost instead of starting again.
	t.Run("does not start again in a replacement Pod after a crash", func(t *testing.T) {
		t.Parallel()

		armed := true
		f := newExecFixture(t, withInterceptor(crashAfterClaim(&armed)))

		_, err := f.reconciler.Reconcile(f.ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.process)})
		require.ErrorIs(t, err, errInjectedCrash)

		require.NoError(t, f.base.Delete(f.ctx, f.pod))
		replacement := &corev1.Pod{
			Name:      f.pod.Name,
			Namespace: f.pod.Namespace,
			UID:       types.UID("replacement-pod-uid"),
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
			},
		}
		require.NoError(t, f.base.Create(f.ctx, replacement))

		f.reconcile(t)

		got := f.get(t)
		assert.Zero(t, f.runtime.starts, "never start in a replacement Pod")
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseLost, got.Status.Phase)
		assert.Equal(t, reasonRuntimeReplaced, got.Status.TerminationReason)
	})
}
