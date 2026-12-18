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
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"cel.dev/cel-go/cel"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/nekomeowww/rc/pkg/cfval"
)

// RuleMatcher holds the shared targeting, CEL `when`, and percentage bucketing
// fields embedded by both RolloutRule and DefaultRule.
type RuleMatcher struct {
	Name                string            `json:"name"`
	MatchNamespaces     []string          `json:"matchNamespaces,omitempty"`
	MatchRuntimeClasses []string          `json:"matchRuntimeClasses,omitempty"`
	MatchLabels         map[string]string `json:"matchLabels,omitempty"`
	MatchAnnotations    map[string]string `json:"matchAnnotations,omitempty"`
	// When is an optional CEL boolean expression evaluated against workspace/env
	// metadata (namespace, name, uid, runtimeClass, labels, annotations) and
	// top-level shorthands (ANDed with the structured matchers above).
	When string `json:"when,omitempty"`
	// Percentage in [0, 100]. Nil means 100% of matching targets.
	Percentage *int `json:"percentage,omitempty"`
	// BucketBy selects the stable hash key parsed by parseBucketBy.
	BucketBy string `json:"bucketBy,omitempty"`

	compiledWhen cel.Program `json:"-"`
}

func (m RuleMatcher) validate(fldPath *field.Path, names map[string]struct{}) field.ErrorList {
	var errs field.ErrorList

	if strings.TrimSpace(m.Name) == "" {
		errs = append(errs, field.Required(fldPath.Child("name"), "rule name is required"))
	} else if _, duplicate := names[m.Name]; duplicate {
		errs = append(errs, field.Duplicate(fldPath.Child("name"), m.Name))
	}

	names[m.Name] = struct{}{}

	if m.Percentage != nil && (*m.Percentage < 0 || *m.Percentage > 100) {
		errs = append(errs, field.Invalid(fldPath.Child("percentage"), *m.Percentage, "must be between 0 and 100"))
	}

	_, err := parseBucketBy(m.BucketBy)
	if err != nil {
		errs = append(errs, field.Invalid(fldPath.Child("bucketBy"), m.BucketBy, err.Error()))
	}

	errs = append(errs, validateGlobPatterns(m.MatchNamespaces, fldPath.Child("matchNamespaces"))...)
	errs = append(errs, validateGlobPatterns(m.MatchRuntimeClasses, fldPath.Child("matchRuntimeClasses"))...)

	if strings.TrimSpace(m.When) != "" {
		_, err := compileWhenExpression(m.When)
		if err != nil {
			errs = append(errs, field.Invalid(fldPath.Child("when"), m.When, err.Error()))
		}
	}

	return errs
}

func validateGlobPatterns(patterns []string, fldPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	for i, pattern := range patterns {
		_, err := path.Match(pattern, "sample")
		if err != nil {
			errs = append(errs, field.Invalid(fldPath.Index(i), pattern, fmt.Sprintf("invalid glob pattern: %v", err)))
		}
	}

	return errs
}

func compileRuleMatcher(m *RuleMatcher) error {
	if strings.TrimSpace(m.When) == "" {
		m.compiledWhen = nil
		return nil
	}

	prog, err := compileWhenExpression(m.When)
	if err != nil {
		return fmt.Errorf("rule %q: %w", m.Name, err)
	}

	m.compiledWhen = prog

	return nil
}

func (m RuleMatcher) matches(ctx EvalContext) bool {
	if len(m.MatchNamespaces) > 0 && !MatchesAnyGlob(ctx.Namespace, m.MatchNamespaces) {
		return false
	}

	if len(m.MatchRuntimeClasses) > 0 && !MatchesAnyGlob(ctx.RuntimeClass, m.MatchRuntimeClasses) {
		return false
	}

	for k, want := range m.MatchLabels {
		if ctx.Labels[k] != want {
			return false
		}
	}

	for k, want := range m.MatchAnnotations {
		if ctx.Annotations[k] != want {
			return false
		}
	}

	return evalWhenExpression(m.compiledWhen, m.When, ctx)
}

func (m RuleMatcher) matchBucket(flagKey string, ctx EvalContext) (bool, int) {
	if !m.matches(ctx) {
		return false, -1
	}

	if m.Percentage == nil {
		return true, -1
	}

	pct := *m.Percentage
	if pct <= 0 {
		return false, -1
	}

	bucket := deterministicBucket(flagKey, m.BucketBy, ctx)

	return bucket < pct, bucket
}

func (m RuleMatcher) clone() RuleMatcher {
	return RuleMatcher{
		Name:                m.Name,
		MatchNamespaces:     slices.Clone(m.MatchNamespaces),
		MatchRuntimeClasses: slices.Clone(m.MatchRuntimeClasses),
		MatchLabels:         maps.Clone(m.MatchLabels),
		MatchAnnotations:    maps.Clone(m.MatchAnnotations),
		When:                m.When,
		Percentage:          clonePtr(m.Percentage),
		BucketBy:            m.BucketBy,
		compiledWhen:        m.compiledWhen,
	}
}

