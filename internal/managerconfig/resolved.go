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

package managerconfig

import (
	"cmp"
	"maps"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/version"
	"github.com/nekomeowww/rc/pkg/cfval"
)

// ResolvedConfig selects targets against one immutable snapshot.
type ResolvedConfig struct{ snapshot *Snapshot }

// Resolved binds all subsequent target evaluations to this snapshot.
func (s *Snapshot) Resolved() ResolvedConfig { return ResolvedConfig{snapshot: s} }

// ResolvedHomeConfig contains policy candidates before checking PVC constraints.
// Effective and Rollouts belong to this target and are read-only.
type ResolvedHomeConfig struct {
	// WorktreeInitializerImage runs the initializers of deferred Worktrees.
	// It is the manager runner even when the Workspace specifies a custom
	// image.
	WorktreeInitializerImage     string
	Effective                    ManagerConfig
	Rollouts                     ResolvedRollouts
	context                      EvalContext
	storage                      resolvedStorage
	runtimeClass                 cfval.Field[string]
	docker                       cfval.Field[bool]
	automountServiceAccountToken cfval.Field[bool]
	runner                       cfval.Field[string]
}

// HomeStorageClass returns the selected home storage class.
func (c *ResolvedHomeConfig) HomeStorageClass() cfval.Field[string] { return c.storage.class }

// HomeVolumeMode returns the requested mode before runtime capability checks.
func (c *ResolvedHomeConfig) HomeVolumeMode() cfval.Field[corev1.PersistentVolumeMode] {
	return c.storage.mode
}

// ResolveTolerations joins the selected defaults with the Workspace's own placement.
func (c *ResolvedHomeConfig) ResolveTolerations(explicit []corev1.Toleration) []corev1.Toleration {
	if c == nil || len(c.Rollouts.WorkspaceDefaults.Tolerations) == 0 {
		return cloneObjects(explicit)
	}

	return podspec.MergeTolerations(c.Rollouts.WorkspaceDefaults.Tolerations, explicit)
}

// DefaultWarmPool returns the pool selected by the matching Workspace defaults.
func (c *ResolvedHomeConfig) DefaultWarmPool() string {
	return ptr.Deref(c.Rollouts.WorkspaceDefaults.WarmPoolRef, LocalReferenceDefault{}).Name
}

// PodLevelResources reports whether Pod-level resource requests are enabled.
func (c *ResolvedHomeConfig) PodLevelResources() bool {
	return ptr.Deref(c.Effective.Runtime.PodLevelResources, false)
}

// HotMounts reports whether Linux Workspace Pods may receive the hot-mount
// bus, that is, whether rc-node serves its CSI driver on the nodes.
func (c *ResolvedHomeConfig) HotMounts() bool {
	return ptr.Deref(c.Effective.Runtime.HotMounts, false)
}

// RuntimeContext returns the same placement and target facts used for rollout matching.
func (c *ResolvedHomeConfig) RuntimeContext() EvalContext {
	ctx := c.context
	ctx.Labels = maps.Clone(ctx.Labels)
	ctx.Annotations = maps.Clone(ctx.Annotations)

	return ctx
}

// RuntimeClassName returns the class used for rollout targeting.
func (c *ResolvedHomeConfig) RuntimeClassName() cfval.Field[string] { return c.runtimeClass }

// DockerEnabled reports whether the target requests Docker.
func (c *ResolvedHomeConfig) DockerEnabled() cfval.Field[bool] { return c.docker }

// AutomountServiceAccountToken returns the resolved ServiceAccount token
// automount policy before applying runtime built-in defaults.
func (c *ResolvedHomeConfig) AutomountServiceAccountToken() cfval.Field[bool] {
	if c == nil {
		return cfval.Field[bool]{}
	}

	return c.automountServiceAccountToken
}

// RunnerImage returns the desired image before applying any revision pin.
func (c *ResolvedHomeConfig) RunnerImage() cfval.Field[string] { return c.runner }

// RCKubeImage returns the image to inject into new Pods.
func (c *ResolvedHomeConfig) RCKubeImage() cfval.Field[string] {
	return c.Rollouts.RCKubeImage.Or(cfval.Of(version.DefaultRCKubeImage(), cfval.SourceBuiltin))
}

// EnvToolsImage returns the build tools image for a Workspace.
func (c *ResolvedHomeConfig) EnvToolsImage() cfval.Field[string] {
	return c.Effective.Runtime.resolveEnvToolsImage()
}

func (r RuntimeConfig) resolveEnvToolsImage() cfval.Field[string] {
	return cfval.Default(r.EnvToolsImage).When(r.EnvToolsImage != "").
		Or(cfval.Of(version.DefaultEnvToolsImage(), cfval.SourceBuiltin))
}

