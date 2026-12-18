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
	"encoding/json"
	"maps"
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/storagearchive"
)

const (
	// workspaceRuntimeConfigHashAnnotation records the manager runtime-config
	// hash active when a Workspace Pod was created. When hot reload changes the
	// hash, running Workspaces are marked Outdated without evicting their Pods.
	workspaceRuntimeConfigHashAnnotation = "workspaces.rc.ayaka.io/runtime-config-hash"
	// WorkspaceRolloutsAnnotation records non-default progressive rollout
	// decisions active when a Workspace Pod was created for A/B attribution.
	WorkspaceRolloutsAnnotation = "workspaces.rc.ayaka.io/rollouts"
)

// ReconciledManagerConfig is a single point-in-time view of cluster-level
// manager configuration pinned at the start of a Reconcile pass so a concurrent
// ConfigMap reload cannot cause torn reads between Pod spec construction and
// runtime-config-hash stamping.
type ReconciledManagerConfig struct {
	*managerconfig.ResolvedHomeConfig

	RuntimeConfigHash string
	Docker            DockerConfig
	StorageArchive    storagearchive.Config
}

func ReconcileHomeConfig(target *managerconfig.ResolvedHomeConfig, archiveSecrets storagearchive.Config) ReconciledManagerConfig {
	cfg := target.Effective

	return ReconciledManagerConfig{
		ResolvedHomeConfig: target,
		RuntimeConfigHash:  cfg.RuntimeConfigHash(),
		Docker:             dockerConfigFromManagerConfig(cfg.Docker),
		StorageArchive:     archiveSecrets.WithManagerConfig(cfg.StorageArchive),
	}
}

func (cfg ReconciledManagerConfig) AnnotateRollouts(annotations map[string]string) {
	if cfg.ResolvedHomeConfig == nil || len(cfg.Rollouts.ActiveDecisions) == 0 {
		return
	}

	encoded, err := json.Marshal(cfg.Rollouts.ActiveDecisions)
	if err == nil {
		annotations[WorkspaceRolloutsAnnotation] = string(encoded)
	}
}

// Static reconcilers use the same target resolution as a live store.
func (d DockerConfig) StaticConfig(cfg managerconfig.ManagerConfig) managerconfig.ResolvedConfig {
	cfg.Docker.RuntimeClass = d.RuntimeClass
	cfg.Defaults.Workspace.Docker = &managerconfig.DockerDefaults{Enabled: &d.DefaultEnabled}

	return (&managerconfig.Snapshot{Config: cfg}).Resolved()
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

	return out.WithDefaults()
}

func PodRuntimeConfigOutdated(pod *corev1.Pod, activeHash string) bool {
	if pod == nil || activeHash == "" {
		return false
	}

	recorded := pod.Annotations[workspaceRuntimeConfigHashAnnotation]

	return recorded != "" && recorded != activeHash
}
