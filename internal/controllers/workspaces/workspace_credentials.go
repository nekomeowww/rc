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

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

const workspaceCredentialFileMode int32 = 0o600

// resolveWorkspaceCredentials projects Workspace-scoped AgentCredentialRefs and
// CredentialRefs into the Workspace runtime Pod so commands executed through
// Data Plane channels (envd/E2B, execd, SSH) receive the same credentials
// declared on the Workspace.
func (r *WorkspaceReconciler) resolveWorkspaceCredentials(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
) error {
	projectedPaths := make(map[string]string)
	projectedEnvs := make(map[string]string)

	err := r.resolveWorkspaceAgentCredentials(ctx, workspace, resolved, projectedPaths)
	if err != nil {
		return err
	}

	return r.resolveWorkspaceGenericCredentials(ctx, workspace, resolved, projectedPaths, projectedEnvs)
}

func (r *WorkspaceReconciler) resolveWorkspaceAgentCredentials(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	projectedPaths map[string]string,
) error {
	seenAgents := make(map[configsv1alpha1.AgentType]struct{}, len(workspace.Spec.AgentCredentialRefs))

	for index, reference := range workspace.Spec.AgentCredentialRefs {
		agentCredential := new(configsv1alpha1.AgentCredential)

		err := r.Get(ctx, types.NamespacedName{Name: reference.Name, Namespace: workspace.Namespace}, agentCredential)
		if err != nil {
			if errors.IsNotFound(err) {
				return retryableRejection("AgentCredentialNotFound", fmt.Sprintf("Referenced AgentCredential %s does not exist", reference.Name))
			}

			return fmt.Errorf("get Workspace AgentCredential %s: %w", reference.Name, err)
		}

		err = r.validateSecretKey(ctx, workspace.Namespace, agentCredential.Spec.SecretKeyRef, "AgentCredential "+reference.Name)
		if err != nil {
			return err
		}

		// agentCredentialRefs are ordered; only the first compatible entry per
		// agent type is mounted as the Workspace default.
		if _, exists := seenAgents[agentCredential.Spec.Agent]; exists {
			continue
		}

		mountPath, ok := resolved.runtime.AgentCredentialMountPath(string(agentCredential.Spec.Agent))
		if !ok {
			continue
		}

		if owner, exists := projectedPaths[mountPath]; exists {
			return permanentRejection("CredentialConflict", fmt.Sprintf("Credentials %s and %s project to the same path %s", owner, reference.Name, mountPath))
		}

		seenAgents[agentCredential.Spec.Agent] = struct{}{}
		projectedPaths[mountPath] = reference.Name

		volumeName := fmt.Sprintf("agent-cred-%d", index)
		appendProjectedSecretFile(resolved, volumeName, agentCredential.Spec.SecretKeyRef, "auth.json", mountPath)
	}

	return nil
}

func (r *WorkspaceReconciler) resolveWorkspaceGenericCredentials(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	projectedPaths map[string]string,
	projectedEnvs map[string]string,
) error {
	for index, reference := range workspace.Spec.CredentialRefs {
		credential := new(configsv1alpha1.Credential)

		err := r.Get(ctx, types.NamespacedName{Name: reference.Name, Namespace: workspace.Namespace}, credential)
		if err != nil {
			if errors.IsNotFound(err) {
				return retryableRejection("CredentialNotFound", fmt.Sprintf("Referenced Credential %s does not exist", reference.Name))
			}

			return fmt.Errorf("get Workspace Credential %s: %w", reference.Name, err)
		}

		switch credential.Spec.Type {
		case configsv1alpha1.CredentialTypeProcess:
			err = r.projectProcessCredential(ctx, workspace.Namespace, index, reference.Name, credential.Spec.Process, resolved, projectedPaths, projectedEnvs)
			if err != nil {
				return err
			}
		case configsv1alpha1.CredentialTypeSSHPrivateKey:
			err = r.projectSSHPrivateKeyCredential(ctx, workspace.Namespace, index, reference.Name, credential.Spec.SSHPrivateKey, resolved, projectedPaths)
			if err != nil {
				return err
			}
		case configsv1alpha1.CredentialTypeHTTPBasicAuth, configsv1alpha1.CredentialTypeHTTPBearerToken, configsv1alpha1.CredentialTypeHTTPHeaders:
			// HTTP credentials are consumed by repository operations, not mounted into Pod files.
		}
	}

	return nil
}

