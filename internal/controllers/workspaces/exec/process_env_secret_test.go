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
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

func TestWorkspaceExecEnvSecret(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// ReleaseEnvSecret ran in the same pass as the start, after
	// applyRuntimeState set the phase to Running in memory. It deleted the
	// environment Secret before the pass wrote that phase. When the final
	// status write failed (a conflict or a crash), the persisted execution
	// stayed Starting, and the retry could not rebuild the start request
	// because its Secret was gone.
	//
	// The Secret is now released only after a pass observes the Running or
	// terminal phase that an earlier pass persisted.
	t.Run("keeps the Secret until the started phase is persisted", func(t *testing.T) {
		t.Parallel()

		armed := true
		crashAfterStart := interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				process, ok := obj.(*workspacesv1alpha1.WorkspaceExec)
				if armed && ok && process.Status.Phase == workspacesv1alpha1.WorkspaceExecPhaseRunning {
					armed = false
					return errInjectedCrash
				}

				return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
			},
		}
		f := newExecFixture(t, withInterceptor(crashAfterStart), func(f *execFixture) {
			f.process.Spec.EnvSecretRef = &workspacesv1alpha1.LocalReference{Name: testProcessEnvSecret}
			f.process.Spec.Env = []workspacesv1alpha1.ProcessEnvironmentVariable{
				{
					Name: "TOKEN",
				},
			}
		})
		secret := &corev1.Secret{
			Name:      testProcessEnvSecret,
			Namespace: testNamespace,
			Data:      map[string][]byte{"TOKEN": []byte("value")},
		}
		require.NoError(t, controllerutil.SetControllerReference(f.process, secret, f.base.Scheme()))
		require.NoError(t, f.base.Create(f.ctx, secret))

		_, err := f.reconciler.Reconcile(f.ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.process)})
		require.ErrorIs(t, err, errInjectedCrash)
		require.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseStarting, f.get(t).Status.Phase)
		require.NoError(t, f.base.Get(f.ctx, client.ObjectKeyFromObject(secret), new(corev1.Secret)), "the Secret outlives a start whose outcome is not persisted")

		f.reconcile(t)
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseRunning, f.get(t).Status.Phase, "the retry rebuilds the start request")

		f.reconcile(t)
		err = f.base.Get(f.ctx, client.ObjectKeyFromObject(secret), new(corev1.Secret))
		assert.True(t, apierrors.IsNotFound(err), "the persisted Running phase releases the Secret: %v", err)
	})
}
