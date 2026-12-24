package workspacectrl

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clocktesting "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
)

// ROOT CAUSE:
//
// Retention can update the idle deadline after the runtime Pod is deleted
// but before the runtime controller publishes Stopping. The stale patch
// surfaced as a reconcile error. The conflict now ends the pass without an
// error or a requeue: the competing write's event starts a pass from a new
// read, which neither repeats the deletion nor creates a replacement Pod.
func TestWorkspaceSuspendStatusConflict(t *testing.T) {
	t.Parallel()

	for _, interleave := range []bool{false, true} {
		name := "serialized"
		if interleave {
			name = "retention runs between Pod deletion and status patch"
		}

		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRuntimeRecoveryFixture(t)
			f.setPodReady(t, "ready-runtime")
			f.reconcile(t)
			ws := f.workspace
			ready := meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
			require.NotNil(t, ready)
			require.Equal(t, metav1.ConditionTrue, ready.Status)

			ws.Spec.IdleTimeout = &metav1.Duration{Duration: 15 * time.Minute}
			require.NoError(t, f.client.Update(f.ctx, ws))
			req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)}
			retention := withRetentionDefaults(t, &WorkspaceReconciler{
				Client: f.client, APIReader: f.client,
				Clock: clocktesting.NewFakeClock(ready.LastTransitionTime.Add(16 * time.Minute)),
			})
			_, err := retention.Reconcile(f.ctx, req)
			require.NoError(t, err)
			require.NoError(t, f.client.Get(f.ctx, req.NamespacedName, ws))
			require.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateSuspended, ws.Spec.DesiredState)
			require.NotNil(t, ws.Status.Lifecycle)
			require.NotNil(t, ws.Status.Lifecycle.IdleSuspendAt)

			f.restart()

			var creates, deletes int

			f.reconciler.Client = interceptor.NewClient(f.client, interceptor.Funcs{
				Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
					if _, ok := obj.(*corev1.Pod); ok {
						creates++
					}

					return c.Create(ctx, obj, opts...)
				},
				Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					if _, ok := obj.(*corev1.Pod); !ok {
						return c.Delete(ctx, obj, opts...)
					}

					deletes++
					deleteErr := c.Delete(ctx, obj, opts...)
					if deleteErr != nil {
						return deleteErr
					}
					if interleave {
						_, err := retention.Reconcile(f.ctx, req)
						require.NoError(t, err)
					}

					return nil
				},
			})
			result, err := f.reconciler.Reconcile(f.ctx, req)
			require.NoError(t, err)
			if interleave {
				require.Zero(t, result.RequeueAfter, "the competing write's event starts the next pass")

				current := new(workspacesv1alpha1.Workspace)
				require.NoError(t, f.client.Get(f.ctx, req.NamespacedName, current))
				require.NotEqual(t, ws.ResourceVersion, current.ResourceVersion)
				require.NotNil(t, current.Status.Lifecycle)
				assert.Nil(t, current.Status.Lifecycle.IdleSuspendAt, "retention cleared the idle deadline while the Pod was being removed")
			}

			f.reconcile(t)
			_, err = retention.Reconcile(f.ctx, req)
			require.NoError(t, err)
			f.reconcile(t)
			assert.Equal(t, 1, deletes)
			assert.Zero(t, creates)
			assert.True(t, apierrors.IsNotFound(f.client.Get(f.ctx, req.NamespacedName, new(corev1.Pod))))
			require.NotNil(t, ws.Status.Lifecycle)
			assert.Equal(t, workspacesv1alpha1.WorkspaceAutomaticSuspendIdle, ws.Status.Lifecycle.LastAutomaticSuspendReason)
			assert.NotNil(t, ws.Status.SuspendedAt)
			ready = meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
			require.NotNil(t, ready)
			assert.Equal(t, workspaceobj.ReasonSuspended, ready.Reason)
		})
	}
}
