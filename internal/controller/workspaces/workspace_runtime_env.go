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
	"maps"
	"slices"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/rckube"
)

const (
	reasonInvalidWorkspaceEnvironment = "InvalidWorkspaceEnvironment"
	reasonInvalidLifecycleEnvironment = "InvalidLifecycleEnvironment"
)

// compileWorkspaceEnvironment turns optional WorkspaceSetup activations and
// workspace.Spec.Env into the rc-kube runtime container transport variables
// (manifest + Secret/ConfigMap key refs). Values read from Secrets or
// ConfigMaps stay as Kubernetes EnvVarSource references so no secret value ever
// enters the Pod spec.
func compileWorkspaceEnvironment(workspace *workspacesv1alpha1.Workspace, setupActivation *rckube.RuntimeActivation) ([]corev1.EnvVar, string, string) {
	hasSetupActivation := setupActivation != nil &&
		(len(setupActivation.Env) > 0 || len(setupActivation.PathPrepend) > 0 || len(setupActivation.ShellHooks) > 0)
	if len(workspace.Spec.Env) == 0 && !hasSetupActivation {
		return nil, "", ""
	}

	manifest := rckube.WorkspaceEnvManifest{}
	if hasSetupActivation {
		if len(setupActivation.Env) > 0 {
			manifest.Env = make(map[string]string, len(setupActivation.Env))
			maps.Copy(manifest.Env, setupActivation.Env)
		}
		if len(setupActivation.PathPrepend) > 0 {
			manifest.PathPrepend = slices.Clone(setupActivation.PathPrepend)
		}
		if len(setupActivation.ShellHooks) > 0 {
			manifest.ShellHooks = slices.Clone(setupActivation.ShellHooks)
		}
	}

	variables := make(map[string]corev1.EnvVar, len(workspace.Spec.Env))
	for _, variable := range workspace.Spec.Env {
		variables[variable.Name] = variable
	}
	names := make([]string, 0, len(variables))
	for name := range variables {
		names = append(names, name)
	}
	slices.Sort(names)

	var valueFromVars []corev1.EnvVar
	for _, name := range names {
		variable := variables[name]
		if variable.ValueFrom == nil {
			if manifest.Env == nil {
				manifest.Env = make(map[string]string)
			}
			manifest.Env[name] = variable.Value
			continue
		}
		if variable.ValueFrom.SecretKeyRef == nil && variable.ValueFrom.ConfigMapKeyRef == nil {
			return nil, reasonInvalidWorkspaceEnvironment, fmt.Sprintf("Workspace variable %s must come from a value, a Secret key, or a ConfigMap key", name)
		}
		delete(manifest.Env, name)
		containerName := rckube.WorkspaceEnvPrefix + strconv.Itoa(len(valueFromVars))
		valueFromVars = append(valueFromVars, corev1.EnvVar{
			Name:      containerName,
			ValueFrom: variable.ValueFrom.DeepCopy(),
		})
		if manifest.EnvFrom == nil {
			manifest.EnvFrom = make(map[string]string)
		}
		manifest.EnvFrom[name] = containerName
	}

	encoded, err := rckube.EncodeWorkspaceEnvManifest(manifest)
	if err != nil {
		return nil, reasonInvalidWorkspaceEnvironment, fmt.Sprintf("Could not encode Workspace environment manifest: %v", err)
	}

	result := make([]corev1.EnvVar, 0, 1+len(valueFromVars))
	result = append(result, corev1.EnvVar{
		Name:  rckube.WorkspaceEnvManifestVar,
		Value: encoded,
	})
	result = append(result, valueFromVars...)

	return result, "", ""
}

// resolveWorkspaceEnvironment compiles merged WorkspaceSetup activations and
// Workspace.Spec.Env and checks that each non-optional referenced Secret and
// ConfigMap exists.
func (r *WorkspaceReconciler) resolveWorkspaceEnvironment(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace) (string, string, error) {
	environment, reason, message := compileWorkspaceEnvironment(workspace, resolved.setupActivation)
	if reason != "" {
		return reason, message, nil
	}
	for _, variable := range environment {
		if variable.ValueFrom == nil {
			continue
		}
		if reason, message, err := r.checkEnvVarSourceExists(ctx, workspace.Namespace, variable.ValueFrom, "a Workspace variable"); err != nil || reason != "" {
			return reason, message, err
		}
	}
	resolved.workspaceEnvironment = environment

	return "", "", nil
}