// Controller fallbacks apply only after manager defaults and rollout selection.
// Keeping them out of DefaultsConfig preserves an absent policy in the snapshot.
const (
	DefaultHomeVolumeMode = corev1.PersistentVolumeFilesystem
	DefaultDockerEnabled  = false
)

// DefaultsConfig declares resource-shaped cluster defaults for Workspaces and
// WorkspaceEnvironments, plus ordered conditional rules (`when` CEL expressions
// and optional percentage rollouts) that overlay a bundle of defaults at once.
type DefaultsConfig struct {
	Workspace WorkspaceDefaults `json:"workspace,omitempty"`
	Env       EnvDefaults       `json:"env,omitempty"`
	Rules     []DefaultRule     `json:"rules,omitempty"`
}

// WorkspaceDefaults mirrors the subset of WorkspaceSpec fields that can be
// defaulted at the cluster level when omitted on a Workspace CR.
type WorkspaceDefaults struct {
	Image            string                 `json:"image,omitempty"`
	RuntimeClassName string                 `json:"runtimeClassName,omitempty"`
	Storage          *StorageDefaults       `json:"storage,omitempty"`
	Docker           *DockerDefaults        `json:"docker,omitempty"`
	WarmPoolRef      *LocalReferenceDefault `json:"warmPoolRef,omitempty"`
}

// EnvDefaults mirrors the subset of WorkspaceEnvironmentSpec fields that can
// be defaulted at the cluster level when omitted on a WorkspaceEnvironment CR.
type EnvDefaults struct {
	Storage *StorageDefaults `json:"storage,omitempty"`
}

// StorageDefaults mirrors PersistentStorageSpec fields that can be defaulted.
type StorageDefaults struct {
	StorageClassName string `json:"storageClassName,omitempty"`
	VolumeMode       string `json:"volumeMode,omitempty"`
}

// DockerDefaults mirrors WorkspaceDockerSpec fields that can be defaulted.
type DockerDefaults struct {
	Enabled *bool `json:"enabled,omitempty"`
}

// LocalReferenceDefault mirrors LocalReference for warmPoolRef defaulting.
type LocalReferenceDefault struct {
	Name string `json:"name,omitempty"`
}

// DefaultRule conditionally overlays Workspace and/or Env defaults when its
// embedded RuleMatcher and optional percentage bucket match.
type DefaultRule struct {
	RuleMatcher

	Workspace WorkspaceDefaults `json:"workspace,omitempty"`
	Env       EnvDefaults       `json:"env,omitempty"`
}

// ResolveWorkspaceLayers selects the base (empty source) and all matching
// Workspace rules in declaration order. Layer data is read-only.
func (c DefaultsConfig) ResolveWorkspaceLayers(ctx EvalContext) cfval.Layers[string, WorkspaceDefaults] {
	return c.matchDefaults(ctx, c.Workspace, func(rule DefaultRule) WorkspaceDefaults { return rule.Workspace })
}

// ResolveEnvLayers selects the base (empty source) and all matching Environment
// rules in declaration order. Layer data is read-only.
func (c DefaultsConfig) ResolveEnvLayers(ctx EvalContext) cfval.Layers[string, EnvDefaults] {
	return c.matchDefaults(ctx, c.Env, func(rule DefaultRule) EnvDefaults { return rule.Env })
}

// ResolveWorkspace merges all matching Workspace rules over the base defaults.
func (c DefaultsConfig) ResolveWorkspace(ctx EvalContext) (WorkspaceDefaults, []string) {
	return applyDefaults(c.ResolveWorkspaceLayers(ctx), overlay{}.applyWorkspaceDefaults)
}

// ResolveEnv merges all matching Environment rules over the base defaults.
func (c DefaultsConfig) ResolveEnv(ctx EvalContext) (EnvDefaults, []string) {
	return applyDefaults(c.ResolveEnvLayers(ctx), overlay{}.applyEnvDefaults)
}

func (c DefaultsConfig) matchDefaults[T comparable](ctx EvalContext, base T, read func(DefaultRule) T) cfval.Layers[string, T] {
	layers := cfval.Layers[string, T]{{Data: base}}

	var empty T
	for _, rule := range c.Rules {
		patch := read(rule)
		if patch == empty {
			continue
		}
		if ok, _ := rule.matchBucket("defaults."+rule.Name, ctx); ok {
			layers = append(layers, cfval.Layer[string, T]{Source: rule.Name, Data: patch})
		}
	}

	return layers
}

