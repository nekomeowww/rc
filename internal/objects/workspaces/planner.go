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
	"path"
	"strings"

	"github.com/nekomeowww/rc/pkg/cfval"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/common/lifecycle"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
)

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
	case podspec.Darwin:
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

func runtimeCapabilities(runtime podspec.Runtime) osCapabilities {
	if runtime.IsHyperVVM() {
		return osCapabilities{
			SupportsEnvironments:    false,
			SupportsMounts:          false,
			SupportsProjections:     false,
			SupportsServices:        true,
			SupportsPVC:             false,
			SupportsHotMounts:       false,
			SupportsLXCFS:           false,
			DefaultAutomountSAToken: false,
		}
	}

	return platformCapabilities(runtime.OS())
}

// resolveWorkspacePlatform resolves the platform the Workspace runs on from
// its OS, its own placement, and the configured RuntimeClass. The error is
// returned as podspec reports it: RuntimePlatformCondition uses it as the
// condition message.
func resolveWorkspacePlatform(workspace *workspacesv1alpha1.Workspace, cfg ReconciledManagerConfig) (podspec.Runtime, error) {
	return podspec.Resolve(podspec.Target{
		OS: workspace.Spec.OS,
		Placement: podspec.Placement{
			NodeSelector:     workspace.Spec.NodeSelector,
			Tolerations:      cfg.ResolveTolerations(workspace.Spec.Tolerations),
			Affinity:         workspace.Spec.Affinity,
			RuntimeClassName: cfg.RuntimeClassName().ToPtr(),
		},
	})
}

// PlanPlatform resolves the target platform, validates OS capability
// constraints against the Workspace spec, and populates platform-derived fields
// on the planned workspace without performing any cluster I/O.
func PlanPlatform(workspace *workspacesv1alpha1.Workspace, cfg ReconciledManagerConfig) (*ResolvedWorkspace, error) {
	resolved := &ResolvedWorkspace{
		Image:         workspace.Status.RuntimeImage,
		GPUResources:  gpuResourcesFromManagerConfig(cfg.Effective.GPU),
		ManagerConfig: cfg,
	}

	platform, err := resolveWorkspacePlatform(workspace, cfg)
	if err != nil {
		reason, message := RuntimePlatformCondition(err)
		return resolved, conditions.Block(reason, message)
	}

	resolved.Runtime = platform
	caps := runtimeCapabilities(platform)

	// TODO: Darwin and Hyper-V VM runtimes mount no Kubernetes volumes for
	// environments or projected configs. Support environments once those
	// VM providers can receive activation and replay inputs.
	if !caps.SupportsEnvironments && len(workspace.Spec.Environments) > 0 {
		if platform.IsHyperVVM() {
			return resolved, conditions.Block("UnsupportedHyperVEnvironment", "Hyper-V VM Workspaces do not support WorkspaceEnvironments")
		}

		return resolved, conditions.Block("UnsupportedDarwinEnvironment", "Darwin Workspaces do not support WorkspaceEnvironments")
	}

	if !caps.SupportsMounts && len(workspace.Spec.Mounts) > 0 {
		if platform.IsHyperVVM() {
			return resolved, conditions.Block("UnsupportedHyperVMount", "Hyper-V VM Workspaces do not support Repository or Worktree PVC mounts")
		}

		return resolved, conditions.Block("UnsupportedDarwinMount", "Darwin Workspaces do not support Repository or Worktree PVC mounts")
	}

	if !caps.SupportsProjections && (len(workspace.Spec.ConfigMapRefs) > 0 || len(workspace.Spec.SecretRefs) > 0) {
		if platform.IsHyperVVM() {
			return resolved, conditions.Block("UnsupportedHyperVProjection", "Hyper-V VM Workspaces do not support ConfigMap or Secret volume mounts")
		}

		return resolved, conditions.Block("UnsupportedDarwinProjection", "Darwin Workspaces do not support ConfigMap or Secret volume mounts")
	}

	if !caps.SupportsServices && len(workspace.Spec.Services) > 0 {
		return resolved, conditions.Block("UnsupportedDarwinServices", "Darwin Workspaces do not support services")
	}

	if platform.OS() == podspec.Darwin {
		if cfg.Effective.Runtime.DarwinWorkspaceRoot == "" {
			return resolved, conditions.Block("DarwinWorkspaceRootRequired", "The controller must configure --darwin-workspace-root")
		}

		resolved.HomeHostPath = path.Join(cfg.Effective.Runtime.DarwinWorkspaceRoot, workspace.Namespace, workspace.Name)
		resolved.DesiredImage = resolved.ManagerConfig.RunnerImage().ToValue()

		if resolved.Image == "" {
			resolved.Image = resolved.DesiredImage
		}

		if resolved.Image == "" {
			return resolved, conditions.Block(ReasonImageRequired, "Darwin Workspace runtime image is empty")
		}

		return resolved, nil
	}

	if platform.IsHyperVVM() {
		resolved.DesiredImage = resolved.ManagerConfig.RunnerImage().ToValue()

		if resolved.Image == "" {
			resolved.Image = resolved.DesiredImage
		}

		if resolved.Image == "" {
			return resolved, conditions.Block(ReasonImageRequired, "Hyper-V VM Workspace runtime image is empty")
		}

		return resolved, nil
	}

	if caps.SupportsLXCFS {
		resolved.LXCFSDir = cfg.Effective.Runtime.LXCFSDir
		resolved.podLevelResources = cfg.PodLevelResources()
		resolved.RCKubeImage = cfg.RCKubeImage().ToValue()
		resolved.EnvToolsImage = cfg.EnvToolsImage().ToValue()
	}

	return resolved, nil
}

