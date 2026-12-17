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

// HotMountPodStore queries hot-mount helper and cleanup Pods belonging to a
// Workspace directly from the live APIReader.
type HotMountPodStore struct {
	kube *reconcilex.Kube
}

// NewHotMountPodStore constructs a HotMountPodStore backed by kube.
func NewHotMountPodStore(kube *reconcilex.Kube) *HotMountPodStore {
	return &HotMountPodStore{kube: kube}
}

// ListManyHelpersOf returns all hot-mount helper Pods labeled for ws from the
// live APIReader.
func (s *HotMountPodStore) ListManyHelpersOf(ctx context.Context, ws *workspacesv1alpha1.Workspace) ([]corev1.Pod, error) {
	list, err := s.kube.ListMany[*corev1.PodList](
		ctx,
		client.InNamespace(ws.Namespace),
		client.MatchingLabels{
			WorkspaceManagedByLabel: ws.Name,
			HotMountHelperLabel:     HotMountLabelValue,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("list hot-mount helper Pods for Workspace %s: %w", ws.Name, err)
	}

	return list.Items, nil
}

// ListManyCleanupsOf returns all hot-mount cleanup Pods labeled for ws from the
// live APIReader.
func (s *HotMountPodStore) ListManyCleanupsOf(ctx context.Context, ws *workspacesv1alpha1.Workspace) ([]corev1.Pod, error) {
	list, err := s.kube.ListMany[*corev1.PodList](
		ctx,
		client.InNamespace(ws.Namespace),
		client.MatchingLabels{
			WorkspaceManagedByLabel: ws.Name,
			HotMountCleanupLabel:    HotMountLabelValue,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("list hot-mount cleanup Pods for Workspace %s: %w", ws.Name, err)
	}

	return list.Items, nil
}
