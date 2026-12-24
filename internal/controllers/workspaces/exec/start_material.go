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
	"context"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

// Target holds the resolved runtime Pod, environment, and credentials needed
// to start, inspect, or stop a WorkspaceExec.
type Target = workspaceobj.ResolvedProcessTarget

// startReaders reads what a start needs. Objects come from objects, usually
// the informer cache. Secret values come from secrets, an uncached reader:
// the manager may cache only Secrets labeled metadata.LabelSecretConsumer,
// and a start happens once per WorkspaceExec.
type startReaders struct {
	objects client.Reader
	secrets client.Reader
}

// secretValue reads ref.Key of a Secret in namespace. An optional reference
// to a missing Secret or key returns nil.
func (readers startReaders) secretValue(ctx context.Context, namespace string, ref *corev1.SecretKeySelector) ([]byte, error) {
	optional := ref.Optional != nil && *ref.Optional
	secret := new(corev1.Secret)

	err := readers.secrets.Get(ctx, client.ObjectKey{Namespace: namespace, Name: ref.Name}, secret)
	if err != nil {
		if apierrors.IsNotFound(err) && optional {
			return nil, nil
		}

		return nil, fmt.Errorf("get Secret %s: %w", ref.Name, err)
	}

	value, found := secret.Data[ref.Key]
	if !found {
		if optional {
			return nil, nil
		}

		return nil, fmt.Errorf("secret %s has no key %s", ref.Name, ref.Key)
	}

	return value, nil
}

// configMapValue reads ref.Key of a ConfigMap in namespace. An optional
// reference to a missing ConfigMap or key returns ("", false, nil).
func (readers startReaders) configMapValue(ctx context.Context, namespace string, ref *corev1.ConfigMapKeySelector) (string, bool, error) {
	optional := ref.Optional != nil && *ref.Optional
	configMap := new(corev1.ConfigMap)

	err := readers.objects.Get(ctx, client.ObjectKey{Namespace: namespace, Name: ref.Name}, configMap)
	if err != nil {
		if apierrors.IsNotFound(err) && optional {
			return "", false, nil
		}

		return "", false, fmt.Errorf("get ConfigMap %s: %w", ref.Name, err)
	}

	value, found := configMap.Data[ref.Key]
	if !found {
		if optional {
			return "", false, nil
		}

		return "", false, fmt.Errorf("configmap %s has no key %s", ref.Name, ref.Key)
	}

	return value, true, nil
}

// resolveStartTarget adds the working directory, environment, and projected
// credentials of process to its ready target.
func resolveStartTarget(ctx context.Context, readers startReaders, process *workspacesv1alpha1.WorkspaceExec, ready *TargetReadiness) (*Target, error) {
	workingDir := process.Spec.WorkingDirectory
	defaultDir := rcplatform.HomeDirectory

	if ready.workspace != nil {
		defaultDir = rcplatform.WorkspaceDirectory
		if workingDir == "" {
			workingDir = ready.workspace.Spec.DefaultWorkingDirectory
		}
	}

	envVars, err := resolveEnvironmentVars(ctx, readers, ready.workspace, process)
	if err != nil {
		return nil, err
	}

	creds, err := resolveCredentials(ctx, readers, process.Namespace, process, ready.workspace)
	if err != nil {
		return nil, err
	}

	return &Target{
		Workspace:             ready.workspace,
		Platform:              ready.platform,
		Runtime:               ready.platform.ProcessTarget(process.Namespace, ready.pod.Name, workspaceobj.RuntimeContainerName),
		PodUID:                string(ready.pod.UID),
		WorkingDir:            workingDir,
		DefaultDirectory:      defaultDir,
		Environment:           envVars,
		AgentProfile:          creds.agentProfile,
		Credentials:           creds.files,
		Mounts:                creds.mounts,
		CredentialEnvironment: creds.environment,
		SSHConfigFragments:    creds.sshConfigFragments,
	}, nil
}

// BuildStartRequest renders the rc-kube StartRequest from process and target.
func BuildStartRequest(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec, target *Target) (processruntime.StartRequest, error) {
	intent := workspaceobj.NewProcessIntent(process, target)

	if target.AgentProfile != nil {
		log := logf.FromContext(ctx)
		if _, exists := intent.Environment["RC_AGENT_HOME"]; exists {
			log.Info("WorkspaceExec environment overrides automatic Agent home", "name", process.Name, "variable", "RC_AGENT_HOME")
		}

		if process.Spec.AgentType == string(configsv1alpha1.AgentTypeCodex) {
			if _, exists := intent.Environment["CODEX_HOME"]; exists {
				log.Info("WorkspaceExec environment overrides automatic Agent home", "name", process.Name, "variable", "CODEX_HOME")
			}
		}
	}

	if ctx.Err() != nil {
		return processruntime.StartRequest{}, fmt.Errorf("prepare start request: %w", ctx.Err())
	}

	return target.Platform.Process(intent), nil
}

func resolveEnvironmentVars(ctx context.Context, readers startReaders, workspace *workspacesv1alpha1.Workspace, process *workspacesv1alpha1.WorkspaceExec) (map[string]string, error) {
	capacity := len(process.Spec.Env)
	if workspace != nil {
		capacity += len(workspace.Spec.Env) + 2
	}

	values := make(map[string]string, capacity)

	if workspace != nil {
		for _, variable := range workspace.Spec.Env {
			switch {
			case variable.ValueFrom == nil:
				values[variable.Name] = variable.Value
			case variable.ValueFrom.SecretKeyRef != nil:
				data, err := readers.secretValue(ctx, workspace.Namespace, variable.ValueFrom.SecretKeyRef)
				if err != nil {
					return nil, fmt.Errorf("resolve Workspace environment variable %s: %w", variable.Name, err)
				}

				values[variable.Name] = string(data)
			case variable.ValueFrom.ConfigMapKeyRef != nil:
				val, _, err := readers.configMapValue(ctx, workspace.Namespace, variable.ValueFrom.ConfigMapKeyRef)
				if err != nil {
					return nil, fmt.Errorf("resolve Workspace environment variable %s: %w", variable.Name, err)
				}

				values[variable.Name] = val
			default:
				return nil, fmt.Errorf("resolve Workspace environment variable %s: %w", variable.Name, errors.New("fieldRef and resourceFieldRef are not supported for process environment"))
			}
		}
	}

	if process.Spec.EnvSecretRef == nil {
		return values, nil
	}

	secret := new(corev1.Secret)

	err := readers.secrets.Get(ctx, client.ObjectKey{Name: process.Spec.EnvSecretRef.Name, Namespace: process.Namespace}, secret)
	if err != nil {
		return nil, fmt.Errorf("get process environment Secret: %w", err)
	}

	for _, variable := range process.Spec.Env {
		key := variable.Key
		if key == "" {
			key = variable.Name
		}

		value, ok := secret.Data[key]
		if !ok {
			return nil, fmt.Errorf("process environment Secret %s has no key %s", secret.Name, key)
		}

		values[variable.Name] = string(value)
	}

	return values, nil
}
