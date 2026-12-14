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
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/google/cel-go/cel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

// RolloutFlagKey identifies a typed progressive rollout flag.
type RolloutFlagKey string

const (
	// RolloutFlagHomeVolumeMode controls the default home PVC VolumeMode
	// ("Filesystem" or "Block") when Workspace.Spec.Storage.VolumeMode is unset.
	RolloutFlagHomeVolumeMode RolloutFlagKey = "homeVolumeMode"
	// RolloutFlagRunnerImage controls the default Linux runner image when
	// Workspace.Spec.Image is unset.
	RolloutFlagRunnerImage RolloutFlagKey = "runnerImage"
	// RolloutFlagRCKubeImage controls the default rc-kube injector image.
	RolloutFlagRCKubeImage RolloutFlagKey = "rcKubeImage"
	// RolloutFlagLXCFSDir controls the host LXCFS directory bind-mounted into
	// Linux Workspace Pods. An empty value disables LXCFS mounts (for example
	// on MicroVM RuntimeClasses such as Kata).
	RolloutFlagLXCFSDir RolloutFlagKey = "lxcfsDir"
	// RolloutFeatureDockerLazy is the boolean feature flag key under
	// rollouts.features for lazy Docker sidecar startup.
	RolloutFeatureDockerLazy RolloutFlagKey = "dockerLazy"

	rolloutFeaturePrefix = "features."
	rolloutRuleDefault   = "default"
)

// FeatureFlagKey formats a boolean feature flag name into its canonical
// namespaced key ("features.<name>").
func FeatureFlagKey(name RolloutFlagKey) string {
	trimmed := strings.TrimPrefix(string(name), rolloutFeaturePrefix)

	return rolloutFeaturePrefix + trimmed
}

type bucketKind int

const (
	bucketWorkspaceUID bucketKind = iota
	bucketWorkspaceName
	bucketNamespace
	bucketLabel
	bucketAnnotation
)

type bucketSelector struct {
	kind bucketKind
	key  string
}

func parseBucketBy(raw string) (bucketSelector, error) {
	switch {
	case raw == "", raw == "workspace.uid":
		return bucketSelector{kind: bucketWorkspaceUID}, nil
	case raw == "workspace.name":
		return bucketSelector{kind: bucketWorkspaceName}, nil
	case raw == "namespace":
		return bucketSelector{kind: bucketNamespace}, nil
	case strings.HasPrefix(raw, "label:"):
		key := strings.TrimPrefix(raw, "label:")
		if strings.TrimSpace(key) == "" || key != strings.TrimSpace(key) {
			return bucketSelector{}, errors.New("label bucket key must be non-empty without surrounding whitespace")
		}

		return bucketSelector{kind: bucketLabel, key: key}, nil
	case strings.HasPrefix(raw, "annotation:"):
		key := strings.TrimPrefix(raw, "annotation:")
		if strings.TrimSpace(key) == "" || key != strings.TrimSpace(key) {
			return bucketSelector{}, errors.New("annotation bucket key must be non-empty without surrounding whitespace")
		}

		return bucketSelector{kind: bucketAnnotation, key: key}, nil
	default:
		return bucketSelector{}, errors.New(`must be one of "", "workspace.uid", "workspace.name", "namespace", "label:<key>", or "annotation:<key>"`)
	}
}

func (b bucketSelector) resolve(ctx EvalContext) string {
	switch b.kind {
	case bucketWorkspaceUID:
		if ctx.UID != "" {
			return ctx.UID
		}

		return ctx.Namespace + "/" + ctx.Name
	case bucketWorkspaceName:
		return ctx.Namespace + "/" + ctx.Name
	case bucketNamespace:
		return ctx.Namespace
	case bucketLabel:
		return ctx.Labels[b.key]
	case bucketAnnotation:
		return ctx.Annotations[b.key]
	default:
		return ctx.UID
	}
}

// EvalContext carries the stable attributes of one Workspace for deterministic
// progressive rollout evaluation.
type EvalContext struct {
	Namespace    string
	Name         string
	UID          string
	RuntimeClass string
	Labels       map[string]string
	Annotations  map[string]string
}

