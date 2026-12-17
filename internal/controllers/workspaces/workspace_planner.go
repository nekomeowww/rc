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
	stderrors "errors"
	"fmt"
	"path"
	"strings"

	corev1 "k8s.io/api/core/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/lifecycle"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

// planRejection is a typed, structured reason a Workspace cannot be reconciled
// into a running Pod yet. Retryable indicates a transient dependency condition
// (such as a referenced object not yet existing or not yet ready) that should
// be requeued after workspaceDependencyRequeue.
type planRejection struct { //nolint:errname // typed domain rejection implementing error
	Reason    string
	Message   string
	Retryable bool
}

func (r *planRejection) Error() string {
	if r.Message == "" {
		return r.Reason
	}

	return r.Reason + ": " + r.Message
}

func permanentRejection(reason, message string) *planRejection {
	return &planRejection{
		Reason:    reason,
		Message:   message,
		Retryable: false,
	}
}

func retryableRejection(reason, message string) *planRejection {
	return &planRejection{
		Reason:    reason,
		Message:   message,
		Retryable: true,
	}
}

func asPlanRejection(err error) (*planRejection, bool) {
	return stderrors.AsType[*planRejection](err)
}

// osCapabilities describes the Workspace features supported by a target OS.
type osCapabilities struct {
	SupportsEnvironments    bool
	SupportsMounts          bool
	SupportsProjections     bool
	SupportsServices        bool
	SupportsPVC             bool
	SupportsHotMounts       bool
	SupportsLXCFS           bool
	DefaultAutomountSAToken bool
}

func platformCapabilities(os corev1.OSName) osCapabilities {
	switch os {
	case rcplatform.Darwin:
		return osCapabilities{
			SupportsEnvironments:    false,
			SupportsMounts:          false,
			SupportsProjections:     false,
			SupportsServices:        false,
			SupportsPVC:             false,
			SupportsHotMounts:       false,
			SupportsLXCFS:           false,
			DefaultAutomountSAToken: false,
		}
	case corev1.Windows:
		return osCapabilities{
			SupportsEnvironments:    true,
			SupportsMounts:          true,
			SupportsProjections:     true,
			SupportsServices:        true,
			SupportsPVC:             true,
			SupportsHotMounts:       false,
			SupportsLXCFS:           false,
			DefaultAutomountSAToken: true,
		}
	default:
		return osCapabilities{
			SupportsEnvironments:    true,
			SupportsMounts:          true,
			SupportsProjections:     true,
			SupportsServices:        true,
			SupportsPVC:             true,
			SupportsHotMounts:       true,
			SupportsLXCFS:           true,
			DefaultAutomountSAToken: true,
		}
	}
}

// workspaceControllerPolicy captures the cluster-level controller configuration
// needed by the pure Layer 1 Workspace planner.
type workspaceControllerPolicy struct {
	RunnerImage             string
	WindowsRunnerImage      string
	DarwinRunnerImage       string
	DarwinWorkspaceRoot     string
	LXCFSDir                string
	PodLevelResources       bool
	RCKubeImage             string
	EnvToolsImage           string
	DefaultRuntimeClassName string
	GPUResources            GPUResourceNames
}