// ResolveDRA applies the requested device class without changing the manager snapshot.
func (c GPUConfig) ResolveDRA(requested string) GPUDRAConfig {
	dra := ptr.Deref(c.DRA, GPUDRAConfig{})
	dra.DeviceClassName = cmp.Or(strings.TrimSpace(requested), strings.TrimSpace(dra.DeviceClassName))
	dra.DriverType = cmp.Or(dra.DriverType, DRADriverTypeHostDevice)

	return dra
}

func targetContext(meta metav1.ObjectMeta) EvalContext {
	return EvalContext{
		Namespace:   meta.Namespace,
		Name:        meta.Name,
		UID:         string(meta.UID),
		Labels:      maps.Clone(meta.Labels),
		Annotations: maps.Clone(meta.Annotations),
	}
}

type homeTarget struct {
	ctx                          EvalContext
	runtimeClass                 *string
	docker                       *workspacesv1alpha1.WorkspaceDockerSpec
	storage                      *workspacesv1alpha1.PersistentStorageSpec
	automountServiceAccountToken *bool
	image                        string
	os                           corev1.OSName
	hyperVVM                     bool
}

// ForWorkspace resolves defaults and rollouts for a loaded Workspace.
func (c ResolvedConfig) ForWorkspace(ws *workspacesv1alpha1.Workspace) *ResolvedHomeConfig {
	ctx := targetContext(ws.ObjectMeta)
	ctx.HasGPU = ws.Spec.GPU != nil && ws.Spec.GPU.Count > 0
	ctx.HasResourceClaims = len(ws.Spec.ResourceClaims) > 0

	target := projectWorkspace(&ws.Spec)
	target.ctx = ctx
	target.hyperVVM = podspec.IsHyperVVMPlacement(ws.Spec.OS, ws.Spec.NodeSelector, ws.Spec.Tolerations)

	return c.resolveHome(target)
}

// ForWarmPool resolves the same policies against the pool's own metadata.
func (c ResolvedConfig) ForWarmPool(pool *workspacesv1alpha1.WorkspaceWarmPool) *ResolvedHomeConfig {
	target := projectWorkspacePool(&pool.Spec)
	target.ctx = targetContext(pool.ObjectMeta)
	target.os = corev1.Linux

	return c.resolveHome(target)
}

// ResolveRunnerImage selects an OS-specific default. A missing platform image must
// stay unset even when a Linux runner is available.
func (r RuntimeConfig) ResolveRunnerImage(os corev1.OSName, linux cfval.Field[string]) cfval.Field[string] {
	return cfval.By[corev1.OSName, string]{
		corev1.Windows: cfval.Default(r.WindowsRunnerImage).When(r.WindowsRunnerImage != ""),
		"darwin":       cfval.Default(r.DarwinRunnerImage).When(r.DarwinRunnerImage != ""),
	}.GetOr(os, linux)
}

// ForEnvironment resolves storage and images against the Environment's own metadata.
func (c ResolvedConfig) ForEnvironment(env *workspacesv1alpha1.WorkspaceEnvironment) ResolvedEnvironmentConfig {
	cfg := c.snapshot.Config
	ctx := targetContext(env.ObjectMeta)
	ctx.OS = env.Spec.OS
	defaults, _ := cfg.Defaults.ResolveEnv(ctx)
	explicit := cfval.Explicit(env.Spec.Image).When(env.Spec.Image != "")
	runtime := cfg.Runtime
	kube := cfval.Default(runtime.RCKubeImage).When(runtime.RCKubeImage != "")
	linux := cfval.Default(runtime.RunnerImage).When(runtime.RunnerImage != "")
	storage := ptr.Deref(defaults.Storage, StorageDefaults{})

	return ResolvedEnvironmentConfig{
		runner:  explicit.Or(runtime.ResolveRunnerImage(env.Spec.OS, linux)),
		editor:  explicit.Or(cfval.Observed(env.Status.CurrentImage).When(env.Status.CurrentImage != "")),
		kube:    kube.Or(cfval.Of(version.DefaultRCKubeImage(), cfval.SourceBuiltin)),
		tools:   runtime.resolveEnvToolsImage(),
		storage: resolveStorage(&env.Spec.Storage, storage, cfval.Default(storage.VolumeMode).When(storage.VolumeMode != "")),
	}
}

func (t homeTarget) placement(defaults WorkspaceDefaults, dockerClass string) (cfval.Field[string], cfval.Field[bool]) {
	// Runtime and Docker defaults are Linux-specific. Other platforms can
	// still request an explicit class or receive a Docker validation error.
	linux := t.os == "" || t.os == corev1.Linux

	var explicit cfval.Field[bool]
	if t.docker != nil {
		explicit = cfval.Explicit(t.docker.Enabled)
	}

	enabled := cfval.Coalesce(
		explicit,
		cfval.FromPtr(ptr.Deref(defaults.Docker, DockerDefaults{}).Enabled, cfval.SourceDefault).When(linux),
		cfval.Of(DefaultDockerEnabled, cfval.SourceBuiltin),
	)
	requested := strings.TrimSpace(ptr.Deref(t.runtimeClass, ""))
	dockerClass = strings.TrimSpace(dockerClass)
	fallback := strings.TrimSpace(defaults.RuntimeClassName)
	class := cfval.Coalesce(
		cfval.Explicit(requested).When(requested != ""),
		cfval.Default(dockerClass).When(linux && enabled.ToValue() && dockerClass != ""),
		cfval.Default(fallback).When(linux && fallback != ""),
	)

	return class, enabled
}

