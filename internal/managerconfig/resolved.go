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
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/configvalue"
)

// ResolvedConfig selects targets against one immutable snapshot.
type ResolvedConfig struct{ snapshot *Snapshot }

// Resolved binds all subsequent target evaluations to this snapshot.
func (s *Snapshot) Resolved() ResolvedConfig { return ResolvedConfig{snapshot: s} }

// ResolvedHomeConfig contains policy candidates before checking PVC constraints.
// Effective and Rollouts belong to this target and are read-only.
type ResolvedHomeConfig struct {
	Effective    ManagerConfig
	Rollouts     ResolvedRollouts
	storageClass configvalue.Decision[string]
	mode         configvalue.Decision[corev1.PersistentVolumeMode]
	runtimeClass configvalue.Decision[string]
	docker       configvalue.Decision[bool]
	runner       configvalue.Decision[string]
}

// ResolvedWorkspaceConfig holds decisions for one Workspace.
type ResolvedWorkspaceConfig struct{ *ResolvedHomeConfig }

// ResolvedWarmPoolConfig holds decisions for one WorkspaceWarmPool.
type ResolvedWarmPoolConfig struct{ *ResolvedHomeConfig }

// HomeStorageClass returns the selected home storage class.
func (c *ResolvedHomeConfig) HomeStorageClass() configvalue.Decision[string] { return c.storageClass }

// HomeVolumeMode returns the requested mode before runtime capability checks.
func (c *ResolvedHomeConfig) HomeVolumeMode() configvalue.Decision[corev1.PersistentVolumeMode] {
	return c.mode
}

// RuntimeClassName returns the class used for rollout targeting.
func (c *ResolvedHomeConfig) RuntimeClassName() configvalue.Decision[string] { return c.runtimeClass }

// DockerEnabled reports whether the target requests Docker.
func (c *ResolvedHomeConfig) DockerEnabled() configvalue.Decision[bool] { return c.docker }

// RunnerImage returns the desired image before applying any revision pin.
func (c *ResolvedHomeConfig) RunnerImage() configvalue.Decision[string] { return c.runner }

// RCKubeImage returns the image to inject into new Pods.
func (c *ResolvedHomeConfig) RCKubeImage() configvalue.Decision[string] {
	return c.Rollouts.RCKubeImage
}

func targetContext(meta metav1.ObjectMeta) EvalContext {
	return EvalContext{
		Namespace:   meta.Namespace,
		Name:        meta.Name,
		UID:         string(meta.UID),
		Labels:      meta.Labels,
		Annotations: meta.Annotations,
	}
}

type homeTarget struct {
	ctx          EvalContext
	runtimeClass *string
	docker       *workspacesv1alpha1.WorkspaceDockerSpec
	storage      *workspacesv1alpha1.PersistentStorageSpec
	image        string
	os           corev1.OSName
}

// ForWorkspace resolves defaults and rollouts for a loaded Workspace.
func (c ResolvedConfig) ForWorkspace(ws *workspacesv1alpha1.Workspace) ResolvedWorkspaceConfig {
	ctx := targetContext(ws.ObjectMeta)
	ctx.HasGPU = ws.Spec.GPU != nil && ws.Spec.GPU.Count > 0
	ctx.HasResourceClaims = len(ws.Spec.ResourceClaims) > 0

	return ResolvedWorkspaceConfig{c.resolveHome(homeTarget{
		ctx:          ctx,
		runtimeClass: ws.Spec.RuntimeClassName,
		docker:       ws.Spec.Docker,
		storage:      ws.Spec.Storage,
		image:        ws.Spec.Image,
		os:           ws.Spec.OS,
	})}
}

// ForWarmPool resolves the same policies against the pool's own metadata.
func (c ResolvedConfig) ForWarmPool(pool *workspacesv1alpha1.WorkspaceWarmPool) ResolvedWarmPoolConfig {
	return ResolvedWarmPoolConfig{c.resolveHome(homeTarget{
		ctx:          targetContext(pool.ObjectMeta),
		runtimeClass: pool.Spec.RuntimeClassName,
		docker:       pool.Spec.Docker,
		storage:      &pool.Spec.Storage,
		image:        pool.Spec.Image,
		os:           corev1.Linux,
	})}
}

// ForEnvironment resolves storage and images against the Environment's own metadata.
func (c ResolvedConfig) ForEnvironment(env *workspacesv1alpha1.WorkspaceEnvironment) ResolvedEnvironmentConfig {
	cfg := c.snapshot.Config
	defaults, _ := cfg.Defaults.ResolveEnv(targetContext(env.ObjectMeta))
	class, mode := resolveStorage(&env.Spec.Storage, defaults.Storage, configvalue.Decision[string]{})
	image := cfg.Runtime.RunnerImage
	if env.Spec.OS == corev1.Windows {
		image = cfg.Runtime.WindowsRunnerImage
	}

	explicit := nonEmpty(env.Spec.Image, configvalue.SourceExplicit)

	return ResolvedEnvironmentConfig{
		runner: explicit.Or(nonEmpty(image, configvalue.SourceDefault)),
		editor: explicit.Or(nonEmpty(env.Status.CurrentImage, configvalue.SourceObserved)),
		kube:   nonEmpty(cfg.Runtime.RCKubeImage, configvalue.SourceDefault),
		tools:  nonEmpty(cfg.Runtime.EnvToolsImage, configvalue.SourceDefault),
		mode:   mode,
		class:  class,
	}
}

