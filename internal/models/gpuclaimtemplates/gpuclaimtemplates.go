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

// Package gpuclaimtemplates provides stateless Kubernetes data access and
// ownership validation for Workspace-owned DRA ResourceClaimTemplates.
package gpuclaimtemplates

import (
	"fmt"
	"time"

	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// ReasonConflict is reported when a ResourceClaimTemplate with the desired
// name is owned by another object or is still terminating.
const ReasonConflict = "DRATemplateConflict"

// FindOne reads a ResourceClaimTemplate from the informer cache. It returns
// (nil, nil) when the template does not exist.
func FindOne(s reconcilex.Session, namespace, name string) (*resourcev1.ResourceClaimTemplate, error) {
	tmpl, err := s.Kube().GetCachedOne[*resourcev1.ResourceClaimTemplate](s, client.ObjectKey{
		Namespace: namespace,
		Name:      name,
	})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}

		return nil, err
	}

	return tmpl, nil
}

// FindOneLive reads a ResourceClaimTemplate directly from the live APIReader.
// It returns (nil, nil) when the template does not exist.
func FindOneLive(s reconcilex.Session, namespace, name string) (*resourcev1.ResourceClaimTemplate, error) {
	tmpl, err := s.Kube().GetOne[*resourcev1.ResourceClaimTemplate](s, client.ObjectKey{
		Namespace: namespace,
		Name:      name,
	})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}

		return nil, err
	}

	return tmpl, nil
}

// CheckOwnership verifies that existing is controlled by ws and is not
// terminating. It returns a *reconcilex.ConditionError when either check fails.
func CheckOwnership(
	existing *resourcev1.ResourceClaimTemplate,
	ws *workspacesv1alpha1.Workspace,
	retryAfter time.Duration,
) error {
	if !metav1.IsControlledBy(existing, ws) {
		return reconcilex.PermanentRejection(
			ReasonConflict,
			fmt.Sprintf("ResourceClaimTemplate %s exists but is not owned by Workspace %s", existing.Name, ws.Name),
		)
	}

	if !existing.DeletionTimestamp.IsZero() {
		return reconcilex.RetryableRejection(
			ReasonConflict,
			fmt.Sprintf("ResourceClaimTemplate %s is terminating", existing.Name),
			retryAfter,
		)
	}

	return nil
}

// Upsert ensures the immutable desired ResourceClaimTemplate exists and is
// owned by ws. On a converged steady-state pass it performs a single cached GET
// and zero writes.
func Upsert(
	session reconcilex.Session,
	ws *workspacesv1alpha1.Workspace,
	desired *resourcev1.ResourceClaimTemplate,
	retryAfter time.Duration,
) error {
	existing, err := FindOne(session, desired.Namespace, desired.Name)
	if err != nil {
		return fmt.Errorf("get ResourceClaimTemplate %s: %w", desired.Name, err)
	}

	if existing != nil {
		return CheckOwnership(existing, ws, retryAfter)
	}

	err = session.Kube().Client().Create(session, desired)
	if err == nil {
		return nil
	}

	if !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create ResourceClaimTemplate %s: %w", desired.Name, err)
	}

	existing, err = FindOneLive(session, desired.Namespace, desired.Name)
	if err != nil {
		return fmt.Errorf("re-fetch ResourceClaimTemplate %s: %w", desired.Name, err)
	}

	if existing == nil {
		return reconcilex.RetryableRejection(
			ReasonConflict,
			fmt.Sprintf("ResourceClaimTemplate %s disappeared after conflict", desired.Name),
			retryAfter,
		)
	}

	return CheckOwnership(existing, ws, retryAfter)
}

// DeleteSupersededOf deletes Workspace-owned ResourceClaimTemplates whose name
// does not match activeName. Clusters without DRA support (unregistered or
// NoMatch) are treated as a no-op.
func DeleteSupersededOf(s reconcilex.Session, ws *workspacesv1alpha1.Workspace, activeName string) error {
	var list resourcev1.ResourceClaimTemplateList

	err := s.Kube().Client().List(s, &list, client.InNamespace(ws.Namespace), client.MatchingLabels{
		workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name,
	})
	if err != nil {
		if runtime.IsNotRegisteredError(err) || meta.IsNoMatchError(err) {
			return nil
		}

		return fmt.Errorf("list ResourceClaimTemplates: %w", err)
	}

	for i := range list.Items {
		item := &list.Items[i]
		if item.Name == activeName || !metav1.IsControlledBy(item, ws) {
			continue
		}

		err = s.Kube().Client().Delete(s, item)
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete stale ResourceClaimTemplate %s: %w", item.Name, err)
		}
	}

	return nil
}
