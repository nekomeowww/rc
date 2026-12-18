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

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/pkg/configvalue"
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
	runtimeConfigHash             string
	rolloutDecisions              map[string]string
	homeVolumeMode                configvalue.Decision[corev1.PersistentVolumeMode]
	defaultHomeStorageClass       string
	runnerImage                   string
	desiredImage                  string
	darwinWorkspaceRoot           string
	lxcfsDir                      string
	podLevelResources             bool
	defaultWarmPool               string
	defaultRuntimeClassName       string
	rcKubeImage                   string
	envToolsImage                 string
	needyImage                    string
	gpuResources                  GPUResourceNames
	gpuMode                       managerconfig.GPUMode
	gpuDRA                        *managerconfig.GPUDRAConfig
	dataPlaneGatewaySPIFFEID      string
	dataPlaneSPIFFESocketDir      string
	dataPlanePodCertificateSigner string
	docker                        DockerConfig
	storageArchive                storagearchive.Config
}

func (r *WorkspaceReconciler) effectiveManagerConfig(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
) reconciledManagerConfig {
	if resolved != nil && resolved.mgrCfgPinned {
		return resolved.mgrCfg
	}

	return r.resolveManagerConfig(ctx, workspace)
}

func (r *WorkspaceReconciler) resolveManagerConfig(ctx context.Context, workspace *workspacesv1alpha1.Workspace) reconciledManagerConfig {
	var snap *managerconfig.Snapshot
	if r.Config != nil {
		snap = r.Config.Current()
	}
	if snap == nil || workspace == nil {
		return r.staticManagerConfig(workspace)
	}

	target := snap.Resolved().ForWorkspace(workspace)
	target.Rollouts.RecordMetrics(ctx, r.RolloutMetrics)

	return reconcileHomeConfig(target.ResolvedHomeConfig, r.StorageArchive)
}

func reconcileHomeConfig(target managerconfig.ResolvedHomeConfig, archiveSecrets storagearchive.Config) reconciledManagerConfig {
	cfg := target.Effective
	wsDefaults := target.Rollouts.WorkspaceDefaults
	defaultWarmPool := ""
	if wsDefaults.WarmPoolRef != nil {
		defaultWarmPool = wsDefaults.WarmPoolRef.Name
	}

	return reconciledManagerConfig{
		runtimeConfigHash:             cfg.RuntimeConfigHash(),
		rolloutDecisions:              target.Rollouts.ActiveDecisions,
		homeVolumeMode:                target.HomeVolumeMode(),
		defaultHomeStorageClass:       target.HomeStorageClass().ToValue(),
		runnerImage:                   cfg.Runtime.RunnerImage,
		desiredImage:                  target.RunnerImage().ToValue(),
		darwinWorkspaceRoot:           cfg.Runtime.DarwinWorkspaceRoot,
		lxcfsDir:                      cfg.Runtime.LXCFSDir,
		podLevelResources:             cfg.Runtime.PodLevelResources != nil && *cfg.Runtime.PodLevelResources,
		defaultWarmPool:               defaultWarmPool,
		defaultRuntimeClassName:       wsDefaults.RuntimeClassName,
		rcKubeImage:                   target.RCKubeImage().ToValue(),
		envToolsImage:                 cfg.Runtime.EnvToolsImage,
		needyImage:                    cfg.Needy.Image,
		gpuResources:                  gpuResourcesFromManagerConfig(cfg.GPU),
		gpuMode:                       cfg.GPU.Mode,
		gpuDRA:                        cfg.GPU.DRA,
		dataPlaneGatewaySPIFFEID:      cfg.DataPlane.GatewaySPIFFEID,
		dataPlaneSPIFFESocketDir:      cfg.DataPlane.SPIFFESocketDir,
		dataPlanePodCertificateSigner: cfg.DataPlane.PodCertificateSigner,
		docker:                        dockerConfigFromManagerConfig(cfg.Docker, wsDefaults),
		storageArchive:                archiveSecrets.WithManagerConfig(cfg.StorageArchive),
	}
}