// Decision records the chosen rollout value together with the rule and bucket
// that produced it (suitable for annotations and metrics).
type Decision[T any] struct {
	Value       T
	MatchedRule string
	Bucket      int // 0..99, or -1 when rule had no percentage bucketing
}

// IsDefault reports whether the decision fell back to the default value rather
// than matching an explicit rollout rule.
func (d Decision[T]) IsDefault() bool {
	return d.MatchedRule == "" || d.MatchedRule == rolloutRuleDefault
}

// RolloutRule matches a cohort of Workspaces and optionally samples by
// deterministic percentage.
type RolloutRule[T any] struct {
	Name                string            `json:"name"`
	MatchNamespaces     []string          `json:"matchNamespaces,omitempty"`
	MatchRuntimeClasses []string          `json:"matchRuntimeClasses,omitempty"`
	MatchLabels         map[string]string `json:"matchLabels,omitempty"`
	MatchAnnotations    map[string]string `json:"matchAnnotations,omitempty"`
	// When is an optional CEL boolean expression evaluated against namespace,
	// name, uid, runtimeClass, labels, and annotations (ANDed with structured
	// matchers above).
	When string `json:"when,omitempty"`
	// Percentage in [0, 100]. Nil means 100% of matching targets.
	Percentage *int `json:"percentage,omitempty"`
	// BucketBy selects the stable hash key parsed by parseBucketBy.
	BucketBy string `json:"bucketBy,omitempty"`
	Value    T      `json:"value"`

	compiledWhen cel.Program `json:"-"`
}

// RolloutSpec defines an ordered list of targeting/percentage rules with a
// fallback Default value.
type RolloutSpec[T any] struct {
	Default T                `json:"default"`
	Rules   []RolloutRule[T] `json:"rules,omitempty"`
}

// RolloutsConfig configures cohort-targeted and percentage-based progressive
// rollouts inside config.rc.ayaka.io/v1alpha1.
type RolloutsConfig struct {
	HomeVolumeMode *RolloutSpec[string]         `json:"homeVolumeMode,omitempty"`
	RunnerImage    *RolloutSpec[string]         `json:"runnerImage,omitempty"`
	RCKubeImage    *RolloutSpec[string]         `json:"rcKubeImage,omitempty"`
	LXCFSDir       *RolloutSpec[string]         `json:"lxcfsDir,omitempty"`
	Features       map[string]RolloutSpec[bool] `json:"features,omitempty"`
}

// RolloutEvaluator is the narrow evaluation seam used by controllers so an
// external feature-flag backend (such as OpenFeature) can replace the built-in
// ConfigMap evaluator without changing controller call sites.
type RolloutEvaluator interface {
	EvaluateString(flagKey RolloutFlagKey, fallback string, ctx EvalContext) Decision[string]
	EvaluateBool(flagKey RolloutFlagKey, fallback bool, ctx EvalContext) Decision[bool]
}

// RolloutEvaluation records a single evaluated rollout flag for metrics export.
type RolloutEvaluation struct {
	Flag    string
	Rule    string
	Variant string
}

// ResolvedRollouts captures all rollout decisions evaluated for one Workspace.
type ResolvedRollouts struct {
	HomeVolumeMode  Decision[string]
	RunnerImage     Decision[string]
	RCKubeImage     Decision[string]
	LXCFSDir        Decision[string]
	DockerLazy      Decision[bool]
	ActiveDecisions map[string]string
	Evaluations     []RolloutEvaluation
}

// RecordMetrics emits OTel evaluation counters for every configured rollout
// flag evaluated for the Workspace.
func (r ResolvedRollouts) RecordMetrics(ctx context.Context, metrics *RolloutMetrics) {
	if metrics == nil {
		return
	}

	for _, ev := range r.Evaluations {
		metrics.Record(ctx, ev.Flag, ev.Rule, ev.Variant)
	}
}

