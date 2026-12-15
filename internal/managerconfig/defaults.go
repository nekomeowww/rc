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
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation/field"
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
	StorageClassName string             `json:"storageClassName,omitempty"`
	VolumeMode       string             `json:"volumeMode,omitempty"`
	Size             *resource.Quantity `json:"size,omitempty"`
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
// structured matchers, optional `when` CEL expression, and optional percentage
// bucket match.
type DefaultRule struct {
	Name                string            `json:"name"`
	MatchNamespaces     []string          `json:"matchNamespaces,omitempty"`
	MatchRuntimeClasses []string          `json:"matchRuntimeClasses,omitempty"`
	MatchLabels         map[string]string `json:"matchLabels,omitempty"`
	MatchAnnotations    map[string]string `json:"matchAnnotations,omitempty"`
	// When is an optional CEL boolean expression evaluated against workspace/env
	// metadata (namespace, name, uid, runtimeClass, labels, annotations).
	When       string            `json:"when,omitempty"`
	Percentage *int              `json:"percentage,omitempty"`
	BucketBy   string            `json:"bucketBy,omitempty"`
	Workspace  WorkspaceDefaults `json:"workspace,omitempty"`
	Env        EnvDefaults       `json:"env,omitempty"`

	compiledWhen cel.Program `json:"-"`
}

// ResolveWorkspace evaluates base Workspace defaults overlaid by all matching
// conditional rules in order, returning the effective WorkspaceDefaults and the
// names of matched rules.
func (c DefaultsConfig) ResolveWorkspace(ctx EvalContext) (WorkspaceDefaults, []string) {
	effective := cloneWorkspaceDefaults(c.Workspace)

	var matched []string

	for i := range c.Rules {
		rule := &c.Rules[i]
		if !rule.matches(ctx) {
			continue
		}

		mergeWorkspaceDefaults(&effective, rule.Workspace)
		matched = append(matched, rule.Name)
	}

	return effective, matched
}

// ResolveEnv evaluates base WorkspaceEnvironment defaults overlaid by all
// matching conditional rules in order, returning the effective EnvDefaults and
// the names of matched rules.
func (c DefaultsConfig) ResolveEnv(ctx EvalContext) (EnvDefaults, []string) {
	effective := cloneEnvDefaults(c.Env)

	var matched []string

	for i := range c.Rules {
		rule := &c.Rules[i]
		if !rule.matches(ctx) {
			continue
		}

		mergeEnvDefaults(&effective, rule.Env)
		matched = append(matched, rule.Name)
	}

	return effective, matched
}

func (r *DefaultRule) matches(ctx EvalContext) bool {
	if len(r.MatchNamespaces) > 0 && !matchesAnyGlob(r.MatchNamespaces, ctx.Namespace) {
		return false
	}

	if len(r.MatchRuntimeClasses) > 0 && !matchesAnyGlob(r.MatchRuntimeClasses, ctx.RuntimeClass) {
		return false
	}

	for k, want := range r.MatchLabels {
		if ctx.Labels[k] != want {
			return false
		}
	}

	for k, want := range r.MatchAnnotations {
		if ctx.Annotations[k] != want {
			return false
		}
	}

	if !evalWhenExpression(r.compiledWhen, r.When, ctx) {
		return false
	}

	if r.Percentage == nil {
		return true
	}

	pct := *r.Percentage
	if pct <= 0 {
		return false
	}

	return deterministicBucket("defaults."+r.Name, r.BucketBy, ctx) < pct
}

func compileDefaults(c *DefaultsConfig) error {
	if c == nil {
		return nil
	}

	for i := range c.Rules {
		if strings.TrimSpace(c.Rules[i].When) == "" {
			c.Rules[i].compiledWhen = nil
			continue
		}

		prog, err := compileWhenExpression(c.Rules[i].When)
		if err != nil {
			return fmt.Errorf("defaults rule %q: %w", c.Rules[i].Name, err)
		}

		c.Rules[i].compiledWhen = prog
	}

	return nil
}

