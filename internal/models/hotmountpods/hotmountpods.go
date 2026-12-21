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

// Package hotmountpods provides stateless cached and live Kubernetes queries,
// owner-referenced creation, and UID-guarded deletion for Workspace hot-mount
// helper and cleanup Pods.
package hotmountpods

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	// HelperLabel marks hot-mount helper Pods owned by a Workspace.
	HelperLabel = metadata.LabelHotMountHelper
	// CleanupLabel marks hot-mount cleanup Pods owned by a Workspace.
	CleanupLabel = metadata.LabelHotMountCleanup
	// LabelValue is the label value set on hot-mount helper and cleanup Pods.
	LabelValue = "true"
)

// FindManyHelpersOf lists hot-mount helper Pods labeled for ws from the
// informer cache (for steady-state running reconciliation where Owns(Pod) keeps
// the cache current).
func FindManyHelpersOf(session reconcilex.Session, ws *workspacesv1alpha1.Workspace) ([]corev1.Pod, error) {
	list, err := session.Kube().ListCachedMany[*corev1.PodList](
		session,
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

// FindManyHelpersLiveOf lists all hot-mount helper Pods labeled for ws directly
// from the live APIReader (required before releasing Worktree write holders).
func FindManyHelpersLiveOf(session reconcilex.Session, ws *workspacesv1alpha1.Workspace) ([]corev1.Pod, error) {
	list, err := session.Kube().ListMany[*corev1.PodList](
		session,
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

// FindManyCleanupsOf lists hot-mount cleanup Pods labeled for ws from the
// informer cache.
func FindManyCleanupsOf(session reconcilex.Session, ws *workspacesv1alpha1.Workspace) ([]corev1.Pod, error) {
	list, err := session.Kube().ListCachedMany[*corev1.PodList](
		session,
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

// FindManyCleanupsLiveOf lists all hot-mount cleanup Pods labeled for ws
// directly from the live APIReader.
func FindManyCleanupsLiveOf(session reconcilex.Session, ws *workspacesv1alpha1.Workspace) ([]corev1.Pod, error) {
	list, err := session.Kube().ListMany[*corev1.PodList](
		session,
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

// FindOneCleanupLive reads a specific hot-mount cleanup Pod directly from the
// live APIReader. It returns (nil, nil) when absent.
func FindOneCleanupLive(session reconcilex.Session, namespace, name string) (*corev1.Pod, error) {
	pod, err := session.Kube().GetOne[*corev1.Pod](session, client.ObjectKey{
		Namespace: namespace,
		Name:      name,
	})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("get hot-mount cleanup Pod %s: %w", name, err)
	}

	return pod, nil
}

// Create sets ws as the controller owner of pod and creates it. The raw Create
// error is returned verbatim so callers can classify API admission rejections
// without wrapping noise.
func Create(session reconcilex.Session, ws *workspacesv1alpha1.Workspace, pod *corev1.Pod) error {
	err := controllerutil.SetControllerReference(ws, pod, session.Kube().Scheme())
	if err != nil {
		return fmt.Errorf("set Workspace owner on hot-mount Pod %s: %w", pod.Name, err)
	}

	err = session.Kube().Client().Create(session, pod)
	if err != nil {
		return err //nolint:wrapcheck // Callers classify and report API admission rejections verbatim.
	}

	return nil
}

// Delete deletes a hot-mount helper or cleanup Pod with a UID precondition.
// NotFound errors are ignored.
func Delete(session reconcilex.Session, pod *corev1.Pod) error {
	if pod == nil {
		return nil
	}

	_, err := session.Kube().DeleteOne(session, pod, client.Preconditions{UID: &pod.UID})
	if err != nil {
		return fmt.Errorf("delete hot-mount Pod %s: %w", pod.Name, err)
	}

	return nil
}