// RolloutMetrics records OpenTelemetry metrics for rollout evaluations.
type RolloutMetrics struct {
	evaluations metric.Int64Counter
}

// NewRolloutMetrics constructs OTel instruments for rollout evaluation metrics.
func NewRolloutMetrics(meter metric.Meter) (*RolloutMetrics, error) {
	evaluations, err := meter.Int64Counter(
		"rc.manager.rollout.evaluations",
		metric.WithDescription("Total number of progressive rollout flag evaluations"),
	)
	if err != nil {
		return nil, fmt.Errorf("create rollout evaluations counter: %w", err)
	}

	return &RolloutMetrics{
		evaluations: evaluations,
	}, nil
}

// Record increments the rollout evaluation counter with flag, rule, and variant.
func (m *RolloutMetrics) Record(ctx context.Context, flag, rule, variant string) {
	if m == nil {
		return
	}

	if rule == "" {
		rule = rolloutRuleDefault
	}

	m.evaluations.Add(ctx, 1, metric.WithAttributes(
		attribute.String("flag", flag),
		attribute.String("rule", rule),
		attribute.String("variant", variant),
	))
}

// Validate checks rule names, namespace globs, bucketBy syntax, and percentage bounds.
func (s RolloutSpec[T]) Validate(fldPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	for i, rule := range s.Rules {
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
	}

	return errs
}

// Clone returns a deep copy of the RolloutSpec.
func (s RolloutSpec[T]) Clone() RolloutSpec[T] {
	out := RolloutSpec[T]{
		Default: s.Default,
	}

	if len(s.Rules) > 0 {
		out.Rules = make([]RolloutRule[T], len(s.Rules))
		for i, r := range s.Rules {
			out.Rules[i] = RolloutRule[T]{
				Name:                r.Name,
				MatchNamespaces:     slices.Clone(r.MatchNamespaces),
				MatchRuntimeClasses: slices.Clone(r.MatchRuntimeClasses),
				MatchLabels:         maps.Clone(r.MatchLabels),
				MatchAnnotations:    maps.Clone(r.MatchAnnotations),
				When:                r.When,
				Percentage:          clonePtr(r.Percentage),
				BucketBy:            r.BucketBy,
				Value:               r.Value,
				compiledWhen:        r.compiledWhen,
			}
		}
	}

	return out
}

// Evaluate walks Rules in order and returns the first matching rule's value,
// or Default when no rule matches.
func (s RolloutSpec[T]) Evaluate(flagKey string, ctx EvalContext) Decision[T] {
	for _, rule := range s.Rules {
		if !matchesRule(rule.MatchNamespaces, rule.MatchRuntimeClasses, rule.MatchLabels, rule.MatchAnnotations, ctx) {
			continue
		}

		if !evalWhenExpression(rule.compiledWhen, rule.When, ctx) {
			continue
		}

		if rule.Percentage == nil {
			return Decision[T]{Value: rule.Value, MatchedRule: rule.Name, Bucket: -1}
		}

		pct := *rule.Percentage
		if pct <= 0 {
			continue
		}

		bucket := deterministicBucket(flagKey, rule.BucketBy, ctx)
		if bucket < pct {
			return Decision[T]{Value: rule.Value, MatchedRule: rule.Name, Bucket: bucket}
		}
	}

	return Decision[T]{Value: s.Default, MatchedRule: rolloutRuleDefault, Bucket: -1}
}

