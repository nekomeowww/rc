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

	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	"github.com/nekomeowww/rc/internal/managerconfig"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
)

const (
	// WorkspaceRolloutsAnnotation records non-default progressive rollout
	// decisions active when a Workspace Pod was created for A/B attribution.
	WorkspaceRolloutsAnnotation = metadata.AnnotationWorkspaceRollouts
)

// ReconciledManagerConfig is a single point-in-time view of cluster-level
// manager configuration pinned at the start of a Reconcile pass so a concurrent
// ConfigMap reload cannot cause torn reads during Pod spec construction.
type ReconciledManagerConfig struct {
	*managerconfig.ResolvedHomeConfig

	Docker         DockerConfig
	StorageArchive archiveobj.Config
}

func ReconcileHomeConfig(target *managerconfig.ResolvedHomeConfig, archiveSecrets archiveobj.Config) ReconciledManagerConfig {
	cfg := target.Effective

	return ReconciledManagerConfig{
		ResolvedHomeConfig: target,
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
	}

	if cfg.DefaultStorage != nil {
		out.DefaultStorage = cfg.DefaultStorage.DeepCopy()
	}

	return out.WithDefaults()
}
