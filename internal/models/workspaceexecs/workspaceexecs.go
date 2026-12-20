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

// Package workspaceexecs provides stateless Kubernetes queries and pure
// predicates for WorkspaceExec resources.
package workspaceexecs

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// TargetIndex is the field index and CRD selectable field for
// WorkspaceExec.Spec.TargetRef.Name.
const TargetIndex = "spec.targetRef.name"

// FindManyInWorkspace lists WorkspaceExecs targeting ws from the informer cache.
func FindManyInWorkspace(s reconcilex.Session, ws *workspacesv1alpha1.Workspace) ([]workspacesv1alpha1.WorkspaceExec, error) {
	list, err := s.Kube().ListCachedMany[*workspacesv1alpha1.WorkspaceExecList](
		s,
		client.InNamespace(ws.Namespace),
		client.MatchingFields{TargetIndex: ws.Name},
	)
	if err != nil {
		return nil, fmt.Errorf("list cached WorkspaceExecs for Workspace %s: %w", ws.Name, err)
	}

	return filterByTarget(list.Items, workspacesv1alpha1.WorkspaceExecTargetWorkspace, ws.Name), nil
}

// FindManyLiveInWorkspace lists WorkspaceExecs targeting ws directly from the
// live APIReader (used for pod-loss fencing and deletion boundaries).
func FindManyLiveInWorkspace(s reconcilex.Session, ws *workspacesv1alpha1.Workspace) ([]workspacesv1alpha1.WorkspaceExec, error) {
	list, err := s.Kube().ListMany[*workspacesv1alpha1.WorkspaceExecList](
		s,
		client.InNamespace(ws.Namespace),
		client.MatchingFields{TargetIndex: ws.Name},
	)
	if err != nil {
		return nil, fmt.Errorf("list WorkspaceExecs for Workspace %s: %w", ws.Name, err)
	}

	return filterByTarget(list.Items, workspacesv1alpha1.WorkspaceExecTargetWorkspace, ws.Name), nil
}

// FindManyInEnvironment lists WorkspaceExecs targeting the named
// WorkspaceEnvironment from the informer cache.
func FindManyInEnvironment(s reconcilex.Session, namespace, name string) ([]workspacesv1alpha1.WorkspaceExec, error) {
	list, err := s.Kube().ListCachedMany[*workspacesv1alpha1.WorkspaceExecList](
		s,
		client.InNamespace(namespace),
		client.MatchingFields{TargetIndex: name},
	)
	if err != nil {
		return nil, fmt.Errorf("list cached WorkspaceExecs for WorkspaceEnvironment %s: %w", name, err)
	}

	return filterByTarget(list.Items, workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment, name), nil
}

// IsActive reports whether exec has not yet reached a terminal phase.
func IsActive(exec *workspacesv1alpha1.WorkspaceExec) bool {
	return exec != nil && !exec.Status.Phase.Terminal()
}

// IsBoundToPod reports whether exec is bound to pod's exact Name and UID.
func IsBoundToPod(exec *workspacesv1alpha1.WorkspaceExec, pod *corev1.Pod) bool {
	return exec != nil && pod != nil &&
		exec.Status.RuntimePodName == pod.Name &&
		exec.Status.RuntimePodUID == string(pod.UID)
}

// HasActive reports whether any WorkspaceExec in items is still non-terminal.
func HasActive(items []workspacesv1alpha1.WorkspaceExec) bool {
	for i := range items {
		if IsActive(&items[i]) {
			return true
		}
	}

	return false
}

// HasActiveOnPod reports whether any non-terminal WorkspaceExec in items is
// bound to pod's exact Name and UID.
func HasActiveOnPod(items []workspacesv1alpha1.WorkspaceExec, pod *corev1.Pod) bool {
	if pod == nil {
		return false
	}

	for i := range items {
		if IsActive(&items[i]) && IsBoundToPod(&items[i], pod) {
			return true
		}
	}

	return false
}

func filterByTarget(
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