// EvaluateString evaluates a string rollout flag against ctx, returning
// fallback when no rollout spec is configured or the chosen value is empty.
func (c ManagerConfig) EvaluateString(flagKey RolloutFlagKey, fallback string, ctx EvalContext) Decision[string] {
	var (
		spec       *RolloutSpec[string]
		allowEmpty bool
	)

	switch flagKey {
	case RolloutFlagHomeVolumeMode:
		spec = c.Rollouts.HomeVolumeMode
	case RolloutFlagRunnerImage:
		spec = c.Rollouts.RunnerImage
	case RolloutFlagRCKubeImage:
		spec = c.Rollouts.RCKubeImage
	case RolloutFlagLXCFSDir:
		spec = c.Rollouts.LXCFSDir
		allowEmpty = true
	case RolloutFeatureDockerLazy:
		// Boolean feature flag; evaluated via EvaluateBool.
	}

	if spec == nil {
		return Decision[string]{Value: fallback, MatchedRule: rolloutRuleDefault, Bucket: -1}
	}

	decision := spec.Evaluate(string(flagKey), ctx)
	if !allowEmpty && strings.TrimSpace(decision.Value) == "" {
		decision.Value = fallback
	}

	return decision
}

// EvaluateBool evaluates a boolean feature flag under rollouts.features against
// ctx, returning fallback when the flag is not configured.
func (c ManagerConfig) EvaluateBool(flagKey RolloutFlagKey, fallback bool, ctx EvalContext) Decision[bool] {
	rawName := strings.TrimPrefix(string(flagKey), rolloutFeaturePrefix)

	spec, ok := c.Rollouts.Features[rawName]
	if !ok {
		return Decision[bool]{Value: fallback, MatchedRule: rolloutRuleDefault, Bucket: -1}
	}

	return spec.Evaluate(FeatureFlagKey(flagKey), ctx)
}

// ResolveForWorkspace evaluates all configured rollouts for a single Workspace
// and returns the effective ManagerConfig (for computing per-Workspace
// RuntimeConfigHash) together with the evaluated decisions and metric records.
func (c ManagerConfig) ResolveForWorkspace(ctx EvalContext) (ManagerConfig, ResolvedRollouts) {
	effective := cloneConfig(c)

	homeVolumeMode := c.EvaluateString(RolloutFlagHomeVolumeMode, "", ctx)
	runnerImage := c.EvaluateString(RolloutFlagRunnerImage, effective.Runtime.RunnerImage, ctx)
	rcKubeImage := c.EvaluateString(RolloutFlagRCKubeImage, effective.Runtime.RCKubeImage, ctx)
	lxcfsDir := c.EvaluateString(RolloutFlagLXCFSDir, effective.Runtime.LXCFSDir, ctx)

	defaultDockerLazy := false
	if effective.Docker.Lazy != nil {
		defaultDockerLazy = *effective.Docker.Lazy
	}

	dockerLazy := c.EvaluateBool(RolloutFeatureDockerLazy, defaultDockerLazy, ctx)

	if runnerImage.Value != "" {
		effective.Runtime.RunnerImage = runnerImage.Value
	}

	if rcKubeImage.Value != "" {
		effective.Runtime.RCKubeImage = rcKubeImage.Value
	}

	if c.Rollouts.LXCFSDir != nil {
		effective.Runtime.LXCFSDir = lxcfsDir.Value
	}

	_, dockerLazyConfigured := c.Rollouts.Features[string(RolloutFeatureDockerLazy)]
	if dockerLazyConfigured {
		lazy := dockerLazy.Value
		effective.Docker.Lazy = &lazy
	}

	active := make(map[string]string)

	var evaluations []RolloutEvaluation

	if c.Rollouts.HomeVolumeMode != nil {
		flag := string(RolloutFlagHomeVolumeMode)
		evaluations = append(evaluations, RolloutEvaluation{Flag: flag, Rule: homeVolumeMode.MatchedRule, Variant: homeVolumeMode.Value})

		if !homeVolumeMode.IsDefault() && homeVolumeMode.Value != "" {
			active[flag] = formatRuleValue(homeVolumeMode.MatchedRule, homeVolumeMode.Value)
		}
	}

	if c.Rollouts.RunnerImage != nil {
		flag := string(RolloutFlagRunnerImage)
		evaluations = append(evaluations, RolloutEvaluation{Flag: flag, Rule: runnerImage.MatchedRule, Variant: runnerImage.Value})

		if !runnerImage.IsDefault() && runnerImage.Value != "" {
			active[flag] = runnerImage.MatchedRule
		}
	}

	if c.Rollouts.RCKubeImage != nil {
		flag := string(RolloutFlagRCKubeImage)
		evaluations = append(evaluations, RolloutEvaluation{Flag: flag, Rule: rcKubeImage.MatchedRule, Variant: rcKubeImage.Value})

		if !rcKubeImage.IsDefault() && rcKubeImage.Value != "" {
			active[flag] = rcKubeImage.MatchedRule
		}
	}

	if c.Rollouts.LXCFSDir != nil {
		flag := string(RolloutFlagLXCFSDir)

		variant := lxcfsDir.Value
		if variant == "" {
			variant = "disabled"
		}

		evaluations = append(evaluations, RolloutEvaluation{Flag: flag, Rule: lxcfsDir.MatchedRule, Variant: variant})

		if !lxcfsDir.IsDefault() {
			active[flag] = formatRuleValue(lxcfsDir.MatchedRule, variant)
		}
	}

	if dockerLazyConfigured {
		flag := FeatureFlagKey(RolloutFeatureDockerLazy)
		variant := strconv.FormatBool(dockerLazy.Value)
		evaluations = append(evaluations, RolloutEvaluation{Flag: flag, Rule: dockerLazy.MatchedRule, Variant: variant})

		if !dockerLazy.IsDefault() {
			active[flag] = formatRuleValue(dockerLazy.MatchedRule, variant)
		}
	}

	if len(active) == 0 {
		active = nil
	}

	return effective, ResolvedRollouts{
		HomeVolumeMode:  homeVolumeMode,
		RunnerImage:     runnerImage,
		RCKubeImage:     rcKubeImage,
		LXCFSDir:        lxcfsDir,
		DockerLazy:      dockerLazy,
		ActiveDecisions: active,
		Evaluations:     evaluations,
	}
}

