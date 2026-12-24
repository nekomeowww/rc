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

package workspacectrl

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/datad/gateway"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/dataplanesecrets"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
)

func TestReconcileDataPlane(t *testing.T) {
	t.Parallel()

	t.Run("keeps the SPIFFE volume and token idempotent", func(t *testing.T) {
		t.Parallel()

		const (
			wsNamespace = "team-a"
			gwID        = "spiffe://cluster.example.com/ns/rc-system/sa/data-plane-gateway"
		)

		scheme := newTestScheme(t)

		ws := &workspacesv1alpha1.Workspace{
			Name:      "dev-abc",
			Namespace: wsNamespace,
			UID:       "ws-uid-spiffe",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DataPlane: &workspacesv1alpha1.WorkspaceDataPlaneSpec{
					Enabled: true,
					SSH:     &workspacesv1alpha1.WorkspaceDataPlaneSSHSpec{Enabled: true},
				},
			},
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(ws).
			Build()

		reconciler := &WorkspaceReconciler{
			Client: kubeClient,
			Scheme: scheme,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.DataPlane.GatewaySPIFFEID = gwID
			}),
		}

		ctx := context.Background()
		resolved := &workspaceobj.ResolvedWorkspace{
			ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, ctx, ws),
		}
		domainWS := &workspace.Workspace{
			Raw:  ws,
			Plan: resolved,
		}
		err := domainWS.SyncDataPlane(ctx, reconciler.kube().Client(), reconciler.kube().LiveReader())
		require.NoError(t, err)
		require.NotNil(t, resolved.DataPlane)
		require.NotNil(t, resolved.DataPlaneStatus)
		require.Equal(t, gwID, resolved.DataPlane.GatewaySPIFFEID)
		require.Equal(t, "/spiffe-workload-api", resolved.DataPlane.SPIFFESocketDir)
		require.Equal(t, "spire-agent.sock", resolved.DataPlane.SPIFFESocketFile)
		require.True(t, resolved.DataPlane.EnableSSH)
		require.Empty(t, resolved.DataPlaneStatus.ServerCertSecretName)
		require.Equal(t, "dev-abc-data-plane-token", resolved.DataPlaneStatus.AccessTokenSecretName)

		tokenSecret := &corev1.Secret{}
		require.NoError(t, kubeClient.Get(ctx, types.NamespacedName{Namespace: wsNamespace, Name: "dev-abc-data-plane-token"}, tokenSecret))
		firstToken := string(tokenSecret.Data[gateway.DefaultAccessTokenSecretKey])
		require.GreaterOrEqual(t, len(firstToken), dataplanesecrets.MinTokenSize)

		// Re-running SyncDataPlane must be idempotent and keep the same token.
		err = domainWS.SyncDataPlane(ctx, reconciler.kube().Client(), reconciler.kube().LiveReader())
		require.NoError(t, err)

		tokenSecret2 := &corev1.Secret{}
		require.NoError(t, kubeClient.Get(ctx, types.NamespacedName{Namespace: wsNamespace, Name: "dev-abc-data-plane-token"}, tokenSecret2))
		require.Equal(t, firstToken, string(tokenSecret2.Data[gateway.DefaultAccessTokenSecretKey]))

		// Must NOT create any CA or TLS Secret.
		caSecret := &corev1.Secret{}
		require.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, types.NamespacedName{Namespace: wsNamespace, Name: "rc-data-plane-ca"}, caSecret)))

		tlsSecret := &corev1.Secret{}
		require.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, types.NamespacedName{Namespace: wsNamespace, Name: "dev-abc-data-plane-tls"}, tlsSecret)))
	})

	t.Run("requires the gateway SPIFFE ID", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)

		ws := &workspacesv1alpha1.Workspace{
			Name:      "demo",
			Namespace: "dataplane-missing-id",
			UID:       "ws-uid-2",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DataPlane: &workspacesv1alpha1.WorkspaceDataPlaneSpec{
					Enabled: true,
				},
			},
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(ws).
			Build()

		reconciler := &WorkspaceReconciler{
			Client: kubeClient,
			Scheme: scheme,
			Config: newTestManagerConfigStore(t),
		}

		resolved := &workspaceobj.ResolvedWorkspace{
			ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, context.Background(), ws),
		}
		err := (&workspace.Workspace{
			Raw:  ws,
			Plan: resolved,
		}).SyncDataPlane(context.Background(), reconciler.kube().Client(), reconciler.kube().LiveReader())
		require.ErrorContains(t, err, "data plane gateway SPIFFE ID is not configured")
	})

	t.Run("uses the Pod certificate signer", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)

		ws := &workspacesv1alpha1.Workspace{
			Name:      "demo-pcr",
			Namespace: testTenantA,
			UID:       "ws-uid-pcr",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DataPlane: &workspacesv1alpha1.WorkspaceDataPlaneSpec{
					Enabled: true,
				},
			},
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(ws).
			Build()

		reconciler := &WorkspaceReconciler{
			Client: kubeClient,
			Scheme: scheme,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.DataPlane.GatewaySPIFFEID = "spiffe://cluster.example.com/ns/rc-system/sa/data-plane-gateway"
				cfg.DataPlane.PodCertificateSigner = " spiffe.io/spire "
			}),
		}

		resolved := &workspaceobj.ResolvedWorkspace{
			ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, t.Context(), ws),
		}
		err := (&workspace.Workspace{
			Raw:  ws,
			Plan: resolved,
		}).SyncDataPlane(t.Context(), reconciler.kube().Client(), reconciler.kube().LiveReader())
		require.NoError(t, err)
		require.NotNil(t, resolved.DataPlane)
		require.Equal(t, "spiffe.io/spire", resolved.DataPlane.PodCertificateSigner)
	})
}

