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

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
)

const (
	reasonManagerConfigChanged = "ManagerConfigChanged"
)

func (r *WorkspaceReconciler) effectiveManagerConfig(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
) workspaceobj.ReconciledManagerConfig {
	if resolved != nil && resolved.ManagerConfig.ResolvedHomeConfig != nil {
		return resolved.ManagerConfig
	}

	return r.resolveManagerConfig(ctx, workspace)
}

func (r *WorkspaceReconciler) resolveManagerConfig(ctx context.Context, workspace *workspacesv1alpha1.Workspace) workspaceobj.ReconciledManagerConfig {
	snap := r.Config.Current()
	if snap == nil {
		return r.staticManagerConfig(workspace)
	}

	target := snap.Resolved().ForWorkspace(workspace)
	target.Rollouts.RecordMetrics(ctx, r.RolloutMetrics)

	return workspaceobj.ReconcileHomeConfig(target, r.StorageArchive)
}

func (r *WorkspaceReconciler) staticManagerConfig(workspace *workspacesv1alpha1.Workspace) workspaceobj.ReconciledManagerConfig {
	cfg := r.Docker.StaticConfig(managerconfig.ManagerConfig{
		Runtime: managerconfig.RuntimeConfig{
			RunnerImage:         r.RunnerImage,
			WindowsRunnerImage:  r.WindowsRunnerImage,
			DarwinRunnerImage:   r.DarwinRunnerImage,
			DarwinWorkspaceRoot: r.DarwinWorkspaceRoot,
			RCKubeImage:         r.RCKubeImage,
			EnvToolsImage:       r.EnvToolsImage,
			LXCFSDir:            r.LXCFSDir,
			PodLevelResources:   new(r.PodLevelResources),
		},
		GPU: managerconfig.GPUConfig{
			Mode:           managerconfig.GPUModeExtended,
			Resource:       string(r.GPUResources.Count),
			MemoryResource: string(r.GPUResources.Memory),
			CoresResource:  string(r.GPUResources.Cores),
		},
		Needy: managerconfig.NeedyConfig{Image: r.NeedyImage},
		DataPlane: managerconfig.DataPlaneConfig{
			GatewaySPIFFEID:      r.DataPlaneGatewaySPIFFEID,
			SPIFFESocketDir:      r.DataPlaneSPIFFESocketDir,
			PodCertificateSigner: r.DataPlanePodCertificateSigner,
		},
	})

	return workspaceobj.ReconciledManagerConfig{
		ResolvedHomeConfig: cfg.ForWorkspace(workspace),
		Docker:             r.Docker.WithDefaults(),
		StorageArchive:     r.StorageArchive,
	}
}