func validateDefaults(cfg DefaultsConfig, dockerCfg DockerConfig, fldPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	errs = append(errs, validateWorkspaceDefaults(cfg.Workspace, dockerCfg, fldPath.Child("workspace"))...)
	errs = append(errs, validateEnvDefaults(cfg.Env, fldPath.Child("env"))...)

	for i, rule := range cfg.Rules {
		rulePath := fldPath.Child("rules").Index(i)
		if strings.TrimSpace(rule.Name) == "" {
			errs = append(errs, field.Required(rulePath.Child("name"), "rule name is required"))
		}

		if rule.Percentage != nil && (*rule.Percentage < 0 || *rule.Percentage > 100) {
			errs = append(errs, field.Invalid(rulePath.Child("percentage"), *rule.Percentage, "must be between 0 and 100"))
		}

		_, err := parseBucketBy(rule.BucketBy)
		if err != nil {
			errs = append(errs, field.Invalid(rulePath.Child("bucketBy"), rule.BucketBy, err.Error()))
		}

		for j, pattern := range rule.MatchNamespaces {
			_, err := path.Match(pattern, "sample")
			if err != nil {
				errs = append(errs, field.Invalid(rulePath.Child("matchNamespaces").Index(j), pattern, fmt.Sprintf("invalid glob pattern: %v", err)))
			}
		}

		for j, pattern := range rule.MatchRuntimeClasses {
			_, err := path.Match(pattern, "sample")
			if err != nil {
				errs = append(errs, field.Invalid(rulePath.Child("matchRuntimeClasses").Index(j), pattern, fmt.Sprintf("invalid glob pattern: %v", err)))
			}
		}

		if strings.TrimSpace(rule.When) != "" {
			_, err := compileWhenExpression(rule.When)
			if err != nil {
				errs = append(errs, field.Invalid(rulePath.Child("when"), rule.When, err.Error()))
			}
		}

		errs = append(errs, validateWorkspaceDefaults(rule.Workspace, dockerCfg, rulePath.Child("workspace"))...)
		errs = append(errs, validateEnvDefaults(rule.Env, rulePath.Child("env"))...)
	}

	return errs
}

func validateWorkspaceDefaults(cfg WorkspaceDefaults, dockerCfg DockerConfig, fldPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	if cfg.Storage != nil {
		errs = append(errs, validateStorageDefaults(*cfg.Storage, fldPath.Child("storage"))...)
	}

	if cfg.Docker != nil && cfg.Docker.Enabled != nil && *cfg.Docker.Enabled &&
		strings.TrimSpace(dockerCfg.RuntimeClass) == "" &&
		(dockerCfg.AllowUnsafeDefaultRuntime == nil || !*dockerCfg.AllowUnsafeDefaultRuntime) {
		errs = append(errs, field.Invalid(
			fldPath.Child("docker", "enabled"),
			true,
			"requires docker.runtimeClass or docker.allowUnsafeDefaultRuntime",
		))
	}

	return errs
}

func validateEnvDefaults(cfg EnvDefaults, fldPath *field.Path) field.ErrorList {
	if cfg.Storage == nil {
		return nil
	}

	return validateStorageDefaults(*cfg.Storage, fldPath.Child("storage"))
}

func validateStorageDefaults(cfg StorageDefaults, fldPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	if cfg.VolumeMode != "" {
		errs = append(errs, validateVolumeModeValue(fldPath.Child("volumeMode"), cfg.VolumeMode)...)
	}

	if cfg.Size != nil && cfg.Size.Sign() <= 0 {
		errs = append(errs, field.Invalid(fldPath.Child("size"), cfg.Size.String(), "must be a positive Kubernetes quantity"))
	}

	return errs
}

