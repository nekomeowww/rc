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

// Package workspaceaccess manages the default namespace-scoped ServiceAccount,
// Role, and RoleBinding used by Workspace runtime and Environment editor Pods.
package workspaceaccess

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	rbacv1ac "k8s.io/client-go/applyconfigurations/rbac/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	// ServiceAccountName is the default ServiceAccount, Role, and RoleBinding
	// name created in each Workspace namespace.
	ServiceAccountName = workspacesv1alpha1.DefaultWorkspaceServiceAccount

	// FieldOwner is the Server-Side Apply field manager name for workspace RBAC.
	FieldOwner = "rc-workspaces-controller"

	verbGet    = "get"
	verbList   = "list"
	verbWatch  = "watch"
	verbCreate = "create"
	verbUpdate = "update"
	verbPatch  = "patch"
	verbDelete = "delete"
)

// RoleRules returns the desired RBAC policy rules for the default Workspace
// namespace Role.
func RoleRules() []rbacv1.PolicyRule {
	return []rbacv1.PolicyRule{
		// Nested rcctl creation pre-flights PVC ownership without changing storage.
		{
			APIGroups: []string{""},
			Resources: []string{"persistentvolumeclaims"},
			Verbs:     []string{verbGet},
		},
		{
			APIGroups: []string{"workspaces.rc.ayaka.io"},
			Resources: []string{"workspaceenvironments", "workspaces", "workspaceexecs", "workspaceexecs/status"},
			Verbs:     []string{verbGet, verbList, verbWatch, verbCreate, verbUpdate, verbPatch, verbDelete},
		},
		{
			APIGroups: []string{"repositories.rc.ayaka.io"},
			Resources: []string{"repositories", "repositoryexecs", "repositorysyncs", "worktrees"},
			Verbs:     []string{verbGet, verbList, verbWatch, verbCreate, verbUpdate, verbPatch, verbDelete},
		},
		{
			APIGroups: []string{"configs.rc.ayaka.io"},
			Resources: []string{"credentials", "agentcredentials"},
			Verbs:     []string{verbGet, verbList},
		},
		{
			APIGroups: []string{""},
			Resources: []string{"secrets"},
			Verbs:     []string{verbCreate},
		},
		{
			APIGroups: []string{""},
			Resources: []string{"configmaps", "pods", "pods/log", "pods/exec", "pods/portforward"},
			Verbs:     []string{verbGet, verbList, verbWatch, verbCreate, verbUpdate, verbPatch, verbDelete},
		},
	}
}

// Upsert ensures the default ServiceAccount, Role, and RoleBinding exist and
// match the desired rules in namespace. It reads from the informer cache first
// and emits zero writes on a converged steady-state pass.
func Upsert(session reconcilex.Session, namespace string) error {
	kubeClient := session.Kube().Client()
	applyOpts := []client.ApplyOption{
		client.FieldOwner(FieldOwner),
		client.ForceOwnership,
	}
	key := client.ObjectKey{Namespace: namespace, Name: ServiceAccountName}

	existingSA := new(corev1.ServiceAccount)

	err := kubeClient.Get(session, key, existingSA)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("get Workspace ServiceAccount: %w", err)
		}

		serviceAccount := corev1ac.ServiceAccount(ServiceAccountName, namespace)

		err = kubeClient.Apply(session, serviceAccount, applyOpts...)
		if err != nil {
			return fmt.Errorf("ensure Workspace ServiceAccount: %w", err)
		}
	}

	desiredRules := RoleRules()
	existingRole := new(rbacv1.Role)

	err = kubeClient.Get(session, key, existingRole)

	applyRole := false
	if err != nil {
		if !apierrors.IsNotFound(err) {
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

		role := rbacv1ac.Role(ServiceAccountName, namespace).WithRules(ruleConfigs...)

		err = kubeClient.Apply(session, role, applyOpts...)
		if err != nil {
			return fmt.Errorf("ensure Workspace Role: %w", err)
		}
	}

	desiredRoleRef := rbacv1.RoleRef{
		APIGroup: rbacv1.GroupName,
		Kind:     "Role",
		Name:     ServiceAccountName,
	}
	desiredSubjects := []rbacv1.Subject{
		{
			Kind:      "ServiceAccount",
			Name:      ServiceAccountName,
			Namespace: namespace,
		},
	}

	existingRB := new(rbacv1.RoleBinding)

	err = kubeClient.Get(session, key, existingRB)

	applyRB := false
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("get Workspace RoleBinding: %w", err)
		}

		applyRB = true
	} else if existingRB.RoleRef != desiredRoleRef || !apiequality.Semantic.DeepEqual(existingRB.Subjects, desiredSubjects) {
		applyRB = true
	}

	if !applyRB {
		return nil
	}

	roleBinding := rbacv1ac.RoleBinding(ServiceAccountName, namespace).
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

	err = kubeClient.Apply(session, roleBinding, applyOpts...)
	if err == nil {
		return nil
	}

	if apierrors.IsInvalid(err) {
		// RoleBinding.roleRef is immutable; recreate if an existing binding points elsewhere.
		existing := &rbacv1.RoleBinding{
			Name:      ServiceAccountName,
			Namespace: namespace,
		}

		delErr := kubeClient.Delete(session, existing)
		if delErr != nil && !apierrors.IsNotFound(delErr) {
			return fmt.Errorf("delete drifted Workspace RoleBinding: %w", delErr)
		}

		err = kubeClient.Apply(session, roleBinding, applyOpts...)
		if err == nil {
			return nil
		}
	}

	return fmt.Errorf("ensure Workspace RoleBinding: %w", err)
}