// RolloutsHash returns a deterministic short hash of the RolloutsConfig so the
// reload hook can detect rollout-only changes and re-evaluate affected Workspaces.
func (c ManagerConfig) RolloutsHash() string {
	return shortJSONHash(c.Rollouts)
}

func formatRuleValue(rule, value string) string {
	return rule + "=" + value
}

func validateRollouts(cfg RolloutsConfig, fldPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	if cfg.HomeVolumeMode != nil {
		hp := fldPath.Child("homeVolumeMode")
		errs = append(errs, validateNonEmptyStringRollout(cfg.HomeVolumeMode, hp)...)
		errs = append(errs, validateVolumeModeValue(hp.Child("default"), cfg.HomeVolumeMode.Default)...)

		for i, r := range cfg.HomeVolumeMode.Rules {
			if strings.TrimSpace(r.Value) != "" {
				errs = append(errs, validateVolumeModeValue(hp.Child("rules").Index(i).Child("value"), r.Value)...)
			}
		}
	}

	if cfg.RunnerImage != nil {
		errs = append(errs, validateNonEmptyStringRollout(cfg.RunnerImage, fldPath.Child("runnerImage"))...)
	}

	if cfg.RCKubeImage != nil {
		errs = append(errs, validateNonEmptyStringRollout(cfg.RCKubeImage, fldPath.Child("rcKubeImage"))...)
	}

	if cfg.LXCFSDir != nil {
		lp := fldPath.Child("lxcfsDir")
		errs = append(errs, cfg.LXCFSDir.Validate(lp)...)

		if cfg.LXCFSDir.Default != "" && !path.IsAbs(cfg.LXCFSDir.Default) {
			errs = append(errs, field.Invalid(lp.Child("default"), cfg.LXCFSDir.Default, "must be empty or an absolute path"))
		}

		for i, r := range cfg.LXCFSDir.Rules {
			if r.Value != "" && !path.IsAbs(r.Value) {
				errs = append(errs, field.Invalid(lp.Child("rules").Index(i).Child("value"), r.Value, "must be empty or an absolute path"))
			}
		}
	}

	if len(cfg.Features) > 0 {
		fp := fldPath.Child("features")

		for name, spec := range cfg.Features {
			if strings.TrimSpace(name) == "" {
				errs = append(errs, field.Required(fp, "feature flag name must not be empty"))
				continue
			}

			errs = append(errs, spec.Validate(fp.Key(name))...)
		}
	}

	return errs
}

