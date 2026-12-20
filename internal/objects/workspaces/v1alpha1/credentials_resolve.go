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
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// ValidateSecretKey verifies that the referenced Secret exists in namespace and
// contains the requested key. Missing Secrets or keys return a retryable
// *reconcilex.ConditionError using DefaultDependencyRequeue.
func ValidateSecretKey(
	session reconcilex.Session,
	namespace string,
	ref configsv1alpha1.SecretKeyReference,
	owner string,
) error {
	key := client.ObjectKey{Namespace: namespace, Name: ref.Name}

	secret, err := session.Kube().RequireCached[*corev1.Secret](
		session,
		key,
		ReasonSecretNotFound,
		fmt.Sprintf("Referenced %s Secret %s does not exist", owner, ref.Name),
		DefaultDependencyRequeue,
	)
	if err != nil {
		return err
	}

	if _, ok := secret.Data[ref.Key]; !ok {
		return reconcilex.RetryableRejection(
			ReasonSecretKeyNotFound,
			fmt.Sprintf("Referenced %s Secret %s has no key %s", owner, ref.Name, ref.Key),
			DefaultDependencyRequeue,
		)
	}

	return nil
}

// ResolveWorkspaceCredentials resolves Workspace-scoped AgentCredentialRefs and
// CredentialRefs into Pod credential Secret volumes, mounts, and environment
// variables. It performs only read queries against session.
func ResolveWorkspaceCredentials(
	session reconcilex.Session,
	namespace string,
	agentRefs []workspacesv1alpha1.LocalReference,
	genericRefs []workspacesv1alpha1.LocalReference,
	platform rcplatform.Runtime,
) (PodCredentials, error) {
	projection := credentialProjection{
		runtime: platform,
		paths:   make(map[string]string),
		envs:    make(map[string]string),
	}

	err := resolveAgentCredentials(session, namespace, agentRefs, &projection)
	if err != nil {
		return PodCredentials{}, err
	}

	err = resolveGenericCredentials(session, namespace, genericRefs, &projection)
	if err != nil {
		return PodCredentials{}, err
	}

	return projection.PodCredentials, nil
}

type credentialProjection struct {
	PodCredentials

	runtime rcplatform.Runtime
	paths   map[string]string
	envs    map[string]string
}

func (p *credentialProjection) claimPath(mountPath, credName string) error {
	if owner, exists := p.paths[mountPath]; exists {
		return reconcilex.PermanentRejection(
			ReasonCredentialConflict,
			fmt.Sprintf("Credentials %s and %s project to the same path %s", owner, credName, mountPath),
		)
	}

	p.paths[mountPath] = credName

	return nil
}

func resolveAgentCredentials(
	session reconcilex.Session,
	namespace string,
	agentRefs []workspacesv1alpha1.LocalReference,
	projection *credentialProjection,
) error {
	seenAgents := make(map[configsv1alpha1.AgentType]struct{}, len(agentRefs))

	for index, ref := range agentRefs {
		key := client.ObjectKey{Namespace: namespace, Name: ref.Name}

		agentCred, err := session.Kube().RequireCached[*configsv1alpha1.AgentCredential](
			session,
			key,
			ReasonAgentCredentialNotFound,
			fmt.Sprintf("Referenced AgentCredential %s does not exist", ref.Name),
			DefaultDependencyRequeue,
		)
		if err != nil {
			return err
		}

		err = ValidateSecretKey(session, namespace, agentCred.Spec.SecretKeyRef, "AgentCredential "+ref.Name)
		if err != nil {
			return err
		}

		// agentCredentialRefs are ordered; only the first compatible entry per agent type is mounted.
		if _, exists := seenAgents[agentCred.Spec.Agent]; exists {
			continue
		}

		mountPath, ok := projection.runtime.AgentCredentialMountPath(string(agentCred.Spec.Agent))
		if !ok {
			continue
		}

		err = projection.claimPath(mountPath, ref.Name)
		if err != nil {
			return err
		}

		seenAgents[agentCred.Spec.Agent] = struct{}{}
		projection.AppendSecretFile(fmt.Sprintf("agent-cred-%d", index), agentCred.Spec.SecretKeyRef, "auth.json", mountPath)
	}

	return nil
}

