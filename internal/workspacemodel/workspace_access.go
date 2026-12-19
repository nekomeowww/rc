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
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/errors"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	rbacv1ac "k8s.io/client-go/applyconfigurations/rbac/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// WorkspaceAccessStore applies namespace access for Workspace and editor Pods.
type WorkspaceAccessStore struct{ Client client.Client }

const workspaceAccessFieldOwner = "rc-workspaces-controller"

// ApplyServiceAccount creates the runtime account if missing.
func (s WorkspaceAccessStore) ApplyServiceAccount(ctx context.Context, namespace string) error {
	applyOpts := []client.ApplyOption{
		client.FieldOwner(workspaceAccessFieldOwner),
		client.ForceOwnership,
	}
	key := client.ObjectKey{Namespace: namespace, Name: workspaceobj.DefaultWorkspaceServiceAccount}

	existingSA := new(corev1.ServiceAccount)

	err := s.Client.Get(ctx, key, existingSA)
	if err != nil {
		if !errors.IsNotFound(err) {
			return fmt.Errorf("get Workspace ServiceAccount: %w", err)
		}

		serviceAccount := corev1ac.ServiceAccount(workspaceobj.DefaultWorkspaceServiceAccount, namespace)

		err = s.Client.Apply(ctx, serviceAccount, applyOpts...)
		if err != nil {
			return fmt.Errorf("ensure Workspace ServiceAccount: %w", err)
		}
	}

	return nil
}

// ApplyRole restores the runtime rules when missing or changed.
func (s WorkspaceAccessStore) ApplyRole(ctx context.Context, namespace string) error {
	applyOpts := []client.ApplyOption{
		client.FieldOwner(workspaceAccessFieldOwner),
		client.ForceOwnership,
	}
	key := client.ObjectKey{Namespace: namespace, Name: workspaceobj.DefaultWorkspaceServiceAccount}

	desiredRules := workspaceobj.AccessRoleRules()
	existingRole := new(rbacv1.Role)

	err := s.Client.Get(ctx, key, existingRole)

	applyRole := false
	if err != nil {
		if !errors.IsNotFound(err) {
			return fmt.Errorf("get Workspace Role: %w", err)
		}

		applyRole = true
	} else if !apiequality.Semantic.DeepEqual(existingRole.Rules, desiredRules) {
		applyRole = true
	}

	if applyRole {
		ruleConfigs := make([]*rbacv1ac.PolicyRuleApplyConfiguration, 0, len(desiredRules))
		for _, rule := range desiredRules {
			ruleConfigs = append(ruleConfigs, rbacv1ac.PolicyRule().
				WithAPIGroups(rule.APIGroups...).
				WithResources(rule.Resources...).
				WithVerbs(rule.Verbs...))
		}

		role := rbacv1ac.Role(workspaceobj.DefaultWorkspaceServiceAccount, namespace).WithRules(ruleConfigs...)

		err = s.Client.Apply(ctx, role, applyOpts...)
		if err != nil {
			return fmt.Errorf("ensure Workspace Role: %w", err)
		}
	}

	return nil
}

func runtimeBinding(namespace string) (rbacv1.RoleRef, []rbacv1.Subject) {
	desiredRoleRef := rbacv1.RoleRef{
		APIGroup: rbacv1.GroupName,
		Kind:     "Role",
		Name:     workspaceobj.DefaultWorkspaceServiceAccount,
	}
	desiredSubjects := []rbacv1.Subject{
		{
			Kind:      "ServiceAccount",
			Name:      workspaceobj.DefaultWorkspaceServiceAccount,
			Namespace: namespace,
		},
	}

	return desiredRoleRef, desiredSubjects
}

// ApplyRoleBinding checks the runtime binding and applies it on drift.
func (s WorkspaceAccessStore) ApplyRoleBinding(ctx context.Context, namespace string) error {
	key := client.ObjectKey{Namespace: namespace, Name: workspaceobj.DefaultWorkspaceServiceAccount}
	desiredRoleRef, desiredSubjects := runtimeBinding(namespace)

	existingRB := new(rbacv1.RoleBinding)

	err := s.Client.Get(ctx, key, existingRB)

	applyRB := false
	if err != nil {
		if !errors.IsNotFound(err) {
			return fmt.Errorf("get Workspace RoleBinding: %w", err)
		}

		applyRB = true
	} else if existingRB.RoleRef != desiredRoleRef || !apiequality.Semantic.DeepEqual(existingRB.Subjects, desiredSubjects) {
		applyRB = true
	}

	if !applyRB {
		return nil
	}

	return s.CreateRoleBinding(ctx, namespace)
}

// CreateRoleBinding applies the binding without reading the informer after deletion.
func (s WorkspaceAccessStore) CreateRoleBinding(ctx context.Context, namespace string) error {
	applyOpts := []client.ApplyOption{
		client.FieldOwner(workspaceAccessFieldOwner),
		client.ForceOwnership,
	}
	desiredRoleRef, desiredSubjects := runtimeBinding(namespace)

	roleBinding := rbacv1ac.RoleBinding(workspaceobj.DefaultWorkspaceServiceAccount, namespace).
		WithRoleRef(
			rbacv1ac.RoleRef().
				WithAPIGroup(desiredRoleRef.APIGroup).
				WithKind(desiredRoleRef.Kind).
				WithName(desiredRoleRef.Name),
		).
		WithSubjects(
			rbacv1ac.Subject().
				WithKind(desiredSubjects[0].Kind).
				WithName(desiredSubjects[0].Name).
				WithNamespace(desiredSubjects[0].Namespace),
		)

	err := s.Client.Apply(ctx, roleBinding, applyOpts...)
	if err != nil {
		return fmt.Errorf("ensure Workspace RoleBinding: %w", err)
	}

	return nil
}

// DeleteRoleBinding removes a drifted binding with an immutable role reference.
func (s WorkspaceAccessStore) DeleteRoleBinding(ctx context.Context, namespace string) error {
	existing := &rbacv1.RoleBinding{
		Name:      workspaceobj.DefaultWorkspaceServiceAccount,
		Namespace: namespace,
	}

	delErr := s.Client.Delete(ctx, existing)
	if delErr != nil && !errors.IsNotFound(delErr) {
		return fmt.Errorf("delete drifted Workspace RoleBinding: %w", delErr)
	}

	return nil
}
