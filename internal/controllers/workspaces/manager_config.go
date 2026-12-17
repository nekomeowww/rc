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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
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

type reconciledManagerConfigKey struct{}

// reconciledManagerConfig is a single point-in-time view of cluster-level
// manager configuration pinned at the start of a Reconcile pass so a concurrent
// ConfigMap reload cannot cause torn reads between Pod spec construction and
// runtime-config-hash stamping.
type reconciledManagerConfig struct {
	runtimeConfigHash             string
	rolloutDecisions              map[string]string
	homeVolumeMode                corev1.PersistentVolumeMode
	defaultHomeStorageClass       string
	runnerImage                   string
	windowsRunnerImage            string
	darwinRunnerImage             string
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
	storageArchive                StorageArchiveConfig
}

func (r *WorkspaceReconciler) withReconciledManagerConfig(ctx context.Context, workspace *workspacesv1alpha1.Workspace) context.Context {
	return context.WithValue(ctx, reconciledManagerConfigKey{}, r.resolveManagerConfig(ctx, workspace))
}

func (r *WorkspaceReconciler) managerConfig(ctx context.Context) reconciledManagerConfig {
	if pinned, ok := ctx.Value(reconciledManagerConfigKey{}).(reconciledManagerConfig); ok {
		return pinned
	}

	return r.resolveManagerConfig(ctx, nil)
}

func (r *WorkspaceReconciler) resolveManagerConfig(ctx context.Context, workspace *workspacesv1alpha1.Workspace) reconciledManagerConfig {
	var evalCtxFn func(DockerConfig, string) managerconfig.EvalContext
	if workspace != nil {
		evalCtxFn = func(dockerCfg DockerConfig, defaultRuntimeClass string) managerconfig.EvalContext {
			return rolloutEvalContext(workspace, dockerCfg, defaultRuntimeClass)
		}
	}

	return resolveManagerConfigForTarget(
		ctx,
		r.Config,
		evalCtxFn,
		r.RolloutMetrics,
		r.StorageArchive,
		r.staticManagerConfig,
	)
}