// planWorkspacePlatform resolves the target platform, validates OS capability
// constraints against the Workspace spec, and populates platform-derived fields
// on the planned workspace without performing any cluster I/O.
func planWorkspacePlatform(workspace *workspacesv1alpha1.Workspace, policy workspaceControllerPolicy) (*resolvedWorkspace, error) {
	resolved := &resolvedWorkspace{
		image:        workspace.Status.RuntimeImage,
		gpuResources: policy.GPUResources,
	}

	runtimeClassName := workspace.Spec.RuntimeClassName
	if runtimeClassName == nil && policy.DefaultRuntimeClassName != "" {
		rcName := policy.DefaultRuntimeClassName
		runtimeClassName = &rcName
	}

	platform, err := rcplatform.Resolve(rcplatform.Target{
		OS: workspace.Spec.OS,
		Placement: rcplatform.Placement{
			NodeSelector:     workspace.Spec.NodeSelector,
			Tolerations:      workspace.Spec.Tolerations,
			Affinity:         workspace.Spec.Affinity,
			RuntimeClassName: runtimeClassName,
		},
	})
	if err != nil {
		reason, message := runtimePlatformCondition(err)
		return resolved, permanentRejection(reason, message)
	}

	resolved.runtime = platform
	caps := platformCapabilities(platform.OS())

	// TODO: Darwin can only replay an environment, but its runtime mounts
	// no volumes to replay into and no ConfigMap with the activation and
	// replay configs. Support environments once a Darwin runtime can
	// receive those files.
	if !caps.SupportsEnvironments && len(workspace.Spec.Environments) > 0 {
		return resolved, permanentRejection("UnsupportedDarwinEnvironment", "Darwin Workspaces do not support WorkspaceEnvironments")
	}

	if !caps.SupportsMounts && len(workspace.Spec.Mounts) > 0 {
		return resolved, permanentRejection("UnsupportedDarwinMount", "Darwin Workspaces do not support Repository or Worktree PVC mounts")
	}

	if !caps.SupportsProjections && (len(workspace.Spec.ConfigMapRefs) > 0 || len(workspace.Spec.SecretRefs) > 0) {
		return resolved, permanentRejection("UnsupportedDarwinProjection", "Darwin Workspaces do not support ConfigMap or Secret volume mounts")
	}

	if !caps.SupportsServices && len(workspace.Spec.Services) > 0 {
		return resolved, permanentRejection("UnsupportedDarwinServices", "Darwin Workspaces do not support services")
	}

	if platform.OS() == rcplatform.Darwin {
		if policy.DarwinWorkspaceRoot == "" {
			return resolved, permanentRejection("DarwinWorkspaceRootRequired", "The controller must configure --darwin-workspace-root")
		}

		resolved.homeHostPath = path.Join(policy.DarwinWorkspaceRoot, workspace.Namespace, workspace.Name)
		resolved.desiredImage = workspace.Spec.Image

		if resolved.desiredImage == "" {
			resolved.desiredImage = policy.DarwinRunnerImage
		}

		if resolved.image == "" {
			resolved.image = resolved.desiredImage
		}

		if resolved.image == "" {
			return resolved, permanentRejection(reasonImageRequired, "Darwin Workspace runtime image is empty")
		}

		return resolved, nil
	}

	if caps.SupportsLXCFS {
		resolved.lxcfsDir = policy.LXCFSDir
		resolved.podLevelResources = policy.PodLevelResources
		resolved.rcKubeImage = rcKubeImageOrDefault(policy.RCKubeImage)
		resolved.envToolsImage = envToolsImageOrDefault(policy.EnvToolsImage)
	}

	return resolved, nil
}

// planBlankWorkspace validates and resolves storage and image defaults for a
// Workspace without a Home environment.
func planBlankWorkspace(workspace *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace, policy workspaceControllerPolicy) error {
	if workspace.Spec.Storage == nil {
		return permanentRejection("StorageRequired", "A blank Workspace requires spec.storage")
	}

	resolved.storage = *workspace.Spec.Storage
	resolved.desiredImage = workspace.Spec.Image

	if resolved.desiredImage == "" {
		resolved.desiredImage = policy.RunnerImage
		if resolved.runtime.OS() == corev1.Windows {
			resolved.desiredImage = policy.WindowsRunnerImage
		}
	}

	if resolved.image == "" {
		resolved.image = resolved.desiredImage
	}

	return nil
}

