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
	"errors"
	"fmt"
	"strings"

	"github.com/nekomeowww/xo"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/datad/gateway"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
)

const minDataPlaneAccessTokenSize = 32

type dataPlane struct {
	pod    *rcplatform.WorkspaceDataPlanePodConfig
	status *workspacesv1alpha1.WorkspaceDataPlaneStatus
}

// reconcileDataPlane prepares the access token Secret and SPIFFE/SPIRE Pod
// wiring for a Workspace with spec.dataPlane.enabled == true.
func (r *WorkspaceReconciler) reconcileDataPlane(ctx context.Context, workspace *workspacesv1alpha1.Workspace, cfg workspaceobj.ReconciledManagerConfig) (dataPlane, error) {
	if workspace.Spec.DataPlane == nil || !workspace.Spec.DataPlane.Enabled {
		return dataPlane{}, nil
	}

	gatewayID := strings.TrimSpace(cfg.Effective.DataPlane.GatewaySPIFFEID)
	if gatewayID == "" {
		return dataPlane{}, errors.New("data plane gateway SPIFFE ID is not configured (set --data-plane-gateway-spiffe-id)")
	}

	tokenSecretName, err := r.ensureDataPlaneAccessToken(ctx, workspace)
	if err != nil {
		return dataPlane{}, err
	}

	socketDir := strings.TrimSpace(cfg.Effective.DataPlane.SPIFFESocketDir)
	if socketDir == "" {
		socketDir = providerspiffe.DefaultSocketDir
	}

	podConfig := &rcplatform.WorkspaceDataPlanePodConfig{
		SPIFFESocketDir:      socketDir,
		SPIFFESocketFile:     providerspiffe.DefaultSocketFile,
		GatewaySPIFFEID:      gatewayID,
		PodCertificateSigner: strings.TrimSpace(cfg.Effective.DataPlane.PodCertificateSigner),
		EnableSSH:            workspace.Spec.DataPlane.SSH != nil && workspace.Spec.DataPlane.SSH.Enabled,
	}
	status := &workspacesv1alpha1.WorkspaceDataPlaneStatus{
		AccessTokenSecretName: tokenSecretName,
	}

	return dataPlane{pod: podConfig, status: status}, nil
}

func (r *WorkspaceReconciler) ensureDataPlaneAccessToken(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (string, error) {
	if ref := workspace.Spec.DataPlane.AccessTokenSecretRef; ref != nil {
		secret := &corev1.Secret{}

		err := r.Get(ctx, types.NamespacedName{Namespace: workspace.Namespace, Name: ref.Name}, secret)
		if err != nil {
			if apierrors.IsNotFound(err) {
				return "", reconcilex.RetryableRejection(
					workspacesv1alpha1.WorkspaceReasonAccessTokenNotFound,
					fmt.Sprintf("Data Plane access token Secret %s not found", ref.Name),
					workspaceDependencyRequeue,
				)
			}

			return "", fmt.Errorf("get: %w", err)
		}

		key := ref.Key
		if key == "" {
			key = gateway.DefaultAccessTokenSecretKey
		}

		token, exists := secret.Data[key]
		if !exists {
			return "", reconcilex.RetryableRejection(
				workspacesv1alpha1.WorkspaceReasonAccessTokenNotFound,
				fmt.Sprintf("Data Plane access token Secret %s is missing key %q", ref.Name, key),
				workspaceDependencyRequeue,
			)
		}

		if len(token) < minDataPlaneAccessTokenSize {
			return "", reconcilex.RetryableRejection(
				workspacesv1alpha1.WorkspaceReasonInvalidAccessToken,
				fmt.Sprintf("Data Plane access token in Secret %s/%s must be at least %d bytes", ref.Name, key, minDataPlaneAccessTokenSize),
				workspaceDependencyRequeue,
			)
		}

		return ref.Name, nil
	}

	secretName := workspaceobj.DataPlaneTokenSecretName(workspace.Name)
	existing := &corev1.Secret{}

	getErr := r.Get(ctx, types.NamespacedName{Namespace: workspace.Namespace, Name: secretName}, existing)

	notFound := false
	if getErr != nil {
		if !apierrors.IsNotFound(getErr) {
			return "", fmt.Errorf("get: %w", getErr)
		}

		notFound = true
	} else if len(existing.Data[gateway.DefaultAccessTokenSecretKey]) >= minDataPlaneAccessTokenSize {
		return secretName, nil
	}

	rawToken := xo.RandomHashString(minDataPlaneAccessTokenSize)

	secret := &corev1.Secret{
		Name:      secretName,
		Namespace: workspace.Namespace,
		Type:      corev1.SecretTypeOpaque,
		Data: map[string][]byte{
			gateway.DefaultAccessTokenSecretKey: []byte(rawToken),
		},
	}

	err := controllerutil.SetControllerReference(workspace, secret, r.Scheme)
	if err != nil {
		return "", fmt.Errorf("set controller reference: %w", err)
	}

	if notFound {
		createErr := r.Create(ctx, secret)
		if createErr != nil && !apierrors.IsAlreadyExists(createErr) {
			return "", fmt.Errorf("create: %w", createErr)
		}
	} else {
		existing.Data = secret.Data

		err := controllerutil.SetControllerReference(workspace, existing, r.Scheme)
		if err != nil {
			return "", fmt.Errorf("set controller reference: %w", err)
		}

		updateErr := r.Update(ctx, existing)
		if updateErr != nil {
			return "", fmt.Errorf("update: %w", updateErr)
		}
	}

	return secretName, nil
}
