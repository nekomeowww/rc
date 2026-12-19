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

package workspaces

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/datad/gateway"
)

const testGatewayID = "spiffe://cluster.example.com/ns/example/sa/gateway"

func TestWorkspaceDataPlane(t *testing.T) {
	t.Parallel()
	t.Run("reuses the token and mounts the SPIFFE socket", func(t *testing.T) {
		t.Parallel()
		f := newAdmissionFixture(t, true)
		f.workspace.Spec.DataPlane = &workspacesv1alpha1.WorkspaceDataPlaneSpec{Enabled: true, SSH: &workspacesv1alpha1.WorkspaceDataPlaneSSHSpec{Enabled: true}}
		f.reconciler.DataPlaneGatewaySPIFFEID = testGatewayID
		require.NoError(t, f.client.Update(f.ctx, f.workspace))
		f.reconcile(t)

		pod := new(corev1.Pod)
		require.NoError(t, f.client.Get(f.ctx, client.ObjectKeyFromObject(f.workspace), pod))
		args := strings.Join(pod.Spec.Containers[0].Args, " ")
		require.Contains(t, args, testGatewayID)
		require.Contains(t, args, "/spiffe-workload-api/spire-agent.sock")
		require.Contains(t, args, "--ssh-listen")
		require.NotNil(t, f.workspace.Status.DataPlane)
		require.Empty(t, f.workspace.Status.DataPlane.ServerCertSecretName)
		require.Equal(t, "quota-data-plane-token", f.workspace.Status.DataPlane.AccessTokenSecretName)

		secret := new(corev1.Secret)
		key := client.ObjectKey{Namespace: f.workspace.Namespace, Name: f.workspace.Status.DataPlane.AccessTokenSecretName}
		require.NoError(t, f.client.Get(f.ctx, key, secret))
		token := secret.Data[gateway.DefaultAccessTokenSecretKey]
		require.GreaterOrEqual(t, len(token), 32)
		f.reconcile(t)
		require.NoError(t, f.client.Get(f.ctx, key, secret))
		require.Equal(t, token, secret.Data[gateway.DefaultAccessTokenSecretKey])

		for _, name := range []string{"rc-data-plane-ca", "quota-data-plane-tls"} {
			key.Name = name
			require.True(t, apierrors.IsNotFound(f.client.Get(f.ctx, key, secret)))
		}
	})
	t.Run("requires a gateway before creating the token", func(t *testing.T) {
		t.Parallel()
		f := newAdmissionFixture(t, true)
		f.workspace.Spec.DataPlane = &workspacesv1alpha1.WorkspaceDataPlaneSpec{Enabled: true}
		require.NoError(t, f.client.Update(f.ctx, f.workspace))
		_, err := f.reconciler.Reconcile(f.ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.workspace)})
		require.ErrorContains(t, err, "data plane gateway SPIFFE ID is not configured")

		key := client.ObjectKey{Namespace: f.workspace.Namespace, Name: "quota-data-plane-token"}
		require.True(t, apierrors.IsNotFound(f.client.Get(f.ctx, key, new(corev1.Secret))))
	})
	t.Run("projects the configured Pod certificate signer", func(t *testing.T) {
		t.Parallel()
		f := newAdmissionFixture(t, true)
		f.workspace.Spec.DataPlane = &workspacesv1alpha1.WorkspaceDataPlaneSpec{Enabled: true}
		f.reconciler.DataPlaneGatewaySPIFFEID = testGatewayID
		f.reconciler.DataPlanePodCertificateSigner = " spiffe.io/spire "
		require.NoError(t, f.client.Update(f.ctx, f.workspace))
		f.reconcile(t)

		pod := new(corev1.Pod)
		require.NoError(t, f.client.Get(f.ctx, client.ObjectKeyFromObject(f.workspace), pod))

		var signers []string
		for _, volume := range pod.Spec.Volumes {
			if volume.Projected == nil {
				continue
			}

			for _, source := range volume.Projected.Sources {
				if source.PodCertificate != nil {
					signers = append(signers, source.PodCertificate.SignerName)
				}
			}
		}

		require.Equal(t, []string{"spiffe.io/spire"}, signers)
	})
	t.Run("waits for an external token before starting the runtime", func(t *testing.T) {
		t.Parallel()
		f := newAdmissionFixture(t, true)
		ref := &corev1.SecretKeySelector{Key: gateway.DefaultAccessTokenSecretKey}
		ref.Name = "access"
		f.workspace.Spec.DataPlane = &workspacesv1alpha1.WorkspaceDataPlaneSpec{Enabled: true, AccessTokenSecretRef: ref}
		f.reconciler.DataPlaneGatewaySPIFFEID = testGatewayID
		require.NoError(t, f.client.Update(f.ctx, f.workspace))
		result := f.reconcile(t)
		require.Positive(t, result.RequeueAfter)
		require.Equal(t, workspacesv1alpha1.WorkspaceReasonAccessTokenNotFound, f.ready(t).Reason)
		require.Nil(t, f.workspace.Status.DataPlane)
		key := client.ObjectKeyFromObject(f.workspace)
		require.True(t, apierrors.IsNotFound(f.client.Get(f.ctx, key, new(corev1.Pod))))
		secret := &corev1.Secret{
			Name:      ref.Name,
			Namespace: f.workspace.Namespace,
			Data:      map[string][]byte{ref.Key: make([]byte, 32)},
		}
		require.NoError(t, f.client.Create(f.ctx, secret))
		f.reconcile(t)
		require.NotNil(t, f.workspace.Status.DataPlane)
		require.Equal(t, ref.Name, f.workspace.Status.DataPlane.AccessTokenSecretName)
		require.NoError(t, f.client.Get(f.ctx, key, new(corev1.Pod)))
	})
	t.Run("reuses a token committed before the create response was lost", func(t *testing.T) {
		t.Parallel()
		f := newAdmissionFixture(t, true)
		f.workspace.Spec.DataPlane = &workspacesv1alpha1.WorkspaceDataPlaneSpec{Enabled: true}
		f.reconciler.DataPlaneGatewaySPIFFEID = testGatewayID
		require.NoError(t, f.client.Update(f.ctx, f.workspace))
		f.reconciler.Client = interceptor.NewClient(f.client, interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				err := c.Create(ctx, obj, opts...)
				if _, ok := obj.(*corev1.Secret); ok && err == nil {
					return context.DeadlineExceeded
				}

				return err
			},
		})
		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.workspace)}
		_, err := f.reconciler.Reconcile(f.ctx, req)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.True(t, apierrors.IsNotFound(f.client.Get(f.ctx, req.NamespacedName, new(corev1.Pod))))
		key := client.ObjectKey{Namespace: f.workspace.Namespace, Name: "quota-data-plane-token"}
		first := new(corev1.Secret)
		require.NoError(t, f.client.Get(f.ctx, key, first))
		f.reconciler.Client = f.client
		f.reconcile(t)

		current := new(corev1.Secret)
		require.NoError(t, f.client.Get(f.ctx, key, current))
		require.Equal(t, first.Data, current.Data)
		require.NoError(t, f.client.Get(f.ctx, req.NamespacedName, new(corev1.Pod)))
	})
}