func resolveGenericCredentials(
	session reconcilex.Session,
	namespace string,
	genericRefs []workspacesv1alpha1.LocalReference,
	projection *credentialProjection,
) error {
	for index, ref := range genericRefs {
		key := client.ObjectKey{Namespace: namespace, Name: ref.Name}

		cred, err := session.Kube().RequireCached[*configsv1alpha1.Credential](
			session,
			key,
			ReasonCredentialNotFound,
			fmt.Sprintf("Referenced Credential %s does not exist", ref.Name),
			DefaultDependencyRequeue,
		)
		if err != nil {
			return err
		}

		switch cred.Spec.Type {
		case configsv1alpha1.CredentialTypeProcess:
			err = projectProcessCredential(session, namespace, index, ref.Name, cred.Spec.Process, projection)
		case configsv1alpha1.CredentialTypeSSHPrivateKey:
			err = projectSSHPrivateKeyCredential(session, namespace, index, ref.Name, cred.Spec.SSHPrivateKey, projection)
		case configsv1alpha1.CredentialTypeHTTPBasicAuth,
			configsv1alpha1.CredentialTypeHTTPBearerToken,
			configsv1alpha1.CredentialTypeHTTPHeaders:
			// HTTP credentials are consumed by repository operations, not mounted into Pod files.
		}

		if err != nil {
			return err
		}
	}

	return nil
}

func projectProcessCredential(
	session reconcilex.Session,
	namespace string,
	credIndex int,
	credName string,
	spec *configsv1alpha1.ProcessCredential,
	projection *credentialProjection,
) error {
	if spec == nil {
		return reconcilex.PermanentRejection(
			ReasonInvalidCredential,
			fmt.Sprintf("Process Credential %s has no process configuration", credName),
		)
	}

	label := "Credential " + credName
	for fileIndex, file := range spec.Files {
		err := ValidateSecretKey(session, namespace, file.DataRef, label)
		if err != nil {
			return err
		}

		err = projection.claimPath(file.MountPath, credName)
		if err != nil {
			return err
		}

		projection.AppendSecretFile(fmt.Sprintf("cred-%d-file-%d", credIndex, fileIndex), file.DataRef, "data", file.MountPath)
	}

	for _, envVar := range spec.Envs {
		if previous, exists := projection.envs[envVar.Name]; exists {
			if previous != envVar.Value {
				return reconcilex.PermanentRejection(
					ReasonCredentialConflict,
					"Referenced Credentials define conflicting values for environment variable "+envVar.Name,
				)
			}

			continue
		}

		projection.envs[envVar.Name] = envVar.Value
		projection.Environment = append(projection.Environment, corev1.EnvVar{Name: envVar.Name, Value: envVar.Value})
	}

	return nil
}

func projectSSHPrivateKeyCredential(
	session reconcilex.Session,
	namespace string,
	credIndex int,
	credName string,
	spec *configsv1alpha1.SSHPrivateKeyCredential,
	projection *credentialProjection,
) error {
	if spec == nil {
		return reconcilex.PermanentRejection(
			ReasonInvalidCredential,
			fmt.Sprintf("SSHPrivateKey Credential %s has no sshPrivateKey configuration", credName),
		)
	}

	label := "Credential " + credName

	err := ValidateSecretKey(session, namespace, spec.PrivateKeyRef, label)
	if err != nil {
		return err
	}

	err = ValidateSecretKey(session, namespace, spec.KnownHostsRef, label)
	if err != nil {
		return err
	}

	keyPath := projection.runtime.SSHCredentialMountPath(credName)

	err = projection.claimPath(keyPath, credName)
	if err != nil {
		return err
	}

	knownHostsPath := projection.runtime.SSHCredentialMountPath(credName + ".known_hosts")

	err = projection.claimPath(knownHostsPath, credName)
	if err != nil {
		return err
	}

	projection.AppendSecretFile(fmt.Sprintf("cred-%d-ssh-key", credIndex), spec.PrivateKeyRef, "id_key", keyPath)
	projection.AppendSecretFile(fmt.Sprintf("cred-%d-ssh-kh", credIndex), spec.KnownHostsRef, "known_hosts", knownHostsPath)

	return nil
}