func nonEmpty(value string, source configvalue.Source) configvalue.Decision[string] {
	if value == "" {
		return configvalue.Decision[string]{}
	}

	return configvalue.Of(value, source)
}

func (t homeTarget) placement(defaults WorkspaceDefaults, dockerClass string) (configvalue.Decision[string], configvalue.Decision[bool]) {
	enabled := configvalue.Of(false, configvalue.SourceBuiltin)
	if defaults.Docker != nil {
		enabled = configvalue.FromPtr(defaults.Docker.Enabled, configvalue.SourceDefault).Or(enabled)
	}
	if t.docker != nil {
		enabled = configvalue.Of(t.docker.Enabled, configvalue.SourceExplicit)
	}
	if !enabled.ToValue() {
		dockerClass = ""
	}

	class := configvalue.Coalesce(
		nonEmpty(strings.TrimSpace(ptr.Deref(t.runtimeClass, "")), configvalue.SourceExplicit),
		nonEmpty(strings.TrimSpace(dockerClass), configvalue.SourceDefault),
		nonEmpty(strings.TrimSpace(defaults.RuntimeClassName), configvalue.SourceDefault),
	)

	return class, enabled
}

func (c ResolvedConfig) resolveHome(target homeTarget) *ResolvedHomeConfig {
	cfg := c.snapshot.Config
	// Defaults see base placement. Rollouts see placement after conditional defaults.
	base, _ := target.placement(cfg.Defaults.Workspace, cfg.Docker.RuntimeClass)
	target.ctx.RuntimeClass = base.ToValue()
	defaults, rules := cfg.Defaults.ResolveWorkspace(target.ctx)
	class, docker := target.placement(defaults, cfg.Docker.RuntimeClass)
	target.ctx.RuntimeClass = class.ToValue()
	effective, rollouts := cfg.ResolveForWorkspaceWithDefaults(target.ctx, defaults, rules)
	storageClass, mode := resolveStorage(target.storage, defaults.Storage, rollouts.HomeVolumeMode)

	image := rollouts.RunnerImage
	switch target.os {
	case corev1.Linux, "": // The Linux runner was selected by the rollout.
	case corev1.Windows:
		image = nonEmpty(cfg.Runtime.WindowsRunnerImage, configvalue.SourceDefault)
	case "darwin":
		image = nonEmpty(cfg.Runtime.DarwinRunnerImage, configvalue.SourceDefault)
	}

	return &ResolvedHomeConfig{
		Effective:    effective,
		Rollouts:     rollouts,
		storageClass: storageClass,
		mode:         mode,
		runtimeClass: class,
		docker:       docker,
		runner:       nonEmpty(target.image, configvalue.SourceExplicit).Or(image),
	}
}

func resolveStorage(spec *workspacesv1alpha1.PersistentStorageSpec, defaults *StorageDefaults, policy configvalue.Decision[string]) (configvalue.Decision[string], configvalue.Decision[corev1.PersistentVolumeMode]) {
	if spec == nil {
		spec = new(workspacesv1alpha1.PersistentStorageSpec)
	}
	if defaults == nil {
		defaults = new(StorageDefaults)
	}

	class := nonEmpty(spec.StorageClassName, configvalue.SourceExplicit).Or(nonEmpty(defaults.StorageClassName, configvalue.SourceDefault))
	if !policy.IsSet() {
		policy = nonEmpty(defaults.VolumeMode, configvalue.SourceDefault)
	}

	mode := configvalue.Coalesce(
		configvalue.FromPtr(spec.VolumeMode, configvalue.SourceExplicit),
		policy.Map(func(v string) corev1.PersistentVolumeMode { return corev1.PersistentVolumeMode(v) }),
		configvalue.Of(corev1.PersistentVolumeFilesystem, configvalue.SourceBuiltin),
	)

	return class, mode
}

// ResolvedEnvironmentConfig captures defaults for one Environment revision.
type ResolvedEnvironmentConfig struct {
	runner configvalue.Decision[string]
	editor configvalue.Decision[string]
	kube   configvalue.Decision[string]
	tools  configvalue.Decision[string]
	mode   configvalue.Decision[corev1.PersistentVolumeMode]
	class  configvalue.Decision[string]
}

// RunnerImage returns the base image for new revisions.
func (c ResolvedEnvironmentConfig) RunnerImage() configvalue.Decision[string] { return c.runner }

// EditorImage honors the recorded current revision when no image is explicit.
func (c ResolvedEnvironmentConfig) EditorImage() configvalue.Decision[string] { return c.editor }

// RCKubeImage returns the rc-kube injection image.
func (c ResolvedEnvironmentConfig) RCKubeImage() configvalue.Decision[string] { return c.kube }

// EnvToolsImage returns the build tools image.
func (c ResolvedEnvironmentConfig) EnvToolsImage() configvalue.Decision[string] { return c.tools }

// VolumeMode returns the requested storage mode before clone constraints.
func (c ResolvedEnvironmentConfig) VolumeMode() configvalue.Decision[corev1.PersistentVolumeMode] {
	return c.mode
}

// StorageClass returns the selected Environment volume class.
func (c ResolvedEnvironmentConfig) StorageClass() configvalue.Decision[string] { return c.class }
