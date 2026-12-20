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

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
)

const (
	reasonManagerConfigChanged = "ManagerConfigChanged"
)

func (r *WorkspaceReconciler) resolveManagerConfig(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (workspaceobj.ReconciledManagerConfig, error) {
	snap := r.Config.Current()
	if snap == nil {
		return workspaceobj.ReconciledManagerConfig{}, stderrors.New("manager config store is not configured")
	}

	target := snap.Resolved().ForWorkspace(workspace)
	target.Rollouts.RecordMetrics(ctx, r.RolloutMetrics)

	return workspaceobj.ReconcileHomeConfig(target, r.StorageArchive), nil
}
