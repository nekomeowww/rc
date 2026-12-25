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

// Package holders finds the owners of hold set entries on Repositories and
// Worktrees, so the controllers of both can sweep holders whose owner is gone,
// and maps owner deletions to the objects they held.
package holders

import (
	"context"
	"fmt"

	"github.com/samber/lo"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

// newOwner returns an empty object of a holder's kind, or nil for a kind
// that cannot be looked up. A holder of an unknown kind is never gone.
func newOwner(kind string) client.Object {
	switch kind {
	case worktreeobj.KindWorkspace:
		return new(workspacesv1alpha1.Workspace)
	case worktreeobj.KindWorktreeExec:
		return new(repositoriesv1alpha1.WorktreeExec)
	case volumeaccess.KindWorktree:
		return new(repositoriesv1alpha1.Worktree)
	case volumeaccess.KindRepositorySync:
		return new(repositoriesv1alpha1.RepositorySync)
	case volumeaccess.KindRepositoryExec:
		return new(repositoriesv1alpha1.RepositoryExec)
	case volumeaccess.KindRepository:
		return new(repositoriesv1alpha1.Repository)
	default:
		return nil
	}
}

// OwnerGone reports whether the incarnation that admitted holder no longer
// exists in reader. A same-name replacement counts as gone. Read from the
// cache to find candidates, and outside it before removing a holder.
func OwnerGone(ctx context.Context, reader client.Reader, namespace string, holder holdset.Holder) (bool, error) {
	owner := newOwner(holder.Kind)
	if owner == nil || holder.UID == "" {
		return false, nil
	}

	err := reader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: holder.Name}, owner)
	if apierrors.IsNotFound(err) {
		return true, nil
	}

	if err != nil {
		return false, fmt.Errorf("get %s %s: %w", holder.Kind, holder.Name, err)
	}

	return owner.GetUID() != holder.UID, nil
}

// AnyOwnerGone reports whether reader shows the owner of any holder in state
// gone.
func AnyOwnerGone(ctx context.Context, reader client.Reader, namespace string, state holdset.State) (bool, error) {
	for _, holder := range state.Holders {
		gone, err := OwnerGone(ctx, reader, namespace, holder)
		if err != nil || gone {
			return gone, err
		}
	}

	return false, nil
}

// OnDelete passes only delete events, so a watch on holder owners wakes the
// held object when an owner is removed without releasing its holder.
var OnDelete = predicate.Funcs{
	CreateFunc:  func(event.CreateEvent) bool { return false },
	UpdateFunc:  func(event.UpdateEvent) bool { return false },
	DeleteFunc:  func(event.DeleteEvent) bool { return true },
	GenericFunc: func(event.GenericEvent) bool { return false },
}

// RepositoriesOf maps a deleted holder owner to the Repositories its spec
// names.
func RepositoriesOf(_ context.Context, obj client.Object) []reconcile.Request {
	return requests(obj.GetNamespace(), repositoryNames(obj))
}

// WorktreesOf maps a deleted holder owner to the Worktrees its spec names.
func WorktreesOf(_ context.Context, obj client.Object) []reconcile.Request {
	return requests(obj.GetNamespace(), worktreeNames(obj))
}

var (
	_ handler.MapFunc = RepositoriesOf
	_ handler.MapFunc = WorktreesOf
)

func repositoryNames(obj client.Object) []string {
	switch typed := obj.(type) {
	case *repositoriesv1alpha1.RepositorySync:
		return []string{typed.Spec.RepositoryRef.Name}
	case *repositoriesv1alpha1.RepositoryExec:
		return []string{typed.Spec.RepositoryRef.Name}
	case *repositoriesv1alpha1.Worktree:
		return []string{typed.Spec.RepositoryRef.Name}
	case *workspacesv1alpha1.Workspace:
		return lo.FilterMap(typed.Spec.Mounts, func(mount workspacesv1alpha1.WorkspaceMount, _ int) (string, bool) {
			if mount.RepositoryRef == nil {
				return "", false
			}

			return mount.RepositoryRef.Name, true
		})
	default:
		return nil
	}
}

func worktreeNames(obj client.Object) []string {
	switch typed := obj.(type) {
	case *repositoriesv1alpha1.WorktreeExec:
		return []string{typed.Spec.WorktreeRef.Name}
	case *workspacesv1alpha1.Workspace:
		return lo.FilterMap(typed.Spec.Mounts, func(mount workspacesv1alpha1.WorkspaceMount, _ int) (string, bool) {
			if mount.WorktreeRef == nil {
				return "", false
			}

			return mount.WorktreeRef.Name, true
		})
	default:
		return nil
	}
}

func requests(namespace string, names []string) []reconcile.Request {
	return lo.FilterMap(names, func(name string, _ int) (reconcile.Request, bool) {
		return reconcile.Request{Namespace: namespace, Name: name}, name != ""
	})
}
