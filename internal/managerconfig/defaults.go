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
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"reflect"
	"slices"
	"strings"

	"cel.dev/cel-go/cel"
	"dario.cat/mergo"
	"k8s.io/apimachinery/pkg/util/validation/field"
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

func (m RuleMatcher) validate(fldPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	if strings.TrimSpace(m.Name) == "" {
		errs = append(errs, field.Required(fldPath.Child("name"), "rule name is required"))
	}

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
	if len(m.MatchNamespaces) > 0 && !matchesAnyGlob(m.MatchNamespaces, ctx.Namespace) {
		return false
	}

	if len(m.MatchRuntimeClasses) > 0 && !matchesAnyGlob(m.MatchRuntimeClasses, ctx.RuntimeClass) {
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

func (c WorkspaceDefaults) isEmpty() bool {
	return c.Image == "" &&
		c.RuntimeClassName == "" &&
		c.Storage == nil &&
		c.Docker == nil &&
		c.WarmPoolRef == nil
}

func (c EnvDefaults) isEmpty() bool {
	return c.Storage == nil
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

// ResolveWorkspace evaluates base Workspace defaults overlaid by all matching
// conditional rules in order, returning the effective WorkspaceDefaults and the
// names of matched rules.
func (c DefaultsConfig) ResolveWorkspace(ctx EvalContext) (WorkspaceDefaults, []string) {
	var effective WorkspaceDefaults

	mergeStruct(&effective, c.Workspace)

	var matched []string

	for i := range c.Rules {
		rule := &c.Rules[i]
		if rule.Workspace.isEmpty() {
			continue
		}

		if ok, _ := rule.matchBucket("defaults."+rule.Name, ctx); !ok {
			continue
		}

		mergeStruct(&effective, rule.Workspace)
		matched = append(matched, rule.Name)
	}

	return effective, matched
}

// ResolveEnv evaluates base WorkspaceEnvironment defaults overlaid by all
// matching conditional rules in order, returning the effective EnvDefaults and
// the names of matched rules.
func (c DefaultsConfig) ResolveEnv(ctx EvalContext) (EnvDefaults, []string) {
	var effective EnvDefaults

	mergeStruct(&effective, c.Env)

	var matched []string

	for i := range c.Rules {
		rule := &c.Rules[i]
		if rule.Env.isEmpty() {
			continue
		}

		if ok, _ := rule.matchBucket("defaults."+rule.Name, ctx); !ok {
			continue
		}

		mergeStruct(&effective, rule.Env)
		matched = append(matched, rule.Name)
	}

	return effective, matched
}

func (c DefaultsConfig) validate(fldPath *field.Path, dockerCfg DockerConfig) field.ErrorList {
	errs := make(field.ErrorList, 0, len(c.Rules))

	errs = append(errs, c.Workspace.validate(fldPath.Child("workspace"), dockerCfg)...)
	errs = append(errs, c.Env.validate(fldPath.Child("env"))...)

	for i, rule := range c.Rules {
		errs = append(errs, rule.validate(fldPath.Child("rules").Index(i), dockerCfg)...)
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

func (r DefaultRule) validate(fldPath *field.Path, dockerCfg DockerConfig) field.ErrorList {
	errs := r.RuleMatcher.validate(fldPath)
	errs = append(errs, r.Workspace.validate(fldPath.Child("workspace"), dockerCfg)...)
	errs = append(errs, r.Env.validate(fldPath.Child("env"))...)

	return errs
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

func cloneDefaults(in DefaultsConfig) DefaultsConfig {
	var out DefaultsConfig

	mergeStruct(&out.Workspace, in.Workspace)
	mergeStruct(&out.Env, in.Env)

	if in.Rules != nil {
		out.Rules = make([]DefaultRule, len(in.Rules))
		for i, rule := range in.Rules {
			out.Rules[i].RuleMatcher = rule.clone()
			mergeStruct(&out.Rules[i].Workspace, rule.Workspace)
			mergeStruct(&out.Rules[i].Env, rule.Env)
		}
	}

	return out
}

func mergeDefaults(dst *DefaultsConfig, src DefaultsConfig) {
	mergeStruct(&dst.Workspace, src.Workspace)
	mergeStruct(&dst.Env, src.Env)

	if src.Rules != nil {
		dst.Rules = cloneDefaults(src).Rules
	}
}

// mergeStruct overlays non-zero fields from src onto dst using dario.cat/mergo.
// Deep-copying src via JSON first prevents pointer aliasing across nested
// struct pointers when multiple Resolve calls reuse the same base defaults.
func mergeStruct[T any](dst *T, src T) {
	var copied T

	raw, err := json.Marshal(src)
	if err == nil {
		_ = json.Unmarshal(raw, &copied)
	}

	_ = mergo.Merge(dst, copied, mergo.WithOverride, mergo.WithTransformers(defaultsMerger{}))
}

type defaultsMerger struct{}

var boolPtrType = reflect.TypeFor[*bool]()

func (defaultsMerger) Transformer(typ reflect.Type) func(dst, src reflect.Value) error {
	if typ != boolPtrType {
		return nil
	}

	return func(dst, src reflect.Value) error {
		if src.IsNil() {
			return nil
		}

		b, ok := reflect.TypeAssert[*bool](src)
		if !ok {
			return nil
		}

		dst.Set(reflect.ValueOf(clonePtr(b)))

		return nil
	}
}