func applyDefaults[T any](layers cfval.Layers[string, T], merge func(*T, T)) (T, []string) {
	var (
		effective T
		matched   []string
	)
	for _, layer := range layers {
		merge(&effective, layer.Data)
		if layer.Source != "" {
			matched = append(matched, layer.Source)
		}
	}

	return effective, matched
}

func (c DefaultsConfig) validate(fldPath *field.Path, dockerCfg DockerConfig) field.ErrorList {
	errs := make(field.ErrorList, 0, len(c.Rules))

	errs = append(errs, c.Workspace.validate(fldPath.Child("workspace"), dockerCfg)...)
	errs = append(errs, c.Env.validate(fldPath.Child("env"))...)

	names := make(map[string]struct{}, len(c.Rules))
	for i, rule := range c.Rules {
		rulePath := fldPath.Child("rules").Index(i)
		errs = append(errs, rule.validate(rulePath, names)...)
		errs = append(errs, rule.Workspace.validate(rulePath.Child("workspace"), dockerCfg)...)
		errs = append(errs, rule.Env.validate(rulePath.Child("env"))...)
	}

	return errs
}

func (c WorkspaceDefaults) validate(fldPath *field.Path, dockerCfg DockerConfig) field.ErrorList {
	var errs field.ErrorList

	if c.Storage != nil {
		errs = append(errs, c.Storage.validate(fldPath.Child("storage"))...)
	}

	if c.Docker != nil && c.Docker.Enabled != nil && *c.Docker.Enabled && !dockerCfg.allowsDefaultEnabled() {
		errs = append(errs, field.Invalid(
			fldPath.Child("docker", "enabled"),
			true,
			"requires docker.runtimeClass or docker.allowUnsafeDefaultRuntime",
		))
	}

	return errs
}

func (c EnvDefaults) validate(fldPath *field.Path) field.ErrorList {
	if c.Storage == nil {
		return nil
	}

	return c.Storage.validate(fldPath.Child("storage"))
}

func (c StorageDefaults) validate(fldPath *field.Path) field.ErrorList {
	if c.VolumeMode == "" {
		return nil
	}

	return validateVolumeModeValue(fldPath.Child("volumeMode"), c.VolumeMode)
}

func compileDefaults(c *DefaultsConfig) error {
	if c == nil {
		return nil
	}

	for i := range c.Rules {
		err := compileRuleMatcher(&c.Rules[i].RuleMatcher)
		if err != nil {
			return fmt.Errorf("defaults: %w", err)
		}
	}

	return nil
}

func (o overlay) applyDefaults(dst *DefaultsConfig, src DefaultsConfig) {
	o.applyWorkspaceDefaults(&dst.Workspace, src.Workspace)
	o.applyEnvDefaults(&dst.Env, src.Env)

	if src.Rules == nil {
		return
	}

	o.record("defaults.rules")

	dst.Rules = make([]DefaultRule, len(src.Rules))
	for i, rule := range src.Rules {
		dst.Rules[i].RuleMatcher = rule.clone()
		overlay{}.applyWorkspaceDefaults(&dst.Rules[i].Workspace, rule.Workspace)
		overlay{}.applyEnvDefaults(&dst.Rules[i].Env, rule.Env)
	}
}

func (o overlay) applyWorkspaceDefaults(dst *WorkspaceDefaults, src WorkspaceDefaults) {
	o.text("defaults.workspace.image", &dst.Image, src.Image)
	o.text("defaults.workspace.runtimeClassName", &dst.RuntimeClassName, src.RuntimeClassName)
	o.applyStorageDefaults("defaults.workspace.storage", &dst.Storage, src.Storage)

	if src.Docker != nil {
		if dst.Docker == nil {
			dst.Docker = new(DockerDefaults)
		}

		o.pointer("defaults.workspace.docker.enabled", &dst.Docker.Enabled, src.Docker.Enabled)
	}

	if src.WarmPoolRef != nil {
		if dst.WarmPoolRef == nil {
			dst.WarmPoolRef = new(LocalReferenceDefault)
		}

		o.text("defaults.workspace.warmPoolRef.name", &dst.WarmPoolRef.Name, src.WarmPoolRef.Name)
	}
}

func (o overlay) applyEnvDefaults(dst *EnvDefaults, src EnvDefaults) {
	o.applyStorageDefaults("defaults.env.storage", &dst.Storage, src.Storage)
}

func (o overlay) applyStorageDefaults(prefix string, dst **StorageDefaults, src *StorageDefaults) {
	if src == nil {
		return
	}

	if *dst == nil {
		*dst = new(StorageDefaults)
	}

	o.text(prefix+".storageClassName", &(*dst).StorageClassName, src.StorageClassName)
	o.text(prefix+".volumeMode", &(*dst).VolumeMode, src.VolumeMode)
}
