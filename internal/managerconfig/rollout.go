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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

const (
	// RolloutFlagHomeVolumeMode controls the default home PVC VolumeMode
	// ("Filesystem" or "Block") when Workspace.Spec.Storage.VolumeMode is unset.
	RolloutFlagHomeVolumeMode = "homeVolumeMode"
	// RolloutFlagRunnerImage controls the default Linux runner image when
	// Workspace.Spec.Image is unset.
	RolloutFlagRunnerImage = "runnerImage"
	// RolloutFlagRCKubeImage controls the default rc-kube injector image.
	RolloutFlagRCKubeImage = "rcKubeImage"
	// RolloutFeatureDockerLazy is the boolean feature flag key under
	// rollouts.features for lazy Docker sidecar startup.
	RolloutFeatureDockerLazy = "dockerLazy"

	rolloutRuleDefault = "default"
)

// EvalContext carries the stable attributes of one Workspace for deterministic
// progressive rollout evaluation.
type EvalContext struct {
	Namespace   string
	Name        string
	UID         string
	Labels      map[string]string
	Annotations map[string]string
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
	Name             string            `json:"name"`
	MatchNamespaces  []string          `json:"matchNamespaces,omitempty"`
	MatchLabels      map[string]string `json:"matchLabels,omitempty"`
	MatchAnnotations map[string]string `json:"matchAnnotations,omitempty"`
	// Percentage in [0, 100]. Nil means 100% of matching targets.
	Percentage *int `json:"percentage,omitempty"`
	// BucketBy selects the stable hash key: "workspace.uid" (default),
	// "workspace.name", "namespace", "label:<key>", or "annotation:<key>".
	BucketBy string `json:"bucketBy,omitempty"`
	Value    T      `json:"value"`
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
	Features       map[string]RolloutSpec[bool] `json:"features,omitempty"`
}

// RolloutEvaluator is the narrow evaluation seam used by controllers so an
// external feature-flag backend (such as OpenFeature) can replace the built-in
// ConfigMap evaluator without changing controller call sites.
type RolloutEvaluator interface {
	EvaluateString(flagKey, fallback string, ctx EvalContext) Decision[string]
	EvaluateBool(flagKey string, fallback bool, ctx EvalContext) Decision[bool]
}

// ResolvedRollouts captures all rollout decisions evaluated for one Workspace.
type ResolvedRollouts struct {
	HomeVolumeMode  Decision[string]
	RunnerImage     Decision[string]
	RCKubeImage     Decision[string]
	DockerLazy      Decision[bool]
	ActiveDecisions map[string]string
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
		rp := fldPath.Child("rules").Index(i)
		if strings.TrimSpace(rule.Name) == "" {
			errs = append(errs, field.Required(rp.Child("name"), "rule name is required"))
		}

		if rule.Percentage != nil && (*rule.Percentage < 0 || *rule.Percentage > 100) {
			errs = append(errs, field.Invalid(rp.Child("percentage"), *rule.Percentage, "must be between 0 and 100"))
		}

		if !validBucketBy(rule.BucketBy) {
			errs = append(errs, field.Invalid(
				rp.Child("bucketBy"),
				rule.BucketBy,
				`must be one of "", "workspace.uid", "workspace.name", "namespace", "label:<key>", or "annotation:<key>"`,
			))
		}

		for j, pattern := range rule.MatchNamespaces {
			_, err := path.Match(pattern, "sample")
			if err != nil {
				errs = append(errs, field.Invalid(rp.Child("matchNamespaces").Index(j), pattern, fmt.Sprintf("invalid glob pattern: %v", err)))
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
				Name:             r.Name,
				MatchNamespaces:  slices.Clone(r.MatchNamespaces),
				MatchLabels:      maps.Clone(r.MatchLabels),
				MatchAnnotations: maps.Clone(r.MatchAnnotations),
				Percentage:       clonePtr(r.Percentage),
				BucketBy:         r.BucketBy,
				Value:            r.Value,
			}
		}
	}

	return out
}

