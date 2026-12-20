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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
)

func (r *WorkspaceExecReconciler) resolveEnvironmentProcessTarget(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec) (*workspaceobj.ResolvedProcessTarget, string, string, error) {
	environment := new(workspacesv1alpha1.WorkspaceEnvironment)

	key := types.NamespacedName{
		Name:      process.Spec.TargetRef.Name,
		Namespace: process.Namespace,
	}

	err := r.Get(ctx, key, environment)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, "TargetNotFound", "Target WorkspaceEnvironment does not exist", nil
		}

		return nil, "", "", fmt.Errorf("get target WorkspaceEnvironment: %w", err)
	}

	if !conditions.ReadyAtGeneration(
		environment.Status.Conditions,
		workspacesv1alpha1.WorkspaceEnvironmentConditionReady,
		environment.Generation,
		environment.Status.ObservedGeneration,
	) || environment.Status.CurrentVolumeClaimName == "" {
		return nil, reasonTargetNotReady, "Target WorkspaceEnvironment current revision is not ready", nil
	}

	if !conditions.ReadyAtGeneration(
		environment.Status.Conditions,
		workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady,
		environment.Generation,
		environment.Status.ObservedGeneration,
	) || environment.Status.EditorPodName == "" {
		draftCondition := meta.FindStatusCondition(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady)
		if draftCondition != nil && draftCondition.ObservedGeneration == environment.Generation && draftCondition.Status == metav1.ConditionFalse && draftCondition.Message != "" {
			return nil, reasonTargetNotReady, draftCondition.Message, nil
		}

		return nil, reasonTargetNotReady, "Target WorkspaceEnvironment draft editor is not ready", nil
	}

	editor := new(corev1.Pod)

	editorKey := types.NamespacedName{
		Name:      environment.Status.EditorPodName,
		Namespace: environment.Namespace,
	}

	err = r.Get(ctx, editorKey, editor)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, reasonTargetNotReady, "Target WorkspaceEnvironment editor Pod does not exist", nil
		}

		return nil, "", "", fmt.Errorf("get WorkspaceEnvironment editor Pod: %w", err)
	}

	if !metav1.IsControlledBy(editor, environment) {
		return nil, reasonTargetNotReady, "Target WorkspaceEnvironment editor Pod is not owned by the Environment", nil
	}

	if conditions.IsPodTerminal(editor) || !editor.DeletionTimestamp.IsZero() {
		return nil, reasonTargetNotReady, "Target WorkspaceEnvironment editor Pod has stopped", nil
	}

	if !conditions.IsPodReady(editor) {
		return nil, reasonTargetNotReady, "Target WorkspaceEnvironment editor Pod is not ready", nil
	}

	// An editor Pod created before rc-kube was injected runs the rc-kube of
	// its image, so the process target comes from the Pod itself.
	platform, platformErr := rcplatform.FromPod(editor)
	if platformErr != nil {
		reason, message := workspaceobj.RuntimePlatformCondition(platformErr)
		return nil, reason, message, nil
	}

	environmentVariables, err := r.resolveProcessOnlyEnvironment(ctx, process)
	if err != nil {
		return nil, "", "", err
	}

	agentProfile, credentialFiles, err := r.resolveEnvironmentProcessCredentials(ctx, environment, process)
	if err != nil {
		return nil, "", "", err
	}

	credentialProjection, err := r.resolveCredentialProjections(ctx, process.Namespace, process.Spec.CredentialRefs)
	if err != nil {
		return nil, "", "", err
	}

	return &workspaceobj.ResolvedProcessTarget{
		Platform:              platform,
		Runtime:               platform.ProcessTarget(environment.Namespace, editor.Name, workspaceobj.RuntimeContainerName),
		PodUID:                string(editor.UID),
		WorkingDir:            process.Spec.WorkingDirectory,
		DefaultDirectory:      rcplatform.HomeDirectory,
		Environment:           environmentVariables,
		AgentProfile:          agentProfile,
		Credentials:           credentialFiles,
		Mounts:                credentialProjection.Mounts,
		CredentialEnvironment: credentialProjection.Environment,
		SSHConfigFragments:    credentialProjection.SSHConfigFragments,
	}, "", "", nil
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
