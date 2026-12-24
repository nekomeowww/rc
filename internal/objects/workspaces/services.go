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
	"slices"
	"strconv"

	corev1 "k8s.io/api/core/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/needypod"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/needy"
)

const (
	ReasonInvalidServiceEnvironment = "InvalidServiceEnvironment"
	// NeedyExecutorServiceName is the service that runs the needy executor
	// runner of spec.needy.executor.
	NeedyExecutorServiceName = "needy-executor"
	// NeedyCredentialVariable carries the executor runner's credential.
	NeedyCredentialVariable = "NEEDY_RUNNER_CREDENTIAL"
)

// needyExecutorService runs the Workspace's needy executor runner. It dials
// the namespace's daemon and reports exec traffic as runtime activity, so a
// Workspace that executes an Actor's commands is not suspended as idle.
func needyExecutorService(workspace *workspacesv1alpha1.Workspace) workspacesv1alpha1.WorkspaceService {
	return workspacesv1alpha1.WorkspaceService{
		Name: NeedyExecutorServiceName,
		Command: needy.NewCLI(needy.WithExecutable(rcplatform.NeedyDirectory+"/needy")).ExecutorRunner(
			needy.WithExecutorName(needypod.WorkspaceRunnerName(workspace.Name)),
			needy.WithExecutorAddress("tcp://"+needypod.DaemonAddress(workspace.Namespace)),
			needy.WithExecutorCredentialEnv(NeedyCredentialVariable),
			needy.WithExecutorActivityHook(rcplatform.RCKubeDirectory+"/rc-kube process touch"),
		).Args(),
		Env: []corev1.EnvVar{
			{
				Name: NeedyCredentialVariable,
				ValueFrom: &corev1.EnvVarSource{
					SecretKeyRef: &corev1.SecretKeySelector{
						Name: needypod.ExecutorSecretName(workspace.Name),
						Key:  needypod.CredentialKey,
					},
				},
			},
		},
	}
}

// CompileWorkspaceServices turns spec.services into the rc-kube wire form.
// Each service receives the Workspace env, which a WorkspaceExec also receives
// by default, overridden by its own env. A value read from a Secret or
// ConfigMap stays a reference: it becomes a runtime container variable that
// Kubernetes resolves at container start, so no secret value enters the Pod
// spec. The result is deterministic, because it is part of the runtime
// plan fingerprint.
func CompileWorkspaceServices(workspace *workspacesv1alpha1.Workspace) ([]processruntime.Service, []corev1.EnvVar, string, string) {
	specified := workspace.Spec.Services
	if workspace.Spec.Needy != nil && workspace.Spec.Needy.Executor != nil {
		for _, service := range specified {
			if service.Name == NeedyExecutorServiceName {
				return nil, nil, ReasonInvalidServiceEnvironment, fmt.Sprintf("Service name %s is reserved for spec.needy.executor", NeedyExecutorServiceName)
			}
		}

		specified = append(slices.Clone(specified), needyExecutorService(workspace))
	}

	if len(specified) == 0 {
		return nil, nil, "", ""
	}

	services := make([]processruntime.Service, 0, len(specified))

	var containerEnvironment []corev1.EnvVar

	for _, service := range specified {
		variables := make(map[string]corev1.EnvVar, len(workspace.Spec.Env)+len(service.Env))
		for _, variable := range workspace.Spec.Env {
			variables[variable.Name] = variable
		}

		for _, variable := range service.Env {
			variables[variable.Name] = variable
		}

		names := make([]string, 0, len(variables))
		for name := range variables {
			names = append(names, name)
		}

		slices.Sort(names)

		compiled := processruntime.Service{
			Name:             service.Name,
			Command:          slices.Clone(service.Command),
			WorkingDirectory: service.WorkingDirectory,
		}
		if compiled.WorkingDirectory == "" {
			compiled.WorkingDirectory = workspace.Spec.DefaultWorkingDirectory
		}

		for _, name := range names {
			variable := variables[name]
			if variable.ValueFrom == nil {
				if compiled.Environment == nil {
					compiled.Environment = make(map[string]string)
				}

				compiled.Environment[name] = variable.Value

				continue
			}

			if variable.ValueFrom.SecretKeyRef == nil && variable.ValueFrom.ConfigMapKeyRef == nil {
				return nil, nil, ReasonInvalidServiceEnvironment, fmt.Sprintf("Service %s variable %s must come from a value, a Secret key, or a ConfigMap key", service.Name, name)
			}

			containerName := processruntime.ServiceEnvironmentPrefix + strconv.Itoa(len(containerEnvironment))
			containerEnvironment = append(containerEnvironment, corev1.EnvVar{
				Name:      containerName,
				ValueFrom: variable.ValueFrom.DeepCopy(),
			})

			if compiled.EnvironmentFrom == nil {
				compiled.EnvironmentFrom = make(map[string]string)
			}

			compiled.EnvironmentFrom[name] = containerName
		}

		services = append(services, compiled)
	}

	return services, containerEnvironment, "", ""
}