func (r *WorkspaceReconciler) projectProcessCredential(
	ctx context.Context,
	namespace string,
	credIndex int,
	credName string,
	spec *configsv1alpha1.ProcessCredential,
	resolved *resolvedWorkspace,
	projectedPaths map[string]string,
	projectedEnvs map[string]string,
) error {
	if spec == nil {
		return permanentRejection("InvalidCredential", fmt.Sprintf("Process Credential %s has no process configuration", credName))
	}

	label := "Credential " + credName

	for fileIndex, file := range spec.Files {
		err := r.validateSecretKey(ctx, namespace, file.DataRef, label)
		if err != nil {
			return err
		}

		if owner, exists := projectedPaths[file.MountPath]; exists {
			return permanentRejection("CredentialConflict", fmt.Sprintf("Credentials %s and %s project to the same path %s", owner, credName, file.MountPath))
		}

		projectedPaths[file.MountPath] = credName

		volumeName := fmt.Sprintf("cred-%d-file-%d", credIndex, fileIndex)
		appendProjectedSecretFile(resolved, volumeName, file.DataRef, "data", file.MountPath)
	}

	for _, envVar := range spec.Envs {
		if previous, exists := projectedEnvs[envVar.Name]; exists {
			if previous != envVar.Value {
				return permanentRejection("CredentialConflict", "Referenced Credentials define conflicting values for environment variable "+envVar.Name)
			}

			continue
		}

		projectedEnvs[envVar.Name] = envVar.Value
		resolved.credentialEnvironment = append(resolved.credentialEnvironment, corev1.EnvVar{
			Name:  envVar.Name,
			Value: envVar.Value,
		})
	}

	return nil
}

func (r *WorkspaceReconciler) projectSSHPrivateKeyCredential(
	ctx context.Context,
	namespace string,
	credIndex int,
	credName string,
	spec *configsv1alpha1.SSHPrivateKeyCredential,
	resolved *resolvedWorkspace,
	projectedPaths map[string]string,
) error {
	if spec == nil {
		return permanentRejection("InvalidCredential", fmt.Sprintf("SSHPrivateKey Credential %s has no sshPrivateKey configuration", credName))
	}

	label := "Credential " + credName

	err := r.validateSecretKey(ctx, namespace, spec.PrivateKeyRef, label)
	if err != nil {
		return err
	}

	err = r.validateSecretKey(ctx, namespace, spec.KnownHostsRef, label)
	if err != nil {
		return err
	}

	keyPath := resolved.runtime.SSHCredentialMountPath(credName)
	if owner, exists := projectedPaths[keyPath]; exists {
		return permanentRejection("CredentialConflict", fmt.Sprintf("Credentials %s and %s project to the same path %s", owner, credName, keyPath))
	}

	knownHostsPath := resolved.runtime.SSHCredentialMountPath(credName + ".known_hosts")
	if owner, exists := projectedPaths[knownHostsPath]; exists {
		return permanentRejection("CredentialConflict", fmt.Sprintf("Credentials %s and %s project to the same path %s", owner, credName, knownHostsPath))
	}

	projectedPaths[keyPath] = credName
	projectedPaths[knownHostsPath] = credName

	appendProjectedSecretFile(resolved, fmt.Sprintf("cred-%d-ssh-key", credIndex), spec.PrivateKeyRef, "id_key", keyPath)
	appendProjectedSecretFile(resolved, fmt.Sprintf("cred-%d-ssh-kh", credIndex), spec.KnownHostsRef, "known_hosts", knownHostsPath)

	return nil
}

func (r *WorkspaceReconciler) validateSecretKey(
	ctx context.Context,
	namespace string,
	ref configsv1alpha1.SecretKeyReference,
	owner string,
) error {
	secret := new(corev1.Secret)

	err := r.Get(ctx, types.NamespacedName{Name: ref.Name, Namespace: namespace}, secret)
	if err != nil {
		if errors.IsNotFound(err) {
			return retryableRejection("SecretNotFound", fmt.Sprintf("Referenced %s Secret %s does not exist", owner, ref.Name))
		}

		return fmt.Errorf("get %s Secret %s: %w", owner, ref.Name, err)
	}

	if _, ok := secret.Data[ref.Key]; !ok {
		return retryableRejection("SecretKeyNotFound", fmt.Sprintf("Referenced %s Secret %s has no key %s", owner, ref.Name, ref.Key))
	}

	return nil
}

func appendProjectedSecretFile(
	resolved *resolvedWorkspace,
	volumeName string,
	ref configsv1alpha1.SecretKeyReference,
	itemPath string,
	mountPath string,
) {
	resolved.volumes = append(resolved.volumes, corev1.Volume{
		Name: volumeName,
		Secret: &corev1.SecretVolumeSource{
			SecretName:  ref.Name,
			DefaultMode: ptr.To(workspaceCredentialFileMode),
			Items: []corev1.KeyToPath{
				{Key: ref.Key, Path: itemPath},
			},
		},
	})

	mount := corev1.VolumeMount{
		Name:      volumeName,
		MountPath: mountPath,
		SubPath:   itemPath,
		ReadOnly:  true,
	}
	resolved.volumeMounts = append(resolved.volumeMounts, mount)
	resolved.credentialMounts = append(resolved.credentialMounts, mount)
}
