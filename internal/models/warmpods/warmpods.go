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

// Package warmpods provides selectors, live Kubernetes queries, and getters
// for WorkspaceWarmPool Pods.
package warmpods

import (
	"context"
	"fmt"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

const (
	// PoolNameLabel identifies the WorkspaceWarmPool that provisioned a Pod or PVC.
	PoolNameLabel = metadata.LabelWarmPool
	// StateLabel tracks whether a warm Pod or PVC is available or claimed.
	StateLabel = metadata.LabelWarmPoolState
	// StateAvailable marks an unclaimed warm Pod or PVC.
	StateAvailable = "available"
	// StateClaimed marks a warm Pod or PVC adopted by a Workspace.
	StateClaimed = "claimed"
)

// AvailableIn selects the available warm Pods of poolName in namespace.
func AvailableIn(namespace, poolName string) []client.ListOption {
	return []client.ListOption{
		client.InNamespace(namespace),
		client.MatchingLabels{
			PoolNameLabel: poolName,
			StateLabel:    StateAvailable,
		},
	}
}

// ClaimedBy selects the warm Pods labeled as claimed by ws. Callers still
// check that ws controls each one.
func ClaimedBy(ws *workspacesv1alpha1.Workspace) []client.ListOption {
	return []client.ListOption{
		client.InNamespace(ws.Namespace),
		client.MatchingLabels{
			workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name,
			StateLabel: StateClaimed,
		},
	}
}

// FindManyClaimedLiveOf returns every warm Pod adopted by ws from the live
// APIReader, terminating ones included.
func FindManyClaimedLiveOf(ctx context.Context, live client.Reader, ws *workspacesv1alpha1.Workspace) ([]corev1.Pod, error) {
	list := new(corev1.PodList)

	err := live.List(ctx, list, ClaimedBy(ws)...)
	if err != nil {
		return nil, fmt.Errorf("list claimed warm Pods for Workspace %s: %w", ws.Name, err)
	}

	return lo.Filter(list.Items, func(pod corev1.Pod, _ int) bool {
		return metav1.IsControlledBy(&pod, ws)
	}), nil
}

// HomeClaimName returns the name of the home PersistentVolumeClaim mounted by
// pod, or "" if absent.
func HomeClaimName(pod *corev1.Pod) string {
	return volumeClaimName(pod, rcplatform.HomeVolumeName)
}

// DockerClaimName returns the name of the Docker data PersistentVolumeClaim
// mounted by pod, or "" if absent.
func DockerClaimName(pod *corev1.Pod) string {
	return volumeClaimName(pod, rcplatform.DockerDataVolumeName)
}

func volumeClaimName(pod *corev1.Pod, volumeName string) string {
	if pod == nil {
		return ""
	}

	for i := range pod.Spec.Volumes {
		v := &pod.Spec.Volumes[i]
		if v.Name == volumeName && v.PersistentVolumeClaim != nil {
			return v.PersistentVolumeClaim.ClaimName
		}
	}

	return ""
}
