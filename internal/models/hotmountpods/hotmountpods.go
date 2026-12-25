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

// Package hotmountpods provides stateless list selectors and cached and live
// Kubernetes queries for Workspace hot-mount helper and cleanup Pods. The
// Workspace controller creates and deletes them through its reconcilex pass.
package hotmountpods

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

const (
	// HelperLabel marks hot-mount helper Pods owned by a Workspace.
	HelperLabel = metadata.LabelHotMountHelper
	// CleanupLabel marks hot-mount cleanup Pods owned by a Workspace.
	CleanupLabel = metadata.LabelHotMountCleanup
	// LabelValue is the label value set on hot-mount helper and cleanup Pods.
	LabelValue = "true"
)

// HelpersOf returns the list options that select the hot-mount helper Pods of
// ws.
func HelpersOf(ws *workspacesv1alpha1.Workspace) []client.ListOption {
	return []client.ListOption{
		client.InNamespace(ws.Namespace),
		client.MatchingLabels{
			workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name,
			HelperLabel: LabelValue,
		},
	}
}

// CleanupsOf returns the list options that select the hot-mount cleanup Pods
// of ws.
func CleanupsOf(ws *workspacesv1alpha1.Workspace) []client.ListOption {
	return []client.ListOption{
		client.InNamespace(ws.Namespace),
		client.MatchingLabels{
			workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name,
			CleanupLabel: LabelValue,
		},
	}
}

// FindManyHelpersOf lists hot-mount helper Pods labeled for ws from the
// informer cache (for steady-state running reconciliation where Owns(Pod) keeps
// the cache current).
func FindManyHelpersOf(ctx context.Context, kube client.Reader, ws *workspacesv1alpha1.Workspace) ([]corev1.Pod, error) {
	list := new(corev1.PodList)
	err := kube.List(ctx, list, HelpersOf(ws)...)
	if err != nil {
		return nil, fmt.Errorf("list hot-mount helper Pods for Workspace %s: %w", ws.Name, err)
	}

	return list.Items, nil
}

// FindManyHelpersLiveOf lists all hot-mount helper Pods labeled for ws directly
// from the live APIReader (required before releasing Worktree write holders).
func FindManyHelpersLiveOf(ctx context.Context, live client.Reader, ws *workspacesv1alpha1.Workspace) ([]corev1.Pod, error) {
	list := new(corev1.PodList)
	err := live.List(ctx, list, HelpersOf(ws)...)
	if err != nil {
		return nil, fmt.Errorf("list hot-mount helper Pods for Workspace %s: %w", ws.Name, err)
	}

	return list.Items, nil
}

// FindManyCleanupsOf lists hot-mount cleanup Pods labeled for ws from the
// informer cache.
func FindManyCleanupsOf(ctx context.Context, kube client.Reader, ws *workspacesv1alpha1.Workspace) ([]corev1.Pod, error) {
	list := new(corev1.PodList)
	err := kube.List(ctx, list, CleanupsOf(ws)...)
	if err != nil {
		return nil, fmt.Errorf("list hot-mount cleanup Pods for Workspace %s: %w", ws.Name, err)
	}

	return list.Items, nil
}

// FindManyCleanupsLiveOf lists all hot-mount cleanup Pods labeled for ws
// directly from the live APIReader.
func FindManyCleanupsLiveOf(ctx context.Context, live client.Reader, ws *workspacesv1alpha1.Workspace) ([]corev1.Pod, error) {
	list := new(corev1.PodList)
	err := live.List(ctx, list, CleanupsOf(ws)...)
	if err != nil {
		return nil, fmt.Errorf("list hot-mount cleanup Pods for Workspace %s: %w", ws.Name, err)
	}

	return list.Items, nil
}

// FindOneCleanupLive reads a specific hot-mount cleanup Pod directly from the
// live APIReader. It returns (nil, nil) when absent.
func FindOneCleanupLive(ctx context.Context, live client.Reader, namespace, name string) (*corev1.Pod, error) {
	pod := new(corev1.Pod)
	err := live.Get(ctx, client.ObjectKey{
		Namespace: namespace,
		Name:      name,
	}, pod)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("get hot-mount cleanup Pod %s: %w", name, err)
	}

	return pod, nil
}
