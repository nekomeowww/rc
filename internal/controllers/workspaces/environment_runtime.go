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

package workspaces

import (
	"context"
	"fmt"
	"path"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

func (r *WorkspaceExecReconciler) setEnvironmentDraftStatus(ctx context.Context, key types.NamespacedName, draftName string, editorName string, status metav1.ConditionStatus, reason string, message string) error {
	current := new(workspacesv1alpha1.WorkspaceEnvironment)

	err := r.Get(ctx, key, current)
	if err != nil {
		return fmt.Errorf("re-fetch WorkspaceEnvironment before draft status update: %w", err)
	}

	current.Status.DraftVolumeClaimName = draftName
	current.Status.EditorPodName = editorName
	meta.SetStatusCondition(&current.Status.Conditions, metav1.Condition{
		Type: workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady, Status: status,
		ObservedGeneration: current.Generation, Reason: reason, Message: message,
	})

	err = r.Status().Update(ctx, current)
	if err != nil {
		return fmt.Errorf("update WorkspaceEnvironment draft status: %w", err)
	}

	return nil
}

func (r *WorkspaceExecReconciler) resolveProcessOnlyEnvironment(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec) (map[string]string, error) {
	values := make(map[string]string, len(process.Spec.Env))
	if process.Spec.EnvSecretRef == nil {
		return values, nil
	}

	secret := new(corev1.Secret)

	key := types.NamespacedName{Name: process.Spec.EnvSecretRef.Name, Namespace: process.Namespace}

	err := r.Get(ctx, key, secret)
	if err != nil {
		return nil, fmt.Errorf("get process environment Secret: %w", err)
	}

	for _, variable := range process.Spec.Env {
		secretKey := variable.Key
		if secretKey == "" {
			secretKey = variable.Name
		}

		value, ok := secret.Data[secretKey]
		if !ok {
			return nil, fmt.Errorf("process environment Secret %s has no key %s", secret.Name, secretKey)
		}

		values[variable.Name] = string(value)
	}

	return values, nil
}

func (r *WorkspaceExecReconciler) resolveEnvironmentProcessCredentials(ctx context.Context, environment *workspacesv1alpha1.WorkspaceEnvironment, process *workspacesv1alpha1.WorkspaceExec) (*rcplatform.AgentProfile, map[string][]byte, error) {
	files := make(map[string][]byte)

	var agentProfile *rcplatform.AgentProfile

	if process.Spec.AgentType != "" {
		credentialName := defaultCredentialName
		if process.Spec.AgentCredentialRef != nil {
			credentialName = process.Spec.AgentCredentialRef.Name
		}

		agentProfile = &rcplatform.AgentProfile{Type: process.Spec.AgentType, Credential: credentialName}
	}

	if process.Spec.AgentCredentialRef != nil {
		workspace := &workspacesv1alpha1.Workspace{
			Name: environment.Name, Namespace: environment.Namespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS: environment.Spec.OS, AgentCredentialRefs: []workspacesv1alpha1.LocalReference{*process.Spec.AgentCredentialRef},
				CredentialRefs: append([]workspacesv1alpha1.LocalReference(nil), process.Spec.CredentialRefs...),
			},
		}
		_, files, err := r.resolveProcessCredentials(ctx, workspace, process)

		return agentProfile, files, err
	}

	for _, reference := range process.Spec.CredentialRefs {
		credentialFiles, err := r.resolveGenericCredential(ctx, environment.Namespace, reference.Name)
		if err != nil {
			return nil, nil, err
		}

		for name, data := range credentialFiles {
			files[path.Join("credentials", reference.Name, name)] = data
		}
	}

	return agentProfile, files, nil
}