func cloneDefaults(in DefaultsConfig) DefaultsConfig {
	out := DefaultsConfig{
		Workspace: cloneWorkspaceDefaults(in.Workspace),
		Env:       cloneEnvDefaults(in.Env),
	}

	if in.Rules != nil {
		out.Rules = make([]DefaultRule, len(in.Rules))
		for i, rule := range in.Rules {
			out.Rules[i] = DefaultRule{
				Name:                rule.Name,
				MatchNamespaces:     slices.Clone(rule.MatchNamespaces),
				MatchRuntimeClasses: slices.Clone(rule.MatchRuntimeClasses),
				MatchLabels:         maps.Clone(rule.MatchLabels),
				MatchAnnotations:    maps.Clone(rule.MatchAnnotations),
				When:                rule.When,
				Percentage:          clonePtr(rule.Percentage),
				BucketBy:            rule.BucketBy,
				Workspace:           cloneWorkspaceDefaults(rule.Workspace),
				Env:                 cloneEnvDefaults(rule.Env),
				compiledWhen:        rule.compiledWhen,
			}
		}
	}

	return out
}

func cloneWorkspaceDefaults(in WorkspaceDefaults) WorkspaceDefaults {
	out := in
	out.Storage = cloneStorageDefaults(in.Storage)

	if in.Docker != nil {
		out.Docker = &DockerDefaults{
			Enabled: clonePtr(in.Docker.Enabled),
		}
	}

	if in.WarmPoolRef != nil {
		out.WarmPoolRef = &LocalReferenceDefault{
			Name: in.WarmPoolRef.Name,
		}
	}

	return out
}

func cloneEnvDefaults(in EnvDefaults) EnvDefaults {
	return EnvDefaults{
		Storage: cloneStorageDefaults(in.Storage),
	}
}

func cloneStorageDefaults(in *StorageDefaults) *StorageDefaults {
	if in == nil {
		return nil
	}

	return &StorageDefaults{
		StorageClassName: in.StorageClassName,
		VolumeMode:       in.VolumeMode,
		Size:             cloneQuantity(in.Size),
	}
}

func mergeDefaults(dst *DefaultsConfig, src DefaultsConfig) {
	mergeWorkspaceDefaults(&dst.Workspace, src.Workspace)
	mergeEnvDefaults(&dst.Env, src.Env)

	if src.Rules != nil {
		dst.Rules = cloneDefaults(src).Rules
	}
}

func mergeWorkspaceDefaults(dst *WorkspaceDefaults, src WorkspaceDefaults) {
	if src.Image != "" {
		dst.Image = src.Image
	}

	if src.RuntimeClassName != "" {
		dst.RuntimeClassName = src.RuntimeClassName
	}

	if src.Storage != nil {
		if dst.Storage == nil {
			dst.Storage = &StorageDefaults{}
		}

		mergeStorageDefaults(dst.Storage, *src.Storage)
	}

	if src.Docker != nil {
		if dst.Docker == nil {
			dst.Docker = &DockerDefaults{}
		}

		if src.Docker.Enabled != nil {
			dst.Docker.Enabled = clonePtr(src.Docker.Enabled)
		}
	}

	if src.WarmPoolRef != nil && src.WarmPoolRef.Name != "" {
		dst.WarmPoolRef = &LocalReferenceDefault{
			Name: src.WarmPoolRef.Name,
		}
	}
}

func mergeEnvDefaults(dst *EnvDefaults, src EnvDefaults) {
	if src.Storage == nil {
		return
	}

	if dst.Storage == nil {
		dst.Storage = &StorageDefaults{}
	}

	mergeStorageDefaults(dst.Storage, *src.Storage)
}

func mergeStorageDefaults(dst *StorageDefaults, src StorageDefaults) {
	if src.StorageClassName != "" {
		dst.StorageClassName = src.StorageClassName
	}

	if src.VolumeMode != "" {
		dst.VolumeMode = src.VolumeMode
	}

	if src.Size != nil {
		dst.Size = cloneQuantity(src.Size)
	}
}
