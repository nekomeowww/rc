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
	"strings"

	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// HotMountPodStore reads and prunes hot-mount helper and cleanup Pods belonging to a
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

const (
	reasonHotMountCleanup = "HotMountCleanup"
	reasonUnmounting      = "Unmounting"
)

// HotMountRetention keeps helpers for the current runtime and desired mounts.
// With only CleanupImage set, no helper is retained.
type HotMountRetention struct {
	CleanupImage    string
	RuntimeUID      types.UID
	Mounts          []workspaceobj.HotWorktreeMount
	ActiveProcesses bool
}

// HotMountPods describes a live observation. Helpers are safe to reuse only
// when Reason is empty. Exited identifies a requested mount that needs backoff.
type HotMountPods struct {
	CreateCleaner *corev1.Pod
	DeletePod     *corev1.Pod
	Preconditions client.Preconditions
	Helpers       map[string]*corev1.Pod
	Exited        *workspaceobj.HotWorktreeMount
	Reason        string
	Message       string
}

// DrainOne starts a node cleanup Pod or deletes one helper or cleaner.
// It returns true only after live reads have confirmed no Pods remain.
func (s *HotMountPodStore) DrainOne(ctx context.Context, workspace *workspacesv1alpha1.Workspace, cleanupImage string) (bool, error) {
	pods, err := s.Observe(ctx, workspace, HotMountRetention{CleanupImage: cleanupImage})
	if err != nil {
		return false, err
	}

	if pods.CreateCleaner != nil {
		err = s.kube.Client().Create(ctx, pods.CreateCleaner)
		if err != nil {
			return false, fmt.Errorf("create hot Worktree cleanup Pod: %w", err)
		}

		return false, nil
	}
	if pods.DeletePod != nil {
		_, err = s.kube.DeleteOne(ctx, pods.DeletePod, pods.Preconditions)
		return false, err
	}

	return pods.Reason == "", nil
}

// Observe reads live Pods and identifies at most one cleanup operation.
// A nonempty Reason requires another observation before starting helpers
// or releasing reservations.
func (s *HotMountPodStore) Observe(ctx context.Context, workspace *workspacesv1alpha1.Workspace, keep HotMountRetention) (*HotMountPods, error) {
	listed, err := s.ListManyHelpersOf(ctx, workspace)
	if err != nil {
		return nil, fmt.Errorf("list hot Worktree mount Pods: %w", err)
	}

	cleanupPods, err := s.ListManyCleanupsOf(ctx, workspace)
	if err != nil {
		return nil, fmt.Errorf("list hot Worktree cleanup Pods: %w", err)
	}

	current := make(map[string]*corev1.Pod, len(listed))
	for i := range listed {
		current[listed[i].Name] = &listed[i]
	}

	for index := range cleanupPods {
		cleaner := &cleanupPods[index]
		if !metav1.IsControlledBy(cleaner, workspace) {
			return &HotMountPods{Reason: reasonUnmounting, Message: fmt.Sprintf("Hot mount cleanup Pod %s is not owned by this Workspace", cleaner.Name)}, nil
		}

		helperName := strings.TrimSuffix(cleaner.Name, "-clean")
		if current[helperName] == nil {
			result := &HotMountPods{Reason: reasonUnmounting, Message: "Hot Worktree cleanup Pod is stopping"}
			if cleaner.DeletionTimestamp.IsZero() {
				result.DeletePod = cleaner
				result.Preconditions = client.Preconditions{UID: &cleaner.UID, ResourceVersion: &cleaner.ResourceVersion}
			}

			return result, nil
		}
	}

	wanted := make(map[string]workspaceobj.HotWorktreeMount, len(keep.Mounts))
	for _, mount := range keep.Mounts {
		wanted[workspaceobj.HotMountHelperName(workspace, mount)] = mount
	}

	for index := range listed {
		pod := &listed[index]
		if !metav1.IsControlledBy(pod, workspace) {
			return &HotMountPods{
				Reason:  "HotMountConflict",
				Message: fmt.Sprintf("Hot mount Pod %s is not owned by this Workspace", pod.Name),
			}, nil
		}

		mount, exists := wanted[pod.Name]

		if conditions.IsPodTerminal(pod) { //nolint:nestif // An exited helper requires node cleanup before deletion.
			cleaner := new(corev1.Pod)

			key := client.ObjectKey{Name: pod.Name + "-clean", Namespace: workspace.Namespace}

			err = s.kube.GetLive(ctx, key, cleaner)
			if err != nil {
				if !errors.IsNotFound(err) {
					return nil, fmt.Errorf("get hot Worktree cleanup Pod: %w", err)
				}

				cleaner, err = workspaceobj.HotMountCleanupPod(workspace, pod, keep.CleanupImage)
				if err != nil {
					return nil, err
				}

				err := controllerutil.SetControllerReference(workspace, cleaner, s.kube.Scheme())
				if err != nil {
					return nil, fmt.Errorf("set Workspace owner on hot Worktree cleanup Pod: %w", err)
				}

				return &HotMountPods{CreateCleaner: cleaner, Reason: reasonHotMountCleanup, Message: "Cleaning up failed hot Worktree mount"}, nil
			}

			if !metav1.IsControlledBy(cleaner, workspace) {
				return nil, fmt.Errorf("hot Worktree cleanup Pod %s is not owned by this Workspace", cleaner.Name)
			}

			if cleaner.Status.Phase == corev1.PodFailed {
				return &HotMountPods{Reason: reasonHotMountCleanup, Message: "Hot Worktree mount cleanup failed"}, nil
			}

			if cleaner.Status.Phase != corev1.PodSucceeded {
				return &HotMountPods{Reason: reasonHotMountCleanup, Message: "Cleaning up failed hot Worktree mount"}, nil
			}

			// An exited helper (for example after a node reboot restarted the runtime
			// container in place) no longer holds its mount once cleanup succeeded.
			// Replace it so the mount is published again; active processes do not
			// block this because nothing is mounted any more. Repeated exits without
			// becoming Ready enter per-mount exponential backoff.
			result := &HotMountPods{Reason: reasonUnmounting, Message: "Hot Worktree mount is stopping"}
			if pod.DeletionTimestamp.IsZero() {
				result.DeletePod = pod
				result.Preconditions = client.Preconditions{UID: &pod.UID}
			}
			if exists {
				result.Exited = &mount
				result.Reason = "HotMountFailed"
				result.Message = fmt.Sprintf("Hot Worktree mount %s exited; remounting", mount.Name)
			}

			return result, nil
		}
		if !exists || pod.Annotations[workspaceobj.HotMountSignatureAnnotation] != workspaceobj.HotMountSignature(mount) || pod.Annotations[workspaceobj.HotMountRuntimeUIDAnnotation] != string(keep.RuntimeUID) {
			if keep.ActiveProcesses {
				return &HotMountPods{
					Reason:  "HotUnmountBlocked",
					Message: "Stop active Workspace processes before removing a Worktree mount",
				}, nil
			}

			result := &HotMountPods{Reason: reasonUnmounting, Message: "Hot Worktree mount is stopping"}
			if pod.DeletionTimestamp.IsZero() {
				result.DeletePod = pod
				result.Preconditions = client.Preconditions{UID: &pod.UID, ResourceVersion: &pod.ResourceVersion}
			}

			return result, nil
		}
	}

	return &HotMountPods{Helpers: current}, nil
}
