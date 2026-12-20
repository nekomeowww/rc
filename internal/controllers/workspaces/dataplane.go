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

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/dataplanesecrets"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
)

type dataPlane struct {
	pod    *rcplatform.WorkspaceDataPlanePodConfig
	status *workspacesv1alpha1.WorkspaceDataPlaneStatus
}

// reconcileDataPlane prepares the access token Secret and SPIFFE/SPIRE Pod
// wiring for a Workspace with spec.dataPlane.enabled == true.
func (r *WorkspaceReconciler) reconcileDataPlane(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	cfg workspaceobj.ReconciledManagerConfig,
) (dataPlane, error) {
	if workspace.Spec.DataPlane == nil || !workspace.Spec.DataPlane.Enabled {
		return dataPlane{}, nil
	}

	gatewayID := strings.TrimSpace(cfg.Effective.DataPlane.GatewaySPIFFEID)
	if gatewayID == "" {
		return dataPlane{}, errors.New("data plane gateway SPIFFE ID is not configured (set --data-plane-gateway-spiffe-id)")
	}

	session := reconcilex.NewSession(ctx, r.kube())

	var tokenSecretName string

	if ref := workspace.Spec.DataPlane.AccessTokenSecretRef; ref != nil {
		secret, err := dataplanesecrets.FindOne(session, workspace.Namespace, ref.Name)
		if err != nil {
			return dataPlane{}, fmt.Errorf("get Data Plane token Secret %s: %w", ref.Name, err)
		}

		err = dataplanesecrets.ValidateExternal(secret, ref.Name, ref.Key, workspaceDependencyRequeue)
		if err != nil {
			return dataPlane{}, err
		}

		tokenSecretName = ref.Name
	} else {
		var err error

		tokenSecretName, err = dataplanesecrets.UpsertGenerated(session, workspace)
		if err != nil {
			return dataPlane{}, err
		}
	}

	socketDir := strings.TrimSpace(cfg.Effective.DataPlane.SPIFFESocketDir)
	if socketDir == "" {
		socketDir = providerspiffe.DefaultSocketDir
	}

	return dataPlane{
		pod: &rcplatform.WorkspaceDataPlanePodConfig{
			SPIFFESocketDir:      socketDir,
			SPIFFESocketFile:     providerspiffe.DefaultSocketFile,
			GatewaySPIFFEID:      gatewayID,
			PodCertificateSigner: strings.TrimSpace(cfg.Effective.DataPlane.PodCertificateSigner),
			EnableSSH:            workspace.Spec.DataPlane.SSH != nil && workspace.Spec.DataPlane.SSH.Enabled,
		},
		status: &workspacesv1alpha1.WorkspaceDataPlaneStatus{
			AccessTokenSecretName: tokenSecretName,
		},
	}, nil
}
