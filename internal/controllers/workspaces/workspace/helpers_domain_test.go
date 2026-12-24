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

	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
)

func resolveWorkspaceBase(
	ctx context.Context,
	reconciler *WorkspaceReconciler,
	ws *workspacesv1alpha1.Workspace,
) (*workspaceobj.ResolvedWorkspace, error) {
	mgrCfg, err := reconciler.resolveManagerConfig(ctx, ws)
	if err != nil {
		return nil, err
	}

	resolved, err := workspaceobj.PlanPlatform(ws, mgrCfg)
	if err != nil {
		return resolved, err
	}

	err = (&workspace.Workspace{Raw: ws, Plan: resolved}).ResolveEnvironments(ctx, reconciler.kube().Client())

	return resolved, err
}

// newTestDomainWorkspace wraps ws for a direct domain call, with its current
// status as the recorded status of the pass.
func newTestDomainWorkspace(ws *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace) *workspace.Workspace {
	return &workspace.Workspace{
		Raw:      ws,
		Plan:     resolved,
		Recorded: ws.Status.DeepCopy(),
	}
}

// recordTestArchiveStatus stands in for the status write between two passes:
// the archive status the last call planned becomes the recorded status.
func recordTestArchiveStatus(ws *workspace.Workspace) {
	ws.Recorded.StorageArchive = ws.Plan.StorageArchiveStatus.DeepCopy()
}

const worktreeHolderIndexName = workspace.WorktreeHolderIndex

const repositoryHolderIndexName = workspace.RepositoryHolderIndex

func repositoryHolderNames(obj client.Object) []string {
	return workspace.RepositoryHolderIndexValues(obj)
}

func worktreeHolderNames(obj client.Object) []string {
	worktree, ok := obj.(*repositoriesv1alpha1.Worktree)
	if !ok {
		return nil
	}

	return workspace.WorktreeHolderIndexValues(worktree)
}