// planHomeEnvironmentMatch verifies that an existing home PVC was created from
// the same Home WorkspaceEnvironment that the Workspace currently references.
func planHomeEnvironmentMatch(home *corev1.PersistentVolumeClaim, resolved *resolvedWorkspace) error {
	source := home.Annotations[workspaceEnvironmentAnnotation]
	if resolved.environment != "" && source != "" && source != resolved.environment {
		message := fmt.Sprintf(
			"The home volume %s was created from WorkspaceEnvironment %s, not %s; restore spec.environments or recreate the Workspace to use %s",
			home.Name,
			source,
			resolved.environment,
			resolved.environment,
		)

		return permanentRejection(reasonHomeEnvironmentChanged, message)
	}

	return nil
}

// planMountConstraints validates OS-level mount path and reserved-name rules
// without touching the cluster.
func planMountConstraints(mounts []workspacesv1alpha1.WorkspaceMount, os corev1.OSName, lxcfsDir string) error {
	if platformCapabilities(os).SupportsHotMounts {
		if reason, message := validateHotMountPaths(mounts); reason != "" {
			return permanentRejection(reason, message)
		}
	}

	if lxcfsDir != "" {
		for _, mount := range mounts {
			if strings.HasPrefix(mount.Name, rcplatform.LXCFSVolumePrefix) {
				return permanentRejection("ReservedMountName", fmt.Sprintf("Mount name %s is reserved for LXCFS mounts", mount.Name))
			}
		}
	}

	return nil
}

// planWorkspaceMountPath validates and normalizes a WorkspaceMount path.
func planWorkspaceMountPath(mount workspacesv1alpha1.WorkspaceMount) (string, error) {
	cleanPath := path.Clean(mount.Path)
	if cleanPath == "." || cleanPath == ".." || strings.HasPrefix(cleanPath, "../") || path.IsAbs(mount.Path) || strings.ContainsAny(mount.Path, `\:`) {
		return "", permanentRejection("InvalidMountPath", fmt.Sprintf("Mount %s has an invalid path", mount.Name))
	}

	return cleanPath, nil
}

// planWorkspaceServiceAccount resolves the runtime ServiceAccount and token
// automount flag from the Workspace spec and target OS capabilities.
func planWorkspaceServiceAccount(workspace *workspacesv1alpha1.Workspace, os corev1.OSName) (string, bool) {
	automount := platformCapabilities(os).DefaultAutomountSAToken
	if workspace.Spec.AutomountServiceAccountToken != nil {
		automount = *workspace.Spec.AutomountServiceAccountToken
	}

	if !automount {
		return "", false
	}

	serviceAccount := workspace.Spec.ServiceAccountName
	if serviceAccount == "" {
		serviceAccount = defaultWorkspaceServiceAccount
	}

	return serviceAccount, true
}

// planWorkspaceLifecycle compiles spec.lifecycle hooks into runtime
// initializers and beforeStop actions.
func planWorkspaceLifecycle(spec *workspacesv1alpha1.WorkspaceLifecycle, image string) ([]workspaceInitializer, []lifecycle.Action, error) {
	if spec == nil {
		return nil, nil, nil
	}

	var (
		initializers []workspaceInitializer
		beforeStop   []lifecycle.Action
	)

	for index, action := range spec.Initialize {
		resolvedAction, err := resolveLifecycleAction(action)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve Workspace initialize action %d: %w", index+1, err)
		}

		initializers = append(initializers, workspaceInitializer{
			name:   fmt.Sprintf("rc-initialize-%d", index),
			image:  image,
			action: resolvedAction,
		})
	}

	for index, action := range spec.BeforeStop {
		resolvedAction, err := resolveLifecycleAction(action)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve Workspace beforeStop action %d: %w", index+1, err)
		}

		beforeStop = append(beforeStop, resolvedAction)
	}

	return initializers, beforeStop, nil
}

// planDesiredState returns the effective desired state for a Workspace spec.
func planDesiredState(spec workspacesv1alpha1.WorkspaceSpec) workspacesv1alpha1.WorkspaceDesiredState {
	if spec.DesiredState == "" {
		return workspacesv1alpha1.WorkspaceDesiredStateRunning
	}

	return spec.DesiredState
}
