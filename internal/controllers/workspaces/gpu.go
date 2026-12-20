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
	"fmt"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/gpuclaimtemplates"
	"github.com/nekomeowww/rc/internal/models/runtimepods"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// reconcileWorkspaceDRA ensures the immutable ResourceClaimTemplate (verifying
// controller ownership and non-terminating state) and garbage-collects
// superseded templates once no runtime Pod references them.
func (r *WorkspaceReconciler) reconcileWorkspaceDRA(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	gpuPlan workspaceobj.PlannedWorkspaceGPU,
) error {
	session := reconcilex.NewSession(ctx, r.kube())
	activeTemplateName := ""

	if gpuPlan.DesiredTemplate != nil {
		err := gpuclaimtemplates.Upsert(session, workspace, gpuPlan.DesiredTemplate, workspaceDependencyRequeue)
		if err != nil {
			return err
		}

		activeTemplateName = gpuPlan.DesiredTemplate.Name
	}

	// Skip live Pod check while the runtime Pod is present in the informer
	// cache; superseded templates are only GC'd once no Pod references them.
	cachedPod, err := runtimepods.FindOneOf(session, workspace)
	if err != nil {
		return fmt.Errorf("check cached runtime Pod before ResourceClaimTemplate GC: %w", err)
	}

	if cachedPod != nil {
		return nil
	}

	pod, err := runtimepods.FindOneLiveOf(session, workspace)
	if err != nil {
		return fmt.Errorf("check runtime Pod absence before ResourceClaimTemplate GC: %w", err)
	}

	if pod == nil {
		return gpuclaimtemplates.DeleteSupersededOf(session, workspace, activeTemplateName)
	}

	return nil
}