// Evaluate walks Rules in order and returns the first matching rule's value,
// or Default when no rule matches.
func (s RolloutSpec[T]) Evaluate(flagKey string, ctx EvalContext) Decision[T] {
	for _, rule := range s.Rules {
		if !matchesRule(rule.MatchNamespaces, rule.MatchLabels, rule.MatchAnnotations, ctx) {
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
func (c ManagerConfig) EvaluateString(flagKey, fallback string, ctx EvalContext) Decision[string] {
	var spec *RolloutSpec[string]

	switch flagKey {
	case RolloutFlagHomeVolumeMode:
		spec = c.Rollouts.HomeVolumeMode
	case RolloutFlagRunnerImage:
		spec = c.Rollouts.RunnerImage
	case RolloutFlagRCKubeImage:
		spec = c.Rollouts.RCKubeImage
	}

	if spec == nil {
		return Decision[string]{Value: fallback, MatchedRule: rolloutRuleDefault, Bucket: -1}
	}

	decision := spec.Evaluate(flagKey, ctx)
	if strings.TrimSpace(decision.Value) == "" {
		decision.Value = fallback
	}

	return decision
}

// EvaluateBool evaluates a boolean feature flag under rollouts.features against
// ctx, returning fallback when the flag is not configured.
func (c ManagerConfig) EvaluateBool(flagKey string, fallback bool, ctx EvalContext) Decision[bool] {
	key := strings.TrimPrefix(flagKey, "features.")

	spec, ok := c.Rollouts.Features[key]
	if !ok {
		return Decision[bool]{Value: fallback, MatchedRule: rolloutRuleDefault, Bucket: -1}
	}

	return spec.Evaluate("features."+key, ctx)
}

// ResolveForWorkspace evaluates all configured rollouts for a single Workspace
// and returns the effective ManagerConfig (for computing per-Workspace
// RuntimeConfigHash) together with the evaluated decisions.
func (c ManagerConfig) ResolveForWorkspace(ctx EvalContext) (ManagerConfig, ResolvedRollouts) {
	effective := cloneConfig(c)

	homeVolumeMode := c.EvaluateString(RolloutFlagHomeVolumeMode, "", ctx)
	runnerImage := c.EvaluateString(RolloutFlagRunnerImage, effective.Runtime.RunnerImage, ctx)
	rcKubeImage := c.EvaluateString(RolloutFlagRCKubeImage, effective.Runtime.RCKubeImage, ctx)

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

	if c.Rollouts.Features != nil {
		if _, ok := c.Rollouts.Features[RolloutFeatureDockerLazy]; ok {
			lazy := dockerLazy.Value
			effective.Docker.Lazy = &lazy
		}
	}

	active := make(map[string]string)
	if !homeVolumeMode.IsDefault() && homeVolumeMode.Value != "" {
		active[RolloutFlagHomeVolumeMode] = homeVolumeMode.MatchedRule + "=" + homeVolumeMode.Value
	}

	if !runnerImage.IsDefault() && runnerImage.Value != "" {
		active[RolloutFlagRunnerImage] = runnerImage.MatchedRule
	}

	if !rcKubeImage.IsDefault() && rcKubeImage.Value != "" {
		active[RolloutFlagRCKubeImage] = rcKubeImage.MatchedRule
	}

	if !dockerLazy.IsDefault() {
		active["features."+RolloutFeatureDockerLazy] = dockerLazy.MatchedRule + "=" + strconv.FormatBool(dockerLazy.Value)
	}

	if len(active) == 0 {
		active = nil
	}

	return effective, ResolvedRollouts{
		HomeVolumeMode:  homeVolumeMode,
		RunnerImage:     runnerImage,
		RCKubeImage:     rcKubeImage,
		DockerLazy:      dockerLazy,
		ActiveDecisions: active,
	}
}

// RolloutsHash returns a deterministic short hash of the RolloutsConfig so the
// reload hook can detect rollout-only changes and re-evaluate affected Workspaces.
func (c ManagerConfig) RolloutsHash() string {
	payload, err := json.Marshal(c.Rollouts)
	if err != nil {
		return ""
	}

	sum := sha256.Sum256(payload)

	return hex.EncodeToString(sum[:8])
}

func validateRollouts(cfg RolloutsConfig, fldPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	if cfg.HomeVolumeMode != nil {
		hp := fldPath.Child("homeVolumeMode")
		errs = append(errs, cfg.HomeVolumeMode.Validate(hp)...)
		errs = append(errs, validateVolumeModeValue(hp.Child("default"), cfg.HomeVolumeMode.Default)...)

		for i, r := range cfg.HomeVolumeMode.Rules {
			if strings.TrimSpace(r.Value) == "" {
				errs = append(errs, field.Required(hp.Child("rules").Index(i).Child("value"), "value is required"))
				continue
			}

			errs = append(errs, validateVolumeModeValue(hp.Child("rules").Index(i).Child("value"), r.Value)...)
		}
	}

	if cfg.RunnerImage != nil {
		rp := fldPath.Child("runnerImage")
		errs = append(errs, cfg.RunnerImage.Validate(rp)...)

		for i, r := range cfg.RunnerImage.Rules {
			if strings.TrimSpace(r.Value) == "" {
				errs = append(errs, field.Required(rp.Child("rules").Index(i).Child("value"), "value is required"))
			}
		}
	}

	if cfg.RCKubeImage != nil {
		kp := fldPath.Child("rcKubeImage")
		errs = append(errs, cfg.RCKubeImage.Validate(kp)...)

		for i, r := range cfg.RCKubeImage.Rules {
			if strings.TrimSpace(r.Value) == "" {
				errs = append(errs, field.Required(kp.Child("rules").Index(i).Child("value"), "value is required"))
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

func validBucketBy(bucketBy string) bool {
	switch {
	case bucketBy == "",
		bucketBy == "workspace.uid",
		bucketBy == "workspace.name",
		bucketBy == "namespace":
		return true
	case strings.HasPrefix(bucketBy, "label:"):
		return strings.TrimSpace(strings.TrimPrefix(bucketBy, "label:")) != ""
	case strings.HasPrefix(bucketBy, "annotation:"):
		return strings.TrimSpace(strings.TrimPrefix(bucketBy, "annotation:")) != ""
	default:
		return false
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

	if len(src.Features) > 0 {
		if dst.Features == nil {
			dst.Features = make(map[string]RolloutSpec[bool], len(src.Features))
		}

		for k, v := range src.Features {
			dst.Features[k] = v.Clone()
		}
	}
}

func matchesRule(namespaces []string, labels, annotations map[string]string, ctx EvalContext) bool {
	if len(namespaces) > 0 {
		matchedNS := false

		for _, pattern := range namespaces {
			ok, err := path.Match(pattern, ctx.Namespace)
			if err == nil && ok {
				matchedNS = true
				break
			}
		}

		if !matchedNS {
			return false
		}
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

func deterministicBucket(flagKey, bucketBy string, ctx EvalContext) int {
	key := resolveBucketKey(bucketBy, ctx)

	h := fnv.New64a()
	_, _ = h.Write([]byte(flagKey))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(key))

	return int(h.Sum64() % 100)
}

func resolveBucketKey(bucketBy string, ctx EvalContext) string {
	switch {
	case bucketBy == "" || bucketBy == "workspace.uid":
		if ctx.UID != "" {
			return ctx.UID
		}

		return ctx.Namespace + "/" + ctx.Name
	case bucketBy == "workspace.name":
		return ctx.Namespace + "/" + ctx.Name
	case bucketBy == "namespace":
		return ctx.Namespace
	case strings.HasPrefix(bucketBy, "label:"):
		return ctx.Labels[strings.TrimPrefix(bucketBy, "label:")]
	case strings.HasPrefix(bucketBy, "annotation:"):
		return ctx.Annotations[strings.TrimPrefix(bucketBy, "annotation:")]
	default:
		return ctx.UID
	}
}
