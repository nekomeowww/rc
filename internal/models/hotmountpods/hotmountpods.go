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

// Package hotmountpods provides stateless live Kubernetes queries and
// UID-guarded deletion for Workspace hot-mount helper and cleanup Pods.
package hotmountpods

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	// HelperLabel marks hot-mount helper Pods owned by a Workspace.
	HelperLabel = "workspaces.rc.ayaka.io/hot-mount-helper"
	// CleanupLabel marks hot-mount cleanup Pods owned by a Workspace.
	CleanupLabel = "workspaces.rc.ayaka.io/hot-mount-cleanup"
	// LabelValue is the label value set on hot-mount helper and cleanup Pods.
	LabelValue = "true"
)

// FindManyHelpersLiveOf lists all hot-mount helper Pods labeled for ws directly
// from the live APIReader (required before releasing Worktree write holders).
func FindManyHelpersLiveOf(s reconcilex.Session, ws *workspacesv1alpha1.Workspace) ([]corev1.Pod, error) {
	list, err := s.Kube().ListMany[*corev1.PodList](
		s,
		client.InNamespace(ws.Namespace),
		client.MatchingLabels{
			workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name,
			HelperLabel: LabelValue,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("list hot-mount helper Pods for Workspace %s: %w", ws.Name, err)
	}

	return list.Items, nil
}

// FindManyCleanupsLiveOf lists all hot-mount cleanup Pods labeled for ws
// directly from the live APIReader.
func FindManyCleanupsLiveOf(s reconcilex.Session, ws *workspacesv1alpha1.Workspace) ([]corev1.Pod, error) {
	list, err := s.Kube().ListMany[*corev1.PodList](
		s,
		client.InNamespace(ws.Namespace),
		client.MatchingLabels{
			workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name,
			CleanupLabel: LabelValue,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("list hot-mount cleanup Pods for Workspace %s: %w", ws.Name, err)
	}

	return list.Items, nil
}

// Delete deletes a hot-mount helper or cleanup Pod with a UID precondition.
// NotFound errors are ignored.
func Delete(s reconcilex.Session, pod *corev1.Pod) error {
	if pod == nil {
		return nil
	}

	_, err := s.Kube().DeleteOne(s, pod, client.Preconditions{UID: &pod.UID})
	if err != nil {
		return fmt.Errorf("delete hot-mount Pod %s: %w", pod.Name, err)
	}

	return nil
}