func resolveManagerConfigForTarget(
	ctx context.Context,
	store *managerconfig.Store,
	evalCtxFn func(dockerCfg DockerConfig, defaultRuntimeClass string) managerconfig.EvalContext,
	rolloutMetrics *managerconfig.RolloutMetrics,
	archiveSecrets StorageArchiveConfig,
	fallback func() reconciledManagerConfig,
) reconciledManagerConfig {
	if store == nil {
		return fallback()
	}

	snap := store.Current()
	if snap == nil {
		return fallback()
	}

	cfg := snap.Config
	runtimeHash := snap.RuntimeConfigHash

	var (
		homeVolumeMode   corev1.PersistentVolumeMode
		rolloutDecisions map[string]string
		wsDefaults       = cfg.Defaults.Workspace
	)

	if evalCtxFn != nil {
		baseEvalCtx := evalCtxFn(dockerConfigFromManagerConfig(cfg.Docker, cfg.Defaults.Workspace), cfg.Defaults.Workspace.RuntimeClassName)
		resolvedDefaults, matchedDefaultRules := cfg.Defaults.ResolveWorkspace(baseEvalCtx)
		evalCtx := evalCtxFn(dockerConfigFromManagerConfig(cfg.Docker, resolvedDefaults), resolvedDefaults.RuntimeClassName)
		effective, decisions := cfg.ResolveForWorkspaceWithDefaults(evalCtx, resolvedDefaults, matchedDefaultRules)
		cfg = effective
		runtimeHash = effective.RuntimeConfigHash()
		rolloutDecisions = decisions.ActiveDecisions
		wsDefaults = decisions.WorkspaceDefaults

		if decisions.HomeVolumeMode.Value != "" {
			homeVolumeMode = corev1.PersistentVolumeMode(decisions.HomeVolumeMode.Value)
		}

		decisions.RecordMetrics(ctx, rolloutMetrics)
	} else if wsDefaults.Storage != nil && wsDefaults.Storage.VolumeMode != "" {
		homeVolumeMode = corev1.PersistentVolumeMode(wsDefaults.Storage.VolumeMode)
	}

	defaultHomeStorageClass := ""
	if wsDefaults.Storage != nil {
		defaultHomeStorageClass = wsDefaults.Storage.StorageClassName
	}

	defaultWarmPool := ""
	if wsDefaults.WarmPoolRef != nil {
		defaultWarmPool = wsDefaults.WarmPoolRef.Name
	}

	return reconciledManagerConfig{
		runtimeConfigHash:             runtimeHash,
		rolloutDecisions:              rolloutDecisions,
		homeVolumeMode:                homeVolumeMode,
		defaultHomeStorageClass:       defaultHomeStorageClass,
		runnerImage:                   cfg.Runtime.RunnerImage,
		windowsRunnerImage:            cfg.Runtime.WindowsRunnerImage,
		darwinRunnerImage:             cfg.Runtime.DarwinRunnerImage,
		darwinWorkspaceRoot:           cfg.Runtime.DarwinWorkspaceRoot,
		lxcfsDir:                      cfg.Runtime.LXCFSDir,
		podLevelResources:             cfg.Runtime.PodLevelResources != nil && *cfg.Runtime.PodLevelResources,
		defaultWarmPool:               defaultWarmPool,
		defaultRuntimeClassName:       wsDefaults.RuntimeClassName,
		rcKubeImage:                   cfg.Runtime.RCKubeImage,
		envToolsImage:                 cfg.Runtime.EnvToolsImage,
		needyImage:                    cfg.Needy.Image,
		gpuResources:                  gpuResourcesFromManagerConfig(cfg.GPU),
		gpuMode:                       cfg.GPU.Mode,
		gpuDRA:                        cfg.GPU.DRA,
		dataPlaneGatewaySPIFFEID:      cfg.DataPlane.GatewaySPIFFEID,
		dataPlaneSPIFFESocketDir:      cfg.DataPlane.SPIFFESocketDir,
		dataPlanePodCertificateSigner: cfg.DataPlane.PodCertificateSigner,
		docker:                        dockerConfigFromManagerConfig(cfg.Docker, wsDefaults),
		storageArchive:                storageArchiveConfigFromManagerConfig(cfg.StorageArchive, archiveSecrets),
	}
}

func rolloutEvalContext(workspace *workspacesv1alpha1.Workspace, dockerCfg DockerConfig, defaultRuntimeClass string) managerconfig.EvalContext {
	evalCtx := buildRolloutEvalContext(
		workspace.ObjectMeta,
		workspace.Spec.RuntimeClassName,
		workspaceDockerEnabled(workspace, dockerCfg),
		dockerCfg,
		defaultRuntimeClass,
	)
	evalCtx.HasGPU = workspace.Spec.GPU != nil && workspace.Spec.GPU.Count > 0
	evalCtx.HasResourceClaims = len(workspace.Spec.ResourceClaims) > 0

	return evalCtx
}

func warmPoolRolloutEvalContext(pool *workspacesv1alpha1.WorkspaceWarmPool, dockerCfg DockerConfig, defaultRuntimeClass string) managerconfig.EvalContext {
	return buildRolloutEvalContext(
		pool.ObjectMeta,
		pool.Spec.RuntimeClassName,
		warmPoolDockerEnabled(pool, dockerCfg),
		dockerCfg,
		defaultRuntimeClass,
	)
}

func buildRolloutEvalContext(
	meta metav1.ObjectMeta,
	explicitRuntimeClass *string,
	dockerEnabled bool,
	dockerCfg DockerConfig,
	defaultRuntimeClass string,
) managerconfig.EvalContext {
	runtimeClass := effectiveRuntimeClassName(
		explicitRuntimeClass,
		defaultRuntimeClass,
		dockerCfg.RuntimeClass,
		dockerEnabled,
	)

	return managerconfig.EvalContext{
		Namespace:    meta.Namespace,
		Name:         meta.Name,
		UID:          string(meta.UID),
		RuntimeClass: runtimeClass,
		Labels:       meta.Labels,
		Annotations:  meta.Annotations,
	}
}

