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

package worktreectrl

import (
	"context"

	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/api/equality"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/holders"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repoindex"
)

// worktreesForPod maps a Pod event to the Worktrees whose volume it mounts,
// and to the Worktrees that clone the Repository whose parent volume it
// mounts: clone admission waits until such Pods stop.
func worktreesForPod(cache client.Reader) handler.MapFunc {
	children := repoindex.WorktreesUsingPod(cache)
	clones := repoindex.ForPod(cache, repoindex.CloningWorktrees)

	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		return append(children(ctx, obj), clones(ctx, obj)...)
	}
}

// worktreesOfWorkspaces maps Workspaces to the Worktrees their specs mount.
func worktreesOfWorkspaces(ctx context.Context, workspaces ...*workspacesv1alpha1.Workspace) []reconcile.Request {
	return lo.FlatMap(workspaces, func(workspace *workspacesv1alpha1.Workspace, _ int) []reconcile.Request {
		return holders.WorktreesOf(ctx, workspace)
	})
}

// workspaceMountsChanged passes the Workspace events that can change what a
// Worktree waits for: creation, deletion, a spec change, and the start or
// end of its deletion. Status updates pass nothing.
var workspaceMountsChanged = predicate.Funcs{
	UpdateFunc: func(e event.UpdateEvent) bool {
		return e.ObjectOld.GetGeneration() != e.ObjectNew.GetGeneration() ||
			!e.ObjectOld.GetDeletionTimestamp().Equal(e.ObjectNew.GetDeletionTimestamp()) ||
			!equality.Semantic.DeepEqual(e.ObjectOld.GetFinalizers(), e.ObjectNew.GetFinalizers())
	},
}