// PlanBlankWorkspace validates and resolves storage and image defaults for a
// Workspace without a Home environment.
func PlanBlankWorkspace(workspace *workspacesv1alpha1.Workspace, resolved *ResolvedWorkspace) error {
	if workspace.Spec.Storage != nil {
		resolved.Storage = *workspace.Spec.Storage
	} else {
		cfg := resolved.ManagerConfig.ResolvedHomeConfig
		if cfg == nil || cfg.HomeStorageClass().ToValue() == "" {
			return conditions.Block("StorageRequired", "A blank Workspace requires spec.storage or a default home StorageClass")
		}

		// Match rcctl workspace create when the manager supplies the home class.
		resolved.Storage.Size = resource.MustParse("20Gi")
	}

	resolved.DesiredImage = resolved.ManagerConfig.RunnerImage().ToValue()

	if resolved.Image == "" {
		resolved.Image = resolved.DesiredImage
	}

	return nil
}

// PlanHomeEnvironmentMatch verifies that an existing home PVC was created from
// the same Home WorkspaceEnvironment that the Workspace currently references.
func PlanHomeEnvironmentMatch(home *corev1.PersistentVolumeClaim, resolved *ResolvedWorkspace) error {
	source := home.Annotations[workspaceEnvironmentAnnotation]
	if resolved.Environment != "" && source != "" && source != resolved.Environment {
		message := fmt.Sprintf(
			"The home volume %s was created from WorkspaceEnvironment %s, not %s; restore spec.environments or recreate the Workspace to use %s",
			home.Name,
			source,
			resolved.Environment,
			resolved.Environment,
		)

		return conditions.Block(ReasonHomeEnvironmentChanged, message)
	}

	return nil
}

// PlanMountConstraints validates OS-level mount path and reserved-name rules
// without touching the cluster.
func PlanMountConstraints(mounts []workspacesv1alpha1.WorkspaceMount, os corev1.OSName, lxcfsDir string) error {
	if platformCapabilities(os).SupportsHotMounts {
		if reason, message := validateHotMountPaths(mounts); reason != "" {
			return conditions.Block(reason, message)
		}
	}

	if lxcfsDir != "" {
		for _, mount := range mounts {
			if strings.HasPrefix(mount.Name, podspec.LXCFSVolumePrefix) {
				return conditions.Block("ReservedMountName", "Mount name "+mount.Name+" is reserved for LXCFS mounts")
			}
		}
	}

	return nil
}

// PlanMountPath validates and normalizes a WorkspaceMount path.
func PlanMountPath(mount workspacesv1alpha1.WorkspaceMount) (string, error) {
	cleanPath := path.Clean(mount.Path)
	if cleanPath == "." || cleanPath == ".." || strings.HasPrefix(cleanPath, "../") || path.IsAbs(mount.Path) || strings.ContainsAny(mount.Path, `\:`) {
		return "", conditions.Block("InvalidMountPath", "Mount "+mount.Name+" has an invalid path")
	}

	return cleanPath, nil
}

// PlanServiceAccount resolves the runtime ServiceAccount and token
// automount flag from the Workspace spec, resolved manager configuration,
// and target runtime capabilities.
//
// Precedence: explicit workspace.spec.automountServiceAccountToken >
// manager defaults (defaults.rules > defaults.workspace, only on runtimes
// whose default supports ServiceAccount token automounting) > runtime
// built-in default.
func PlanServiceAccount(
	workspace *workspacesv1alpha1.Workspace,
	runtime podspec.Runtime,
	automount cfval.Field[bool],
) (string, bool) {
	caps := runtimeCapabilities(runtime)
	effective := cfval.Coalesce(
		cfval.FromPtr(workspace.Spec.AutomountServiceAccountToken, cfval.SourceExplicit),
		automount.When(automount.IsExplicit() || caps.DefaultAutomountSAToken),
		cfval.Of(caps.DefaultAutomountSAToken, cfval.SourceBuiltin),
	)
	if !effective.ToValue() {
		return "", false
	}

	serviceAccount := workspace.Spec.ServiceAccountName
	if serviceAccount == "" {
		serviceAccount = DefaultWorkspaceServiceAccount
	}

	return serviceAccount, true
}

// PlanLifecycle compiles spec.lifecycle hooks into runtime
// initializers and beforeStop actions.
func PlanLifecycle(spec *workspacesv1alpha1.WorkspaceLifecycle, image string) ([]WorkspaceInitializer, []lifecycle.Action, error) {
	if spec == nil {
		return nil, nil, nil
	}

	var (
		initializers []WorkspaceInitializer
		beforeStop   []lifecycle.Action
	)

	for index, action := range spec.Initialize {
		resolvedAction, err := resolveLifecycleAction(action)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve Workspace initialize action %d: %w", index+1, err)
		}

		initializers = append(initializers, WorkspaceInitializer{
			Name:   fmt.Sprintf("rc-initialize-%d", index),
			Image:  image,
			Action: *resolvedAction,
		})
	}

	for index, action := range spec.BeforeStop {
		resolvedAction, err := resolveLifecycleAction(action)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve Workspace beforeStop action %d: %w", index+1, err)
		}

		beforeStop = append(beforeStop, *resolvedAction)
	}

	return initializers, beforeStop, nil
}

// PlanDesiredState returns the effective desired state for a Workspace spec.
func PlanDesiredState(spec workspacesv1alpha1.WorkspaceSpec) workspacesv1alpha1.WorkspaceDesiredState {
	if spec.DesiredState == "" {
		return workspacesv1alpha1.WorkspaceDesiredStateRunning
	}

	return spec.DesiredState
}
