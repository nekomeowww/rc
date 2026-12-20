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
	stderrors "errors"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/datad/gateway"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/dataplanesecrets"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

func TestReconcileDataPlane(t *testing.T) {
	t.Parallel()

	t.Run("keeps the SPIFFE volume and token idempotent", func(t *testing.T) {
		t.Parallel()

		const (
			wsNamespace = "team-a"
			gwID        = "spiffe://cluster.example.com/ns/rc-system/sa/data-plane-gateway"
		)

		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme))
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

		workspace := &workspacesv1alpha1.Workspace{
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
			WithObjects(workspace).
			Build()

		reconciler := &WorkspaceReconciler{
			Client: kubeClient,
			Scheme: scheme,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.DataPlane.GatewaySPIFFEID = gwID
			}),
		}

		ctx := context.Background()
		plane, err := reconciler.reconcileDataPlane(ctx, workspace, resolveTestWorkspaceConfig(t, reconciler, ctx, workspace))
		require.NoError(t, err)
		require.NotNil(t, plane.pod)
		require.NotNil(t, plane.status)
		require.Equal(t, gwID, plane.pod.GatewaySPIFFEID)
		require.Equal(t, "/spiffe-workload-api", plane.pod.SPIFFESocketDir)
		require.Equal(t, "spire-agent.sock", plane.pod.SPIFFESocketFile)
		require.True(t, plane.pod.EnableSSH)
		require.Empty(t, plane.status.ServerCertSecretName)
		require.Equal(t, "dev-abc-data-plane-token", plane.status.AccessTokenSecretName)

		tokenSecret := &corev1.Secret{}
		require.NoError(t, kubeClient.Get(ctx, types.NamespacedName{Namespace: wsNamespace, Name: "dev-abc-data-plane-token"}, tokenSecret))
		firstToken := string(tokenSecret.Data[gateway.DefaultAccessTokenSecretKey])
		require.GreaterOrEqual(t, len(firstToken), dataplanesecrets.MinTokenSize)

		// Re-running reconcileDataPlane must be idempotent and keep the same token.
		_, err = reconciler.reconcileDataPlane(ctx, workspace, resolveTestWorkspaceConfig(t, reconciler, ctx, workspace))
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

		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme))
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

		workspace := &workspacesv1alpha1.Workspace{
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
			WithObjects(workspace).
			Build()

		reconciler := &WorkspaceReconciler{
			Client: kubeClient,
			Scheme: scheme,
			Config: newTestManagerConfigStore(t),
		}

		_, err := reconciler.reconcileDataPlane(context.Background(), workspace, resolveTestWorkspaceConfig(t, reconciler, context.Background(), workspace))
		require.ErrorContains(t, err, "data plane gateway SPIFFE ID is not configured")
	})

	t.Run("uses the Pod certificate signer", func(t *testing.T) {
		t.Parallel()

		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme))
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

		workspace := &workspacesv1alpha1.Workspace{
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
			WithObjects(workspace).
			Build()

		reconciler := &WorkspaceReconciler{
			Client: kubeClient,
			Scheme: scheme,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.DataPlane.GatewaySPIFFEID = "spiffe://cluster.example.com/ns/rc-system/sa/data-plane-gateway"
				cfg.DataPlane.PodCertificateSigner = " spiffe.io/spire "
			}),
		}

		plane, err := reconciler.reconcileDataPlane(t.Context(), workspace, resolveTestWorkspaceConfig(t, reconciler, t.Context(), workspace))
		require.NoError(t, err)
		require.NotNil(t, plane.pod)
		require.Equal(t, "spiffe.io/spire", plane.pod.PodCertificateSigner)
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
	cfg := resolveTestWorkspaceConfig(t, r, ctx, ws)
	plane, err := r.reconcileDataPlane(ctx, ws, cfg)
	require.Zero(t, plane)

	rej, ok := stderrors.AsType[*reconcilex.ConditionError](err)
	require.True(t, ok)
	require.Positive(t, rej.RequeueAfter)
	require.Equal(t, workspacesv1alpha1.WorkspaceReasonAccessTokenNotFound, rej.Reason)

	secret := &corev1.Secret{
		Name:      ref.Name,
		Namespace: ws.Namespace,
		Data:      map[string][]byte{ref.Key: make([]byte, dataplanesecrets.MinTokenSize)},
	}
	require.NoError(t, r.Create(ctx, secret))
	plane, err = r.reconcileDataPlane(ctx, ws, cfg)
	require.NoError(t, err)
	require.NotNil(t, plane.status)
	require.Equal(t, ref.Name, plane.status.AccessTokenSecretName)
}