// resolveWorkspaceLifecycleInitialize validates step-level secretRefs,
// configMapRefs, and env[].valueFrom references and builds isolated
// workspaceInitializer definitions for each spec.lifecycle.initialize step.
func (r *WorkspaceReconciler) resolveWorkspaceLifecycleInitialize(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace) (string, string, error) {
	if workspace.Spec.Lifecycle == nil {
		return "", "", nil
	}
	for index, action := range workspace.Spec.Lifecycle.Initialize {
		resolvedAction, err := resolveLifecycleAction(action)
		if err != nil {
			return "", "", fmt.Errorf("resolve Workspace initialize action %d: %w", index+1, err)
		}
		stepContext := fmt.Sprintf("lifecycle initialize action %d", index+1)
		if action.Name != "" {
			stepContext = fmt.Sprintf("lifecycle initialize action %d (%s)", index+1, action.Name)
		}
		for _, variable := range action.Env {
			if variable.ValueFrom == nil {
				continue
			}
			if variable.ValueFrom.SecretKeyRef == nil && variable.ValueFrom.ConfigMapKeyRef == nil {
				return reasonInvalidLifecycleEnvironment, fmt.Sprintf("Variable %s in %s must come from a value, a Secret key, or a ConfigMap key", variable.Name, stepContext), nil
			}
			if reason, message, err := r.checkEnvVarSourceExists(ctx, workspace.Namespace, variable.ValueFrom, stepContext); err != nil || reason != "" {
				return reason, message, err
			}
		}

		var stepVolumes []corev1.Volume
		var stepMounts []corev1.VolumeMount
		for refIndex, reference := range action.ConfigMapRefs {
			configMap := new(corev1.ConfigMap)
			if err := r.Get(ctx, types.NamespacedName{Name: reference.Name, Namespace: workspace.Namespace}, configMap); err != nil {
				if errors.IsNotFound(err) {
					return reasonConfigMapNotFound, fmt.Sprintf("ConfigMap %s referenced by %s does not exist", reference.Name, stepContext), nil
				}
				return "", "", fmt.Errorf("get Workspace lifecycle ConfigMap: %w", err)
			}
			volumeName := fmt.Sprintf("init-%d-config-%d", index, refIndex)
			mountPath := reference.MountPath
			if mountPath == "" {
				mountPath = resolved.runtime.ConfigMapMountPath(reference.Name)
			}
			stepVolumes = append(stepVolumes, corev1.Volume{
				Name: volumeName,
				VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{
						LocalObjectReference: corev1.LocalObjectReference{Name: reference.Name},
					},
				},
			})
			stepMounts = append(stepMounts, corev1.VolumeMount{
				Name:      volumeName,
				MountPath: mountPath,
				ReadOnly:  true,
			})
		}
		for refIndex, reference := range action.SecretRefs {
			secret := new(corev1.Secret)
			if err := r.Get(ctx, types.NamespacedName{Name: reference.Name, Namespace: workspace.Namespace}, secret); err != nil {
				if errors.IsNotFound(err) {
					return reasonSecretNotFound, fmt.Sprintf("Secret %s referenced by %s does not exist", reference.Name, stepContext), nil
				}
				return "", "", fmt.Errorf("get Workspace lifecycle Secret: %w", err)
			}
			volumeName := fmt.Sprintf("init-%d-secret-%d", index, refIndex)
			mountPath := reference.MountPath
			if mountPath == "" {
				mountPath = resolved.runtime.SecretMountPath(reference.Name)
			}
			stepVolumes = append(stepVolumes, corev1.Volume{
				Name: volumeName,
				VolumeSource: corev1.VolumeSource{
					Secret: &corev1.SecretVolumeSource{
						SecretName: reference.Name,
					},
				},
			})
			stepMounts = append(stepMounts, corev1.VolumeMount{
				Name:      volumeName,
				MountPath: mountPath,
				ReadOnly:  true,
			})
		}

		stepImage := action.Image
		if stepImage == "" {
			stepImage = resolved.image
		}
		resolved.initializers = append(resolved.initializers, workspaceInitializer{
			name:      fmt.Sprintf("rc-initialize-%d", index),
			image:     stepImage,
			action:    resolvedAction,
			env:       slices.Clone(action.Env),
			volumes:   stepVolumes,
			mounts:    stepMounts,
			resources: *action.Resources.DeepCopy(),
		})
	}

	return "", "", nil
}

func (r *WorkspaceReconciler) checkEnvVarSourceExists(ctx context.Context, namespace string, source *corev1.EnvVarSource, owner string) (string, string, error) {
	var object client.Object
	var name, notFoundReason, kind string
	switch {
	case source.SecretKeyRef != nil:
		if source.SecretKeyRef.Optional != nil && *source.SecretKeyRef.Optional {
			return "", "", nil
		}
		object = new(corev1.Secret)
		name = source.SecretKeyRef.Name
		notFoundReason = reasonSecretNotFound
		kind = "Secret"
	case source.ConfigMapKeyRef != nil:
		if source.ConfigMapKeyRef.Optional != nil && *source.ConfigMapKeyRef.Optional {
			return "", "", nil
		}
		object = new(corev1.ConfigMap)
		name = source.ConfigMapKeyRef.Name
		notFoundReason = reasonConfigMapNotFound
		kind = "ConfigMap"
	default:
		return "", "", nil
	}
	if err := r.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, object); err != nil {
		if errors.IsNotFound(err) {
			return notFoundReason, fmt.Sprintf("%s %s referenced by %s does not exist", kind, name, owner), nil
		}
		return "", "", fmt.Errorf("get %s %s: %w", kind, name, err)
	}

	return "", "", nil
}
