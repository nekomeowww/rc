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
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/datad/gateway"
)

func TestReconcileDataPlaneSPIFFEAndTokenIdempotency(t *testing.T) {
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
		Client:                   kubeClient,
		Scheme:                   scheme,
		DataPlaneGatewaySPIFFEID: gwID,
	}

	ctx := context.Background()
	podCfg, status, reason, message, err := reconciler.reconcileDataPlane(ctx, workspace, reconciler.resolveManagerConfig(ctx, workspace))
	require.NoError(t, err)
	require.Empty(t, reason)
	require.Empty(t, message)
	require.NotNil(t, podCfg)
	require.NotNil(t, status)
	require.Equal(t, gwID, podCfg.GatewaySPIFFEID)
	require.Equal(t, "/spiffe-workload-api", podCfg.SPIFFESocketDir)
	require.Equal(t, "spire-agent.sock", podCfg.SPIFFESocketFile)
	require.True(t, podCfg.EnableSSH)
	require.Empty(t, status.ServerCertSecretName)
	require.Equal(t, "dev-abc-data-plane-token", status.AccessTokenSecretName)

	tokenSecret := &corev1.Secret{}
	require.NoError(t, kubeClient.Get(ctx, types.NamespacedName{Namespace: wsNamespace, Name: "dev-abc-data-plane-token"}, tokenSecret))
	firstToken := string(tokenSecret.Data[gateway.DefaultAccessTokenSecretKey])
	require.GreaterOrEqual(t, len(firstToken), minDataPlaneAccessTokenSize)

	// Re-running reconcileDataPlane must be idempotent and keep the same token.
	_, _, reason, _, err = reconciler.reconcileDataPlane(ctx, workspace, reconciler.resolveManagerConfig(ctx, workspace)) //nolint:dogsled // test only inspects reason and error
	require.NoError(t, err)
	require.Empty(t, reason)

	tokenSecret2 := &corev1.Secret{}
	require.NoError(t, kubeClient.Get(ctx, types.NamespacedName{Namespace: wsNamespace, Name: "dev-abc-data-plane-token"}, tokenSecret2))
	require.Equal(t, firstToken, string(tokenSecret2.Data[gateway.DefaultAccessTokenSecretKey]))

	// Must NOT create any CA or TLS Secret.
	caSecret := &corev1.Secret{}
	require.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, types.NamespacedName{Namespace: wsNamespace, Name: "rc-data-plane-ca"}, caSecret)))

	tlsSecret := &corev1.Secret{}
	require.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, types.NamespacedName{Namespace: wsNamespace, Name: "dev-abc-data-plane-tls"}, tlsSecret)))
}

func TestReconcileDataPlaneRequiresGatewaySPIFFEID(t *testing.T) {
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
	}

	_, _, _, _, err := reconciler.reconcileDataPlane(context.Background(), workspace, reconciler.resolveManagerConfig(context.Background(), workspace)) //nolint:dogsled // test only inspects error
	require.ErrorContains(t, err, "data plane gateway SPIFFE ID is not configured")
}

func TestReconcileDataPlanePodCertificateSigner(t *testing.T) {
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
		Client:                        kubeClient,
		Scheme:                        scheme,
		DataPlaneGatewaySPIFFEID:      "spiffe://cluster.example.com/ns/rc-system/sa/data-plane-gateway",
		DataPlanePodCertificateSigner: " spiffe.io/spire ",
	}

	podCfg, _, reason, _, err := reconciler.reconcileDataPlane(t.Context(), workspace, reconciler.resolveManagerConfig(t.Context(), workspace))
	require.NoError(t, err)
	require.Empty(t, reason)
	require.NotNil(t, podCfg)
	require.Equal(t, "spiffe.io/spire", podCfg.PodCertificateSigner)
}