func validateNonEmptyStringRollout(spec *RolloutSpec[string], fldPath *field.Path) field.ErrorList {
	errs := spec.Validate(fldPath)

	for i, r := range spec.Rules {
		if strings.TrimSpace(r.Value) == "" {
			errs = append(errs, field.Required(fldPath.Child("rules").Index(i).Child("value"), "value is required"))
		}
	}

	return errs
}

func validateVolumeModeValue(p *field.Path, value string) field.ErrorList {
	if value == "" ||
		value == string(corev1.PersistentVolumeFilesystem) ||
		value == string(corev1.PersistentVolumeBlock) {
		return nil
	}

	return field.ErrorList{
		field.NotSupported(p, value, []string{
			string(corev1.PersistentVolumeFilesystem),
			string(corev1.PersistentVolumeBlock),
		}),
	}
}

func cloneRollouts(in RolloutsConfig) RolloutsConfig {
	var out RolloutsConfig

	if in.HomeVolumeMode != nil {
		cp := in.HomeVolumeMode.Clone()
		out.HomeVolumeMode = &cp
	}

	if in.RunnerImage != nil {
		cp := in.RunnerImage.Clone()
		out.RunnerImage = &cp
	}

	if in.RCKubeImage != nil {
		cp := in.RCKubeImage.Clone()
		out.RCKubeImage = &cp
	}

	if in.LXCFSDir != nil {
		cp := in.LXCFSDir.Clone()
		out.LXCFSDir = &cp
	}

	if len(in.Features) > 0 {
		out.Features = make(map[string]RolloutSpec[bool], len(in.Features))
		for k, v := range in.Features {
			out.Features[k] = v.Clone()
		}
	}

	return out
}

func mergeRollouts(dst *RolloutsConfig, src RolloutsConfig) {
	if src.HomeVolumeMode != nil {
		cp := src.HomeVolumeMode.Clone()
		dst.HomeVolumeMode = &cp
	}

	if src.RunnerImage != nil {
		cp := src.RunnerImage.Clone()
		dst.RunnerImage = &cp
	}

	if src.RCKubeImage != nil {
		cp := src.RCKubeImage.Clone()
		dst.RCKubeImage = &cp
	}

	if src.LXCFSDir != nil {
		cp := src.LXCFSDir.Clone()
		dst.LXCFSDir = &cp
	}

	if len(src.Features) > 0 {
		if dst.Features == nil {
			dst.Features = make(map[string]RolloutSpec[bool], len(src.Features))
		}

		for k, v := range src.Features {
			dst.Features[k] = v.Clone()
		}
	}
}

func matchesRule(namespaces, runtimeClasses []string, labels, annotations map[string]string, ctx EvalContext) bool {
	if !matchesAnyGlob(namespaces, ctx.Namespace) {
		return false
	}

	if !matchesAnyGlob(runtimeClasses, ctx.RuntimeClass) {
		return false
	}

	for k, want := range labels {
		if ctx.Labels[k] != want {
			return false
		}
	}

	for k, want := range annotations {
		if ctx.Annotations[k] != want {
			return false
		}
	}

	return true
}

func matchesAnyGlob(patterns []string, value string) bool {
	if len(patterns) == 0 {
		return true
	}

	for _, pattern := range patterns {
		ok, err := path.Match(pattern, value)
		if err == nil && ok {
			return true
		}
	}

	return false
}

func deterministicBucket(flagKey, bucketBy string, ctx EvalContext) int {
	selector, err := parseBucketBy(bucketBy)
	if err != nil {
		selector = bucketSelector{kind: bucketWorkspaceUID}
	}

	key := selector.resolve(ctx)

	h := fnv.New64a()
	_, _ = h.Write([]byte(flagKey))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(key))

	return int(h.Sum64() % 100)
}
