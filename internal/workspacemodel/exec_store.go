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

package workspacemodel

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// ExecStore queries WorkspaceExec resources scoped to a Workspace or
// WorkspaceEnvironment using the ExecutionTargetIndex selectable field.
type ExecStore struct {
	kube *reconcilex.Kube
}

// NewExecStore constructs an ExecStore backed by kube.
func NewExecStore(kube *reconcilex.Kube) *ExecStore {
	return &ExecStore{kube: kube}
}

// ListManyInWorkspace reads WorkspaceExecs targeting ws directly from the live
// APIReader.
func (s *ExecStore) ListManyInWorkspace(ctx context.Context, ws *workspacesv1alpha1.Workspace) ([]workspacesv1alpha1.WorkspaceExec, error) {
	list, err := s.kube.ListMany[*workspacesv1alpha1.WorkspaceExecList](
		ctx,
		client.InNamespace(ws.Namespace),
		client.MatchingFields{ExecutionTargetIndex: ws.Name},
	)
	if err != nil {
		return nil, fmt.Errorf("list WorkspaceExecs for Workspace %s: %w", ws.Name, err)
	}

	return filterExecsByTarget(list.Items, workspacesv1alpha1.WorkspaceExecTargetWorkspace, ws.Name), nil
}

// ListCachedManyInWorkspace reads WorkspaceExecs targeting ws from the informer
// cache.
func (s *ExecStore) ListCachedManyInWorkspace(ctx context.Context, ws *workspacesv1alpha1.Workspace) ([]workspacesv1alpha1.WorkspaceExec, error) {
	list, err := s.kube.ListCachedMany[*workspacesv1alpha1.WorkspaceExecList](
		ctx,
		client.InNamespace(ws.Namespace),
		client.MatchingFields{ExecutionTargetIndex: ws.Name},
	)
	if err != nil {
		return nil, fmt.Errorf("list cached WorkspaceExecs for Workspace %s: %w", ws.Name, err)
	}

	return filterExecsByTarget(list.Items, workspacesv1alpha1.WorkspaceExecTargetWorkspace, ws.Name), nil
}

// ListCachedManyInEnvironment reads WorkspaceExecs targeting the named
// WorkspaceEnvironment from the informer cache.
func (s *ExecStore) ListCachedManyInEnvironment(ctx context.Context, namespace, name string) ([]workspacesv1alpha1.WorkspaceExec, error) {
	list, err := s.kube.ListCachedMany[*workspacesv1alpha1.WorkspaceExecList](
		ctx,
		client.InNamespace(namespace),
		client.MatchingFields{ExecutionTargetIndex: name},
	)
	if err != nil {
		return nil, fmt.Errorf("list cached WorkspaceExecs for WorkspaceEnvironment %s: %w", name, err)
	}

	return filterExecsByTarget(list.Items, workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment, name), nil
}

// HasActiveOnPod reports whether any non-terminal WorkspaceExec targeting ws is
// currently bound to pod's exact Name and UID, read from the live APIReader.
func (s *ExecStore) HasActiveOnPod(ctx context.Context, ws *workspacesv1alpha1.Workspace, pod *corev1.Pod) (bool, error) {
	if pod == nil {
		return false, nil
	}

	items, err := s.ListManyInWorkspace(ctx, ws)
	if err != nil {
		return false, err
	}

	for i := range items {
		exec := &items[i]
		if exec.Status.RuntimePodName == pod.Name &&
			exec.Status.RuntimePodUID == string(pod.UID) &&
			!exec.Status.Phase.Terminal() {
			return true, nil
		}
	}

	return false, nil
}

// HasActiveInEnvironment reports whether any non-terminal WorkspaceExec targets
// the named WorkspaceEnvironment, read from the informer cache.
func (s *ExecStore) HasActiveInEnvironment(ctx context.Context, namespace, name string) (bool, error) {
	items, err := s.ListCachedManyInEnvironment(ctx, namespace, name)
	if err != nil {
		return false, err
	}

	for i := range items {
		if !items[i].Status.Phase.Terminal() {
			return true, nil
		}
	}

	return false, nil
}

func filterExecsByTarget(
	items []workspacesv1alpha1.WorkspaceExec,
	kind workspacesv1alpha1.WorkspaceExecTargetKind,
	name string,
) []workspacesv1alpha1.WorkspaceExec {
	out := make([]workspacesv1alpha1.WorkspaceExec, 0, len(items))

	for i := range items {
		item := items[i]
		if item.Spec.TargetRef.Kind == kind && item.Spec.TargetRef.Name == name {
			out = append(out, item)
		}
	}

	return out
}