func requestedHomeMode(storage *workspacesv1alpha1.PersistentStorageSpec, cfg reconciledManagerConfig) configvalue.Decision[corev1.PersistentVolumeMode] {
	if cfg.homeVolumeMode.IsSet() {
		return cfg.homeVolumeMode
	}

	// Static reconcilers have no snapshot to bind to the target.
	if storage != nil && storage.VolumeMode != nil {
		return configvalue.FromPtr(storage.VolumeMode, configvalue.SourceExplicit)
	}

	return configvalue.Of(corev1.PersistentVolumeFilesystem, configvalue.SourceBuiltin)
}

func marshalRolloutDecisions(decisions map[string]string) string {
	if len(decisions) == 0 {
		return ""
	}

	encoded, err := json.Marshal(decisions)
	if err != nil {
		return ""
	}

	return string(encoded)
}

func (r *WorkspaceReconciler) staticManagerConfig(workspace *workspacesv1alpha1.Workspace) reconciledManagerConfig {
	if workspace == nil {
		workspace = new(workspacesv1alpha1.Workspace)
	}

	snapshot := managerconfig.Snapshot{Config: managerconfig.ManagerConfig{
		Runtime: managerconfig.RuntimeConfig{
			RunnerImage:        r.RunnerImage,
			WindowsRunnerImage: r.WindowsRunnerImage,
			DarwinRunnerImage:  r.DarwinRunnerImage,
		},
	}}
	target := snapshot.Resolved().ForWorkspace(workspace)

	return reconciledManagerConfig{
		runnerImage:                   r.RunnerImage,
		desiredImage:                  target.RunnerImage().ToValue(),
		homeVolumeMode:                target.HomeVolumeMode(),
		darwinWorkspaceRoot:           r.DarwinWorkspaceRoot,
		lxcfsDir:                      r.LXCFSDir,
		podLevelResources:             r.PodLevelResources,
		rcKubeImage:                   r.RCKubeImage,
		envToolsImage:                 r.EnvToolsImage,
		needyImage:                    r.NeedyImage,
		gpuResources:                  r.GPUResources,
		dataPlaneGatewaySPIFFEID:      r.DataPlaneGatewaySPIFFEID,
		dataPlaneSPIFFESocketDir:      r.DataPlaneSPIFFESocketDir,
		dataPlanePodCertificateSigner: r.DataPlanePodCertificateSigner,
		docker:                        r.Docker,
		storageArchive:                r.StorageArchive,
	}
}

func gpuResourcesFromManagerConfig(cfg managerconfig.GPUConfig) GPUResourceNames {
	return GPUResourceNames{
		Count:  corev1.ResourceName(cfg.Resource),
		Memory: corev1.ResourceName(cfg.MemoryResource),
		Cores:  corev1.ResourceName(cfg.CoresResource),
	}
}

func dockerConfigFromManagerConfig(cfg managerconfig.DockerConfig, wsDefaults managerconfig.WorkspaceDefaults) DockerConfig {
	out := DockerConfig{
		RuntimeClass:      cfg.RuntimeClass,
		DinDImage:         cfg.DinDImage,
		StorageClass:      cfg.StorageClass,
		StorageVolumeMode: cfg.StorageVolumeMode,
		RegistryMirror:    cfg.RegistryMirror,
		Tolerations:       slices.Clone(cfg.Tolerations),
	}

	if wsDefaults.Docker != nil && wsDefaults.Docker.Enabled != nil {
		out.DefaultEnabled = *wsDefaults.Docker.Enabled
	}

	if cfg.AllowUnsafeDefaultRuntime != nil {
		out.AllowUnsafeDefaultRuntime = *cfg.AllowUnsafeDefaultRuntime
	}

	if cfg.Lazy != nil {
		out.Lazy = *cfg.Lazy
	}

	if len(cfg.NodeSelector) > 0 {
		out.NodeSelector = labels.Set(maps.Clone(cfg.NodeSelector))
	}

	if cfg.DefaultStorage != nil {
		out.DefaultStorage = cfg.DefaultStorage.DeepCopy()
	}

	return out
}

func podRuntimeConfigOutdated(pod *corev1.Pod, activeHash string) bool {
	if pod == nil || activeHash == "" {
		return false
	}

	recorded := pod.Annotations[workspaceRuntimeConfigHashAnnotation]

	return recorded != "" && recorded != activeHash
}
