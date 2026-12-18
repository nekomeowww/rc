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
	"encoding/json"
	"maps"
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/utils/ptr"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/storagearchive"
)

const (
	// workspaceRuntimeConfigHashAnnotation records the manager runtime-config
	// hash active when a Workspace Pod was created. When hot reload changes the
	// hash, running Workspaces are marked Outdated without evicting their Pods.
	workspaceRuntimeConfigHashAnnotation = "workspaces.rc.ayaka.io/runtime-config-hash"
	// workspaceRolloutsAnnotation records non-default progressive rollout
	// decisions active when a Workspace Pod was created for A/B attribution.
	workspaceRolloutsAnnotation = "workspaces.rc.ayaka.io/rollouts"
	reasonManagerConfigChanged  = "ManagerConfigChanged"
)

// reconciledManagerConfig is a single point-in-time view of cluster-level
// manager configuration pinned at the start of a Reconcile pass so a concurrent
// ConfigMap reload cannot cause torn reads between Pod spec construction and
// runtime-config-hash stamping.
type reconciledManagerConfig struct {
	*managerconfig.ResolvedHomeConfig

	runtimeConfigHash string
	docker            DockerConfig
	storageArchive    storagearchive.Config
}

func (r *WorkspaceReconciler) effectiveManagerConfig(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
) reconciledManagerConfig {
	if resolved != nil && resolved.mgrCfg.ResolvedHomeConfig != nil {
		return resolved.mgrCfg
	}

	return r.resolveManagerConfig(ctx, workspace)
}

func (r *WorkspaceReconciler) resolveManagerConfig(ctx context.Context, workspace *workspacesv1alpha1.Workspace) reconciledManagerConfig {
	snap := r.Config.Current()
	if snap == nil {
		return r.staticManagerConfig(workspace)
	}

	target := snap.Resolved().ForWorkspace(workspace)
	target.Rollouts.RecordMetrics(ctx, r.RolloutMetrics)

	return reconcileHomeConfig(target, r.StorageArchive)
}

func reconcileHomeConfig(target *managerconfig.ResolvedHomeConfig, archiveSecrets storagearchive.Config) reconciledManagerConfig {
	cfg := target.Effective

	return reconciledManagerConfig{
		ResolvedHomeConfig: target,
		runtimeConfigHash:  cfg.RuntimeConfigHash(),
		docker:             dockerConfigFromManagerConfig(cfg.Docker),
		storageArchive:     archiveSecrets.WithManagerConfig(cfg.StorageArchive),
	}
}

// Hot mount helpers use the manager runner even when the Workspace specifies a custom image.
func (cfg reconciledManagerConfig) hotMountImage() string {
	return cfg.Effective.Runtime.RunnerImage
}

func (cfg reconciledManagerConfig) annotateRollouts(annotations map[string]string) {
	if cfg.ResolvedHomeConfig == nil || len(cfg.Rollouts.ActiveDecisions) == 0 {
		return
	}

	encoded, err := json.Marshal(cfg.Rollouts.ActiveDecisions)
	if err == nil {
		annotations[workspaceRolloutsAnnotation] = string(encoded)
	}
}

// Static reconcilers use the same target resolution as a live store.
func (d DockerConfig) staticConfig(cfg managerconfig.ManagerConfig) managerconfig.ResolvedConfig {
	cfg.Docker.RuntimeClass = d.RuntimeClass
	cfg.Defaults.Workspace.Docker = &managerconfig.DockerDefaults{Enabled: &d.DefaultEnabled}

	return (&managerconfig.Snapshot{Config: cfg}).Resolved()
}

func (r *WorkspaceReconciler) staticManagerConfig(workspace *workspacesv1alpha1.Workspace) reconciledManagerConfig {
	cfg := r.Docker.staticConfig(managerconfig.ManagerConfig{
		Runtime: managerconfig.RuntimeConfig{
			RunnerImage:         r.RunnerImage,
			WindowsRunnerImage:  r.WindowsRunnerImage,
			DarwinRunnerImage:   r.DarwinRunnerImage,
			DarwinWorkspaceRoot: r.DarwinWorkspaceRoot,
			RCKubeImage:         r.RCKubeImage,
			EnvToolsImage:       r.EnvToolsImage,
			LXCFSDir:            r.LXCFSDir,
			PodLevelResources:   new(r.PodLevelResources),
		},
		GPU:   r.GPUResources.toConfig(),
		Needy: managerconfig.NeedyConfig{Image: r.NeedyImage},
		DataPlane: managerconfig.DataPlaneConfig{
			GatewaySPIFFEID:      r.DataPlaneGatewaySPIFFEID,
			SPIFFESocketDir:      r.DataPlaneSPIFFESocketDir,
			PodCertificateSigner: r.DataPlanePodCertificateSigner,
		},
	})

	return reconciledManagerConfig{
		ResolvedHomeConfig: cfg.ForWorkspace(workspace),
		docker:             r.Docker.withDefaults(),
		storageArchive:     r.StorageArchive,
	}
}

func (names GPUResourceNames) toConfig() managerconfig.GPUConfig {
	return managerconfig.GPUConfig{
		Mode:           managerconfig.GPUModeExtended,
		Resource:       string(names.Count),
		MemoryResource: string(names.Memory),
		CoresResource:  string(names.Cores),
	}
}

func gpuResourcesFromManagerConfig(cfg managerconfig.GPUConfig) GPUResourceNames {
	return GPUResourceNames{
		Count:  corev1.ResourceName(cfg.Resource),
		Memory: corev1.ResourceName(cfg.MemoryResource),
		Cores:  corev1.ResourceName(cfg.CoresResource),
	}
}

func dockerConfigFromManagerConfig(cfg managerconfig.DockerConfig) DockerConfig {
	out := DockerConfig{
		RuntimeClass:              cfg.RuntimeClass,
		AllowUnsafeDefaultRuntime: ptr.Deref(cfg.AllowUnsafeDefaultRuntime, false),
		Lazy:                      ptr.Deref(cfg.Lazy, false),
		DinDImage:                 cfg.DinDImage,
		StorageClass:              cfg.StorageClass,
		StorageVolumeMode:         cfg.StorageVolumeMode,
		RegistryMirror:            cfg.RegistryMirror,
		Tolerations:               slices.Clone(cfg.Tolerations),
	}

	if len(cfg.NodeSelector) > 0 {
		out.NodeSelector = labels.Set(maps.Clone(cfg.NodeSelector))
	}

	if cfg.DefaultStorage != nil {
		out.DefaultStorage = cfg.DefaultStorage.DeepCopy()
	}

	return out.withDefaults()
}

func podRuntimeConfigOutdated(pod *corev1.Pod, activeHash string) bool {
	if pod == nil || activeHash == "" {
		return false
	}

	recorded := pod.Annotations[workspaceRuntimeConfigHashAnnotation]

	return recorded != "" && recorded != activeHash
}
