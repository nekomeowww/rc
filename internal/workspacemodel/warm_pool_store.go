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

	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// WarmPoolStore reads warm Pods and volumes and transfers ownership one object at a time.
type WarmPoolStore struct {
	kube *reconcilex.Kube
}

// NewWarmPoolStore constructs a WarmPoolStore backed by kube.
func NewWarmPoolStore(kube *reconcilex.Kube) *WarmPoolStore {
	return &WarmPoolStore{kube: kube}
}

// ListManyAvailableIn returns all available warm Pods belonging to pool from
// the live APIReader.
func (s *WarmPoolStore) ListManyAvailableIn(ctx context.Context, pool *workspacesv1alpha1.WorkspaceWarmPool) ([]corev1.Pod, error) {
	return s.ListManyAvailableByName(ctx, pool.Namespace, pool.Name)
}

// ListManyAvailableByName returns all available warm Pods for poolName in
// namespace from the live APIReader.
func (s *WarmPoolStore) ListManyAvailableByName(ctx context.Context, namespace, poolName string) ([]corev1.Pod, error) {
	list, err := s.kube.ListMany[*corev1.PodList](
		ctx,
		client.InNamespace(namespace),
		client.MatchingLabels{
			WarmPoolNameLabel:  poolName,
			WarmPoolStateLabel: WarmPoolStateAvailable,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("list available warm Pods for pool %s: %w", poolName, err)
	}

	return list.Items, nil
}

// GetClaimedOneOf returns an active warm Pod already adopted by ws, or (nil,
// nil) if none exists.
func (s *WarmPoolStore) GetClaimedOneOf(ctx context.Context, ws *workspacesv1alpha1.Workspace) (*corev1.Pod, error) {
	list, err := s.kube.ListMany[*corev1.PodList](
		ctx,
		client.InNamespace(ws.Namespace),
		client.MatchingLabels{
			WorkspaceManagedByLabel: ws.Name,
			WarmPoolStateLabel:      WarmPoolStateClaimed,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("list claimed warm Pods for Workspace %s: %w", ws.Name, err)
	}

	for i := range list.Items {
		pod := &list.Items[i]
		if pod.DeletionTimestamp.IsZero() && metav1.IsControlledBy(pod, ws) {
			return pod, nil
		}
	}

	return nil, nil
}

// ClaimPod transfers the Pod and records the identities needed to resume PVC
// adoption after an interrupted write. The resource version fences competing claims.
func (s *WarmPoolStore) ClaimPod(ctx context.Context, workspace *workspacesv1alpha1.Workspace, idle *corev1.Pod, homeUID, dockerUID types.UID) error {
	idle.OwnerReferences = nil

	err := controllerutil.SetControllerReference(workspace, idle, s.kube.Scheme())
	if err != nil {
		return fmt.Errorf("set Workspace owner on warm Pod %s: %w", idle.Name, err)
	}

	if idle.Labels == nil {
		idle.Labels = map[string]string{}
	}

	idle.Labels[workspaceobj.WorkspaceManagedByLabel] = workspace.Name
	idle.Labels[workspaceobj.WarmPoolStateLabel] = workspaceobj.WarmPoolStateClaimed

	if idle.Annotations == nil {
		idle.Annotations = map[string]string{}
	}

	idle.Annotations[workspaceobj.WarmPoolAdoptedTopologyPendingAnnotation] = workspaceobj.WarmPoolTopologyPendingValue

	idle.Annotations[workspaceobj.WarmPodUIDAnnotation] = string(idle.UID)
	idle.Annotations[workspaceobj.WarmHomeUIDAnnotation] = string(homeUID)
	if dockerUID != "" {
		idle.Annotations[workspaceobj.WarmDockerUIDAnnotation] = string(dockerUID)
	}

	err = s.kube.Client().Update(ctx, idle)
	if err != nil {
		return fmt.Errorf("update warm Pod ownership: %w", err)
	}

	return nil
}

// TransferVolume changes ownership of one previously verified PVC, preserving
// the resource version from selection or the live recovery read.
func (s *WarmPoolStore) TransferVolume(ctx context.Context, workspace *workspacesv1alpha1.Workspace, pvc *corev1.PersistentVolumeClaim, dockerPVCName string) error {
	pvc.OwnerReferences = nil

	err := controllerutil.SetControllerReference(workspace, pvc, s.kube.Scheme())
	if err != nil {
		return fmt.Errorf("set Workspace owner on warm PVC %s: %w", pvc.Name, err)
	}

	if pvc.Labels == nil {
		pvc.Labels = map[string]string{}
	}

	pvc.Labels[workspaceobj.WorkspaceManagedByLabel] = workspace.Name
	pvc.Labels[workspaceobj.WarmPoolStateLabel] = workspaceobj.WarmPoolStateClaimed
	if pvc.Name == dockerPVCName {
		pvc.Labels[workspaceobj.WorkspaceVolumeRoleLabel] = workspaceobj.WorkspaceVolumeRoleEphemeralDocker
	}

	err = s.kube.Client().Update(ctx, pvc)
	if err != nil {
		return fmt.Errorf("update warm PVC ownership: %w", err)
	}

	return nil
}