func (c ResolvedConfig) resolveHome(target homeTarget) *ResolvedHomeConfig {
	cfg := c.snapshot.Config
	// Defaults see base placement. Rollouts see placement after conditional defaults.
	target.ctx.OS = cmp.Or(target.os, corev1.Linux)
	base, _ := target.placement(cfg.Defaults.Workspace, cfg.Docker.RuntimeClass)
	target.ctx.RuntimeClass = base.ToValue()
	defaults, rules := cfg.Defaults.ResolveWorkspace(target.ctx)
	class, docker := target.placement(defaults, cfg.Docker.RuntimeClass)
	target.ctx.RuntimeClass = class.ToValue()
	effective, rollouts := cfg.ResolveForWorkspaceWithDefaults(target.ctx, defaults, rules)

	runner := cfg.Runtime.ResolveRunnerImage(target.os, rollouts.RunnerImage)

	// Cluster defaults for ServiceAccount token automount apply to Linux and
	// native Windows targets. Darwin and Hyper-V VM runtimes do not support
	// Kubernetes ServiceAccount token mounting by default, so cluster defaults
	// are ignored there while explicit Workspace specs still win.
	supportsDefaultAutomount := target.os != podspec.Darwin && !target.hyperVVM &&
		!podspec.IsHyperVVMPlacement(target.os, nil, defaults.Tolerations)
	automountSAToken := cfval.Coalesce(
		cfval.FromPtr(target.automountServiceAccountToken, cfval.SourceExplicit),
		cfval.FromPtr(defaults.AutomountServiceAccountToken, cfval.SourceDefault).When(supportsDefaultAutomount),
	)

	return &ResolvedHomeConfig{
		Effective:                    effective,
		WorktreeInitializerImage:     effective.Runtime.RunnerImage,
		context:                      target.ctx,
		Rollouts:                     rollouts,
		runtimeClass:                 class,
		docker:                       docker,
		automountServiceAccountToken: automountSAToken,
		storage:                      resolveStorage(target.storage, ptr.Deref(defaults.Storage, StorageDefaults{}), rollouts.HomeVolumeMode),
		runner:                       cfval.Explicit(target.image).When(target.image != "").Or(runner),
	}
}

type resolvedStorage struct {
	class cfval.Field[string]
	mode  cfval.Field[corev1.PersistentVolumeMode]
}

func resolveStorage(spec *workspacesv1alpha1.PersistentStorageSpec, defaults StorageDefaults, policy cfval.Field[string]) resolvedStorage {
	requested := ptr.Deref(spec, workspacesv1alpha1.PersistentStorageSpec{})
	class := defaults.StorageClassName

	return resolvedStorage{
		class: cfval.Coalesce(
			cfval.Explicit(requested.StorageClassName).When(requested.StorageClassName != ""),
			cfval.Default(class).When(class != ""),
		),
		mode: cfval.Coalesce(
			cfval.FromPtr(requested.VolumeMode, cfval.SourceExplicit),
			policy.Map(cfval.As[corev1.PersistentVolumeMode]),
			cfval.Of(DefaultHomeVolumeMode, cfval.SourceBuiltin),
		),
	}
}

// ResolvedEnvironmentConfig captures defaults for one Environment revision.
type ResolvedEnvironmentConfig struct {
	runner  cfval.Field[string]
	editor  cfval.Field[string]
	kube    cfval.Field[string]
	tools   cfval.Field[string]
	storage resolvedStorage
}

// RunnerImage returns the base image for new revisions.
func (c ResolvedEnvironmentConfig) RunnerImage() cfval.Field[string] { return c.runner }

// EditorImage honors the recorded current revision when no image is explicit.
func (c ResolvedEnvironmentConfig) EditorImage() cfval.Field[string] { return c.editor }

// RCKubeImage returns the rc-kube injection image.
func (c ResolvedEnvironmentConfig) RCKubeImage() cfval.Field[string] { return c.kube }

// EnvToolsImage returns the build tools image.
func (c ResolvedEnvironmentConfig) EnvToolsImage() cfval.Field[string] { return c.tools }

// VolumeMode returns the requested storage mode before clone constraints.
func (c ResolvedEnvironmentConfig) VolumeMode() cfval.Field[corev1.PersistentVolumeMode] {
	return c.storage.mode
}

// StorageClass returns the selected Environment volume class.
func (c ResolvedEnvironmentConfig) StorageClass() cfval.Field[string] { return c.storage.class }
