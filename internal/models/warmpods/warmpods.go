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

// Package warmpods provides stateless live Kubernetes queries, getters, and
// CAS-guarded deletion for WorkspaceWarmPool Pods.
package warmpods

import (
	"fmt"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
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

// FindManyAvailableLiveIn lists all available warm Pods belonging to pool
// directly from the live APIReader.
func FindManyAvailableLiveIn(s reconcilex.Session, pool *workspacesv1alpha1.WorkspaceWarmPool) ([]corev1.Pod, error) {
	return FindManyAvailableLiveByName(s, pool.Namespace, pool.Name)
}

// FindManyAvailableLiveByName lists all available warm Pods for poolName in
// namespace directly from the live APIReader.
func FindManyAvailableLiveByName(s reconcilex.Session, namespace, poolName string) ([]corev1.Pod, error) {
	list, err := s.Kube().ListMany[*corev1.PodList](
		s,
		client.InNamespace(namespace),
		client.MatchingLabels{
			PoolNameLabel: poolName,
			StateLabel:    StateAvailable,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("list available warm Pods for pool %s: %w", poolName, err)
	}

	return list.Items, nil
}

// FindManyAvailableByName lists the available warm Pods for poolName in
// namespace from the cache. A Pod the cache still shows as available may
// already be claimed; adopting it then fails its compare-and-swap.
func FindManyAvailableByName(s reconcilex.Session, namespace, poolName string) ([]corev1.Pod, error) {
	list := new(corev1.PodList)

	err := s.Kube().Client().List(
		s,
		list,
		client.InNamespace(namespace),
		client.MatchingLabels{
			PoolNameLabel: poolName,
			StateLabel:    StateAvailable,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("list available warm Pods for pool %s: %w", poolName, err)
	}

	return list.Items, nil
}

// FindOneClaimedLiveOf returns an active warm Pod already adopted by ws from
// the live APIReader, or (nil, nil) if none exists.
func FindOneClaimedLiveOf(s reconcilex.Session, ws *workspacesv1alpha1.Workspace) (*corev1.Pod, error) {
	pods, err := FindManyClaimedLiveOf(s, ws)
	if err != nil {
		return nil, err
	}

	for i := range pods {
		if pods[i].DeletionTimestamp.IsZero() {
			return &pods[i], nil
		}
	}

	return nil, nil
}

// FindManyClaimedLiveOf returns every warm Pod adopted by ws from the live
// APIReader, terminating ones included.
func FindManyClaimedLiveOf(s reconcilex.Session, ws *workspacesv1alpha1.Workspace) ([]corev1.Pod, error) {
	list, err := s.Kube().ListMany[*corev1.PodList](
		s,
		client.InNamespace(ws.Namespace),
		client.MatchingLabels{
			workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name,
			StateLabel: StateClaimed,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("list claimed warm Pods for Workspace %s: %w", ws.Name, err)
	}

	return lo.Filter(list.Items, func(pod corev1.Pod, _ int) bool {
		return metav1.IsControlledBy(&pod, ws)
	}), nil
}

// DeleteWithRV deletes an idle warm Pod with a ResourceVersion precondition so
// a Pod concurrently claimed by a Workspace is never deleted out from under it.
// It returns (false, nil) when the Pod was already deleted or conflicted with a
// concurrent claim.
func DeleteWithRV(s reconcilex.Session, pod *corev1.Pod) (bool, error) {
	if pod == nil {
		return false, nil
	}

	rv := pod.ResourceVersion

	deleted, err := s.Kube().DeleteOne(s, pod, client.Preconditions{ResourceVersion: &rv})
	if err != nil {
		if apierrors.IsConflict(err) {
			return false, nil
		}

		return false, fmt.Errorf("delete warm Pod %s: %w", pod.Name, err)
	}

	return deleted, nil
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