func resolveHomeVolumeMode(storage *workspacesv1alpha1.PersistentStorageSpec, fallback corev1.PersistentVolumeMode) corev1.PersistentVolumeMode {
	if storage != nil && storage.VolumeMode != nil {
		return *storage.VolumeMode
	}

	if fallback != "" {
		return fallback
	}

	return corev1.PersistentVolumeFilesystem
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

func (r *WorkspaceReconciler) staticManagerConfig() reconciledManagerConfig {
	return reconciledManagerConfig{
		runnerImage:                   r.RunnerImage,
		windowsRunnerImage:            r.WindowsRunnerImage,
		darwinRunnerImage:             r.DarwinRunnerImage,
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

// WithManagerConfig overlays non-secret storage archive settings from cfg while
// preserving env-only secret fields from c.
func (c StorageArchiveConfig) WithManagerConfig(cfg managerconfig.StorageArchiveConfig) StorageArchiveConfig {
	return storageArchiveConfigFromManagerConfig(cfg, c)
}

func storageArchiveConfigFromManagerConfig(cfg managerconfig.StorageArchiveConfig, secrets StorageArchiveConfig) StorageArchiveConfig {
	out := StorageArchiveConfig{
		ClusterName:           cfg.ClusterName,
		DefaultBucket:         cfg.Bucket,
		DefaultRegion:         cfg.Region,
		Endpoint:              cfg.Endpoint,
		AccessRoleARN:         cfg.AccessRoleARN,
		KopiaImage:            cfg.KopiaImage,
		BlockArchiveImage:     cfg.BlockArchiveImage,
		HoldImage:             cfg.HoldImage,
		Format:                cfg.Format,
		StaticAccessKeyID:     secrets.StaticAccessKeyID,
		StaticSecretAccessKey: secrets.StaticSecretAccessKey,
		RepoPasswordSecret:    secrets.RepoPasswordSecret,
	}

	if cfg.DisableTLS != nil {
		out.DisableTLS = *cfg.DisableTLS
	}

	if cfg.AfterSuspended != nil {
		out.DefaultAfterSuspended = cfg.AfterSuspended.Duration
	}

	if cfg.SessionDuration != nil {
		out.SessionDuration = cfg.SessionDuration.Duration
	}

	if cfg.RestoreParallel != nil {
		out.RestoreParallel = *cfg.RestoreParallel
	}

	if cfg.RestoreMode != "" {
		out.RestoreMode = cfg.RestoreMode
	}

	if cfg.KopiaResources != nil {
		out.KopiaCPURequest = cfg.KopiaResources.CPURequest
		out.KopiaMemoryRequest = cfg.KopiaResources.MemoryRequest
		out.KopiaCPULimit = cfg.KopiaResources.CPULimit
		out.KopiaMemoryLimit = cfg.KopiaResources.MemoryLimit
	}

	if cfg.Kopia != nil {
		if cfg.Kopia.Image != "" {
			out.KopiaImage = cfg.Kopia.Image
		}

		if cfg.Kopia.Resources != nil {
			out.KopiaResources = cfg.Kopia.Resources.DeepCopy()
		}

		if cfg.Kopia.ContentCacheMB != nil {
			out.KopiaContentCacheMB = *cfg.Kopia.ContentCacheMB
		}

		if cfg.Kopia.MetadataCacheMB != nil {
			out.KopiaMetadataCacheMB = *cfg.Kopia.MetadataCacheMB
		}

		if cfg.Kopia.TmpfsSize != nil {
			out.KopiaTmpfsSize = cfg.Kopia.TmpfsSize
		}

		if len(cfg.Kopia.ExtraArgs) > 0 {
			out.KopiaExtraArgs = cfg.Kopia.ExtraArgs
		}

		if len(cfg.Kopia.ExtraEnvs) > 0 {
			out.KopiaExtraEnvs = cfg.Kopia.ExtraEnvs
		}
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
