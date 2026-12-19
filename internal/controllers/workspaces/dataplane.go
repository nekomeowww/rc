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

	"github.com/nekomeowww/rc/internal/managerconfig"

	"github.com/nekomeowww/xo"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/datad/gateway"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
)

const minDataPlaneAccessTokenSize = 32

func validateDataPlaneConfig(cfg managerconfig.DataPlaneConfig, spec *workspacesv1alpha1.WorkspaceDataPlaneSpec) (*rcplatform.WorkspaceDataPlanePodConfig, error) {
	gatewayID := strings.TrimSpace(cfg.GatewaySPIFFEID)
	if gatewayID == "" {
		return nil, errors.New("data plane gateway SPIFFE ID is not configured (set --data-plane-gateway-spiffe-id)")
	}

	socketDir := strings.TrimSpace(cfg.SPIFFESocketDir)
	if socketDir == "" {
		socketDir = providerspiffe.DefaultSocketDir
	}

	podConfig := &rcplatform.WorkspaceDataPlanePodConfig{
		SPIFFESocketDir:      socketDir,
		SPIFFESocketFile:     providerspiffe.DefaultSocketFile,
		GatewaySPIFFEID:      gatewayID,
		PodCertificateSigner: strings.TrimSpace(cfg.PodCertificateSigner),
		EnableSSH:            spec.SSH != nil && spec.SSH.Enabled,
	}

	return podConfig, nil
}

func checkDataPlaneToken(secret *corev1.Secret, ref *corev1.SecretKeySelector, missing bool) *workspaceobj.PlanRejection {
	if missing {
		return workspaceobj.RetryableRejection(workspacesv1alpha1.WorkspaceReasonAccessTokenNotFound, fmt.Sprintf("Data Plane access token Secret %s not found", ref.Name))
	}

	key := ref.Key
	if key == "" {
		key = gateway.DefaultAccessTokenSecretKey
	}

	token, exists := secret.Data[key]
	if !exists {
		return workspaceobj.RetryableRejection(workspacesv1alpha1.WorkspaceReasonAccessTokenNotFound,
			fmt.Sprintf("Data Plane access token Secret %s is missing key %q", ref.Name, key),
		)
	}

	if len(token) < minDataPlaneAccessTokenSize {
		return workspaceobj.RetryableRejection(workspacesv1alpha1.WorkspaceReasonInvalidAccessToken,
			fmt.Sprintf("Data Plane access token in Secret %s/%s must be at least %d bytes", ref.Name, key, minDataPlaneAccessTokenSize),
		)
	}

	return nil
}

func validDataPlaneToken(secret *corev1.Secret) bool {
	return len(secret.Data[gateway.DefaultAccessTokenSecretKey]) >= minDataPlaneAccessTokenSize
}

func (r *WorkspaceReconciler) issueDataPlaneToken(ctx context.Context, workspace *workspacesv1alpha1.Workspace, secret *corev1.Secret) error {
	secret.Data = map[string][]byte{gateway.DefaultAccessTokenSecretKey: []byte(xo.RandomHashString(minDataPlaneAccessTokenSize))}
	err := controllerutil.SetControllerReference(workspace, secret, r.Scheme)
	if err != nil {
		return fmt.Errorf("set controller reference: %w", err)
	}
	if secret.ResourceVersion == "" {
		err = r.Create(ctx, secret)
		if err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create: %w", err)
		}

		return nil
	}

	err = r.Update(ctx, secret)
	if err != nil {
		return fmt.Errorf("update: %w", err)
	}

	return nil
}
