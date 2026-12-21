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

package execctrl

import (
	"fmt"
	"path"
	"slices"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

type resolvedCredentials struct {
	agentProfile       *rcplatform.AgentProfile
	files              map[string][]byte
	mounts             []processruntime.CredentialMount
	environment        map[string]string
	sshConfigFragments map[string]string
}

func resolveCredentials(session reconcilex.Session, namespace string, process *workspacesv1alpha1.WorkspaceExec, workspace *workspacesv1alpha1.Workspace) (resolvedCredentials, error) {
	creds := resolvedCredentials{
		files:              make(map[string][]byte),
		mounts:             make([]processruntime.CredentialMount, 0),
		environment:        make(map[string]string),
		sshConfigFragments: make(map[string]string),
	}

	err := resolveAgentCredential(session, namespace, process, workspace, &creds)
	if err != nil {
		return resolvedCredentials{}, err
	}

	kube := session.Kube()
	mountOwners := make(map[string]string)

	for _, ref := range process.Spec.CredentialRefs {
		if workspace != nil && !slices.Contains(workspace.Spec.CredentialRefs, workspacesv1alpha1.LocalReference{Name: ref.Name}) {
			return resolvedCredentials{}, fmt.Errorf("credential %s is not referenced by Workspace %s", ref.Name, workspace.Name)
		}

		credential, getErr := kube.GetCachedOne[*configsv1alpha1.Credential](session, client.ObjectKey{Name: ref.Name, Namespace: namespace})
		if getErr != nil {
			return resolvedCredentials{}, fmt.Errorf("get Credential %s: %w", ref.Name, getErr)
		}

		err = appendGenericCredential(session, namespace, ref.Name, credential, &creds, mountOwners)
		if err != nil {
			return resolvedCredentials{}, err
		}
	}

	return creds, nil
}

func resolveAgentCredential(session reconcilex.Session, namespace string, process *workspacesv1alpha1.WorkspaceExec, workspace *workspacesv1alpha1.Workspace, creds *resolvedCredentials) error {
	kube := session.Kube()
	agentRef := process.Spec.AgentCredentialRef

	var agentCred *configsv1alpha1.AgentCredential

	if agentRef == nil && process.Spec.AgentType != "" && workspace != nil {
		for i := range workspace.Spec.AgentCredentialRefs {
			ref := &workspace.Spec.AgentCredentialRefs[i]

			candidate, err := kube.GetCachedOne[*configsv1alpha1.AgentCredential](session, client.ObjectKey{Name: ref.Name, Namespace: namespace})
			if err != nil {
				return fmt.Errorf("get AgentCredential: %w", err)
			}

			if string(candidate.Spec.Agent) == process.Spec.AgentType {
				agentRef, agentCred = ref, candidate
				break
			}
		}
	}

	if process.Spec.AgentType != "" {
		credName := defaultCredentialName
		if agentRef != nil {
			credName = agentRef.Name
		}

		creds.agentProfile = &rcplatform.AgentProfile{Type: process.Spec.AgentType, Credential: credName}
	}

	if agentRef == nil {
		return nil
	}

	if agentCred == nil {
		if workspace != nil && !slices.Contains(workspace.Spec.AgentCredentialRefs, workspacesv1alpha1.LocalReference{Name: agentRef.Name}) {
			return fmt.Errorf("agent credential %s is not referenced by Workspace %s", agentRef.Name, workspace.Name)
		}

		var err error

		agentCred, err = kube.GetCachedOne[*configsv1alpha1.AgentCredential](session, client.ObjectKey{Name: agentRef.Name, Namespace: namespace})
		if err != nil {
			return fmt.Errorf("get AgentCredential: %w", err)
		}
	}

	if process.Spec.AgentType != "" && string(agentCred.Spec.Agent) != process.Spec.AgentType {
		return fmt.Errorf("agent credential %s has agent type %s, not %s", agentCred.Name, agentCred.Spec.Agent, process.Spec.AgentType)
	}

	data, _, err := kube.ReadSecretKey(session, namespace, &corev1.SecretKeySelector{Name: agentCred.Spec.SecretKeyRef.Name, Key: agentCred.Spec.SecretKeyRef.Key})
	if err != nil {
		return fmt.Errorf("read AgentCredential Secret: %w", err)
	}

	creds.files["agent/auth.json"] = slices.Clone(data)

	return nil
}

func appendGenericCredential(session reconcilex.Session, namespace, refName string, credential *configsv1alpha1.Credential, creds *resolvedCredentials, mountOwners map[string]string) error {
	kube := session.Kube()
	readSecret := func(ref configsv1alpha1.SecretKeyReference) ([]byte, error) {
		data, _, err := kube.ReadSecretKey(session, namespace, &corev1.SecretKeySelector{Name: ref.Name, Key: ref.Key})
		if err != nil {
			return nil, fmt.Errorf("read Credential %s secret data: %w", credential.Name, err)
		}

		return slices.Clone(data), nil
	}

	prefix := path.Join("credentials", refName)

	switch credential.Spec.Type {
	case configsv1alpha1.CredentialTypeSSHPrivateKey:
		if credential.Spec.SSHPrivateKey == nil {
			return fmt.Errorf("sshPrivateKey Credential %s has no sshPrivateKey configuration", credential.Name)
		}

		var err error

		creds.files[path.Join(prefix, "id")], err = readSecret(credential.Spec.SSHPrivateKey.PrivateKeyRef)
		if err == nil {
			creds.files[path.Join(prefix, "known_hosts")], err = readSecret(credential.Spec.SSHPrivateKey.KnownHostsRef)
		}

		if err != nil {
			return err
		}

		if credential.Spec.SSHPrivateKey.Config != "" {
			creds.sshConfigFragments[refName] = credential.Spec.SSHPrivateKey.Config
		}
	case configsv1alpha1.CredentialTypeHTTPBasicAuth:
		creds.files[path.Join(prefix, "username")] = []byte(credential.Spec.HTTPBasicAuth.Username)

		password, err := readSecret(credential.Spec.HTTPBasicAuth.PasswordRef)
		if err != nil {
			return err
		}

		creds.files[path.Join(prefix, "password")] = password
	case configsv1alpha1.CredentialTypeHTTPBearerToken:
		token, err := readSecret(credential.Spec.HTTPBearerToken.TokenRef)
		if err != nil {
			return err
		}

		creds.files[path.Join(prefix, "token")] = token
	case configsv1alpha1.CredentialTypeHTTPHeaders:
		for _, header := range credential.Spec.HTTPHeaders.Headers {
			val, err := readSecret(header.ValueRef)
			if err != nil {
				return err
			}

			creds.files[path.Join(prefix, header.Name)] = val
		}
	case configsv1alpha1.CredentialTypeProcess:
		if credential.Spec.Process == nil {
			return fmt.Errorf("process Credential %s has no process configuration", credential.Name)
		}

		for index, file := range credential.Spec.Process.Files {
			if owner, exists := mountOwners[file.MountPath]; exists {
				return fmt.Errorf("credentials %s and %s project to the same path %s", owner, refName, file.MountPath)
			}

			data, err := readSecret(file.DataRef)
			if err != nil {
				return err
			}

			source := path.Join(prefix, "files", strconv.Itoa(index))
			mountOwners[file.MountPath] = refName
			creds.files[source] = data
			creds.mounts = append(creds.mounts, processruntime.CredentialMount{Source: source, Target: file.MountPath})
		}

		for _, variable := range credential.Spec.Process.Envs {
			if previous, exists := creds.environment[variable.Name]; exists && previous != variable.Value {
				return fmt.Errorf("selected Credentials define conflicting values for environment variable %s", variable.Name)
			}

			creds.environment[variable.Name] = variable.Value
		}
	default:
		return fmt.Errorf("credential %s has unsupported type %s", credential.Name, credential.Spec.Type)
	}

	return nil
}