func TestDataPlaneAccessTokenReference(t *testing.T) {
	t.Parallel()

	ws := new(workspacesv1alpha1.Workspace)
	ws.Namespace = "sample"
	ref := new(corev1.SecretKeySelector)
	ref.Name = "access"
	ref.Key = gateway.DefaultAccessTokenSecretKey
	ws.Spec.DataPlane = &workspacesv1alpha1.WorkspaceDataPlaneSpec{
		Enabled:              true,
		AccessTokenSecretRef: ref,
	}
	r := &WorkspaceReconciler{
		Client: fake.NewClientBuilder().Build(),
		Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
			cfg.DataPlane.GatewaySPIFFEID = "spiffe://example.org/gateway"
		}),
	}
	ctx := t.Context()
	resolved := &workspaceobj.ResolvedWorkspace{
		ManagerConfig: resolveTestWorkspaceConfig(t, r, ctx, ws),
	}
	domainWS := &workspace.Workspace{
		Raw:  ws,
		Plan: resolved,
	}

	err := domainWS.SyncDataPlane(ctx, r.kube().Client(), r.kube().LiveReader())

	require.Nil(t, resolved.DataPlane)
	require.Nil(t, resolved.DataPlaneStatus)

	rej, ok := asRejection(err)
	require.True(t, ok)
	require.Zero(t, rej.RetryAfter, "the Secret watch wakes the Workspace")
	require.Equal(t, workspacesv1alpha1.WorkspaceReasonAccessTokenNotFound, rej.Reason)

	secret := &corev1.Secret{
		Name:      ref.Name,
		Namespace: ws.Namespace,
		Data:      map[string][]byte{ref.Key: make([]byte, dataplanesecrets.MinTokenSize)},
	}
	require.NoError(t, r.Create(ctx, secret))
	err = domainWS.SyncDataPlane(ctx, r.kube().Client(), r.kube().LiveReader())
	require.NoError(t, err)
	require.NotNil(t, resolved.DataPlaneStatus)
	require.Equal(t, ref.Name, resolved.DataPlaneStatus.AccessTokenSecretName)
}
