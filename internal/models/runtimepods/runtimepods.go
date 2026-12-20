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

// Package runtimepods provides stateless Kubernetes data access and pure
// getters for Workspace runtime Pods.
package runtimepods

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// KeyOf returns the NamespacedName of ws's active runtime Pod, preferring
// Status.RuntimePodName (for adopted WarmPool Pods) and falling back to ws.Name.
func KeyOf(ws *workspacesv1alpha1.Workspace) types.NamespacedName {
	name := ws.Status.RuntimePodName
	if name == "" {
		name = ws.Name
	}

	return types.NamespacedName{
		Namespace: ws.Namespace,
		Name:      name,
	}
}

// FindOneOf reads ws's runtime Pod from the informer cache. It returns
// (nil, nil) when the Pod does not exist and does not filter by ownership so
// callers can detect naming conflicts explicitly via IsOwnedBy.
func FindOneOf(s reconcilex.Session, ws *workspacesv1alpha1.Workspace) (*corev1.Pod, error) {
	pod, err := s.Kube().GetCachedOne[*corev1.Pod](s, KeyOf(ws))
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}

		return nil, err
	}

	return pod, nil
}

// FindOneLiveOf reads ws's runtime Pod directly from the live APIReader (for
// terminal recovery, claim release, suspension, replacement, and DRA GC). It
// returns (nil, nil) when the Pod does not exist and does not filter by owner.
func FindOneLiveOf(s reconcilex.Session, ws *workspacesv1alpha1.Workspace) (*corev1.Pod, error) {
	return FindOneLiveByKey(s, KeyOf(ws))
}

// FindOneLiveByKey reads a runtime Pod by key directly from the live APIReader.
// It returns (nil, nil) when the Pod does not exist.
func FindOneLiveByKey(s reconcilex.Session, key client.ObjectKey) (*corev1.Pod, error) {
	pod, err := s.Kube().GetOne[*corev1.Pod](s, key)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}

		return nil, err
	}

	return pod, nil
}

// Create sets ws as the controller owner of pod and creates it. The raw Create
// error is returned verbatim so callers can classify API admission rejections
// and AlreadyExists without wrapping noise.
func Create(s reconcilex.Session, ws *workspacesv1alpha1.Workspace, pod *corev1.Pod) error {
	err := controllerutil.SetControllerReference(ws, pod, s.Kube().Scheme())
	if err != nil {
		return fmt.Errorf("set Workspace owner on runtime Pod: %w", err)
	}

	err = s.Kube().Client().Create(s, pod)
	if err != nil {
		return err //nolint:wrapcheck // Callers classify and report API admission rejections verbatim.
	}

	return nil
}

// Patch merges changes between before and pod onto the live Pod.
func Patch(s reconcilex.Session, before, pod *corev1.Pod) error {
	err := s.Kube().Client().Patch(s, pod, client.MergeFrom(before))
	if err != nil {
		return fmt.Errorf("patch Workspace runtime Pod %s: %w", pod.Name, err)
	}

	return nil
}

// PatchWithOptimisticLock merges changes between before and pod while guarding
// against concurrent modifications using resourceVersion.
func PatchWithOptimisticLock(s reconcilex.Session, before, pod *corev1.Pod) error {
	err := s.Kube().Client().Patch(s, pod, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
	if err != nil {
		return fmt.Errorf("patch Workspace runtime Pod %s: %w", pod.Name, err)
	}

	return nil
}

// Delete deletes pod with a UID precondition so a recreated Pod of the same
// name is never deleted by mistake. NotFound errors are ignored.
func Delete(s reconcilex.Session, pod *corev1.Pod) error {
	if pod == nil {
		return nil
	}

	_, err := s.Kube().DeleteOne(s, pod, client.Preconditions{UID: &pod.UID})
	if err != nil {
		return fmt.Errorf("delete Workspace runtime Pod %s: %w", pod.Name, err)
	}

	return nil
}

// IsOwnedBy reports whether pod is controlled by ws.
func IsOwnedBy(pod *corev1.Pod, ws *workspacesv1alpha1.Workspace) bool {
	return pod != nil && ws != nil && metav1.IsControlledBy(pod, ws)
}

// Topology returns the topology hash annotation recorded on pod.
func Topology(pod *corev1.Pod) string {
	if pod == nil {
		return ""
	}

	return pod.Annotations[workspacesv1alpha1.WorkspaceTopologyAnnotation]
}
