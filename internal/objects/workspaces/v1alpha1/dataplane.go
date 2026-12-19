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
	"errors"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
)

// MinDataPlaneAccessTokenSize applies to both referenced and generated tokens.
const MinDataPlaneAccessTokenSize = 32

// PlanDataPlane validates the gateway identity and derives the runtime settings.
func (manager ReconciledManagerConfig) PlanDataPlane(spec *workspacesv1alpha1.WorkspaceDataPlaneSpec) (*rcplatform.WorkspaceDataPlanePodConfig, error) {
	cfg := manager.Effective.DataPlane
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

// ValidateDataPlaneToken checks a user-provided Secret. A nil Secret is missing.
func ValidateDataPlaneToken(secret *corev1.Secret, ref *corev1.SecretKeySelector, defaultKey string) *PlanRejection {
	if secret == nil {
		return RetryableRejection(workspacesv1alpha1.WorkspaceReasonAccessTokenNotFound, fmt.Sprintf("Data Plane access token Secret %s not found", ref.Name))
	}

	key := ref.Key
	if key == "" {
		key = defaultKey
	}

	token, exists := secret.Data[key]
	if !exists {
		return RetryableRejection(workspacesv1alpha1.WorkspaceReasonAccessTokenNotFound,
			fmt.Sprintf("Data Plane access token Secret %s is missing key %q", ref.Name, key),
		)
	}

	if len(token) < MinDataPlaneAccessTokenSize {
		return RetryableRejection(workspacesv1alpha1.WorkspaceReasonInvalidAccessToken,
			fmt.Sprintf("Data Plane access token in Secret %s/%s must be at least %d bytes", ref.Name, key, MinDataPlaneAccessTokenSize),
		)
	}

	return nil
}
