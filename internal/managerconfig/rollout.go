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

	"cel.dev/cel-go/cel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
	// RolloutFlagDockerDinDImage controls the Docker-in-Docker sidecar image.
	RolloutFlagDockerDinDImage RolloutFlagKey = "dockerDinDImage"
	// RolloutFlagDockerStorageVolumeMode controls whether Docker storage uses
	// "filesystem" or "block".
	RolloutFlagDockerStorageVolumeMode RolloutFlagKey = "dockerStorageVolumeMode"
	// RolloutFlagArchiveKopiaImage controls the Kopia image used for home
	// volume snapshot archive and restore Jobs.
	RolloutFlagArchiveKopiaImage RolloutFlagKey = "archiveKopiaImage"
	// RolloutFlagArchiveRestoreParallel controls Kopia restore parallelism.
	RolloutFlagArchiveRestoreParallel RolloutFlagKey = "archiveRestoreParallel"
	// RolloutFlagArchiveRestoreMode controls whether S3 archive restores run
	// inside the waking runtime Pod ("pod") or a standalone runc Job ("job").
	RolloutFlagArchiveRestoreMode RolloutFlagKey = "archiveRestoreMode"
	// RolloutFlagArchiveFormat controls the S3 archive format ("kopia" or "ext4-block").
	RolloutFlagArchiveFormat RolloutFlagKey = "archiveFormat"
	// RolloutFlagArchiveAfterSuspended controls the default idle delay after
	// suspend before archiving a Workspace home volume.
	RolloutFlagArchiveAfterSuspended RolloutFlagKey = "archiveAfterSuspended"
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
	fallback := ctx.UID
	if fallback == "" {
		fallback = ctx.Namespace + "/" + ctx.Name
	}

	switch b.kind {
	case bucketWorkspaceUID:
		return fallback
	case bucketWorkspaceName:
		return ctx.Namespace + "/" + ctx.Name
	case bucketNamespace:
		return ctx.Namespace
	case bucketLabel:
		if v := ctx.Labels[b.key]; v != "" {
			return v
		}

		return fallback
	case bucketAnnotation:
		if v := ctx.Annotations[b.key]; v != "" {
			return v
		}

		return fallback
	default:
		return fallback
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
	// When is an optional CEL boolean expression evaluated against workspace
	// (with fields namespace, name, uid, runtimeClass, labels, annotations) and
	// top-level shorthands name, uid, runtimeClass, labels, annotations (ANDed
	// with structured matchers above).
	When string `json:"when,omitempty"`
	// Percentage in [0, 100]. Nil means 100% of matching targets.
	Percentage *int `json:"percentage,omitempty"`
	// BucketBy selects the stable hash key parsed by parseBucketBy.
	BucketBy string `json:"bucketBy,omitempty"`
	Value    T      `json:"value"`

	compiledWhen cel.Program `json:"-"`
}

// RolloutSpec defines an ordered list of targeting/percentage rules with an
// optional fallback Default value. When Default is nil (omitted in YAML),
// evaluation falls back to the base ManagerConfig field.
type RolloutSpec[T any] struct {
	Default *T               `json:"default,omitempty"`
	Rules   []RolloutRule[T] `json:"rules,omitempty"`
}

// RolloutsConfig configures cohort-targeted and percentage-based progressive
// rollouts inside config.rc.ayaka.io/v1alpha1.
type RolloutsConfig struct {
	HomeVolumeMode          *RolloutSpec[string]          `json:"homeVolumeMode,omitempty"`
	RunnerImage             *RolloutSpec[string]          `json:"runnerImage,omitempty"`
	RCKubeImage             *RolloutSpec[string]          `json:"rcKubeImage,omitempty"`
	LXCFSDir                *RolloutSpec[string]          `json:"lxcfsDir,omitempty"`
	DockerDinDImage         *RolloutSpec[string]          `json:"dockerDinDImage,omitempty"`
	DockerStorageVolumeMode *RolloutSpec[string]          `json:"dockerStorageVolumeMode,omitempty"`
	ArchiveKopiaImage       *RolloutSpec[string]          `json:"archiveKopiaImage,omitempty"`
	ArchiveRestoreParallel  *RolloutSpec[int]             `json:"archiveRestoreParallel,omitempty"`
	ArchiveRestoreMode      *RolloutSpec[string]          `json:"archiveRestoreMode,omitempty"`
	ArchiveFormat           *RolloutSpec[string]          `json:"archiveFormat,omitempty"`
	ArchiveAfterSuspended   *RolloutSpec[metav1.Duration] `json:"archiveAfterSuspended,omitempty"`
	Features                map[string]RolloutSpec[bool]  `json:"features,omitempty"`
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
	HomeVolumeMode          Decision[string]
	RunnerImage             Decision[string]
	RCKubeImage             Decision[string]
	LXCFSDir                Decision[string]
	DockerDinDImage         Decision[string]
	DockerStorageVolumeMode Decision[string]
	ArchiveKopiaImage       Decision[string]
	ArchiveRestoreParallel  Decision[int]
	ArchiveRestoreMode      Decision[string]
	ArchiveFormat           Decision[string]
	ArchiveAfterSuspended   Decision[metav1.Duration]
	DockerLazy              Decision[bool]
	WorkspaceDefaults       WorkspaceDefaults
	ActiveDecisions         map[string]string
	Evaluations             []RolloutEvaluation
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
		Default: clonePtr(s.Default),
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
// or Default (or the zero value of T when Default is nil) when no rule matches.
func (s RolloutSpec[T]) Evaluate(flagKey string, ctx EvalContext) Decision[T] {
	var zero T

	return s.EvaluateWithFallback(flagKey, zero, ctx)
}

func (r RolloutRule[T]) matches(ctx EvalContext) bool {
	if !matchesAnyGlob(r.MatchNamespaces, ctx.Namespace) {
		return false
	}

	if !matchesAnyGlob(r.MatchRuntimeClasses, ctx.RuntimeClass) {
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

	return evalWhenExpression(r.compiledWhen, r.When, ctx)
}

// EvaluateWithFallback walks Rules in order and returns the first matching
// rule's value, Default when non-nil, or fallback when Default is omitted.
func (s RolloutSpec[T]) EvaluateWithFallback(flagKey string, fallback T, ctx EvalContext) Decision[T] {
	for _, rule := range s.Rules {
		if !rule.matches(ctx) {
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

	if s.Default != nil {
		return Decision[T]{Value: *s.Default, MatchedRule: rolloutRuleDefault, Bucket: -1}
	}

	return Decision[T]{Value: fallback, MatchedRule: rolloutRuleDefault, Bucket: -1}
}

// EvaluateString evaluates a string rollout flag against ctx, returning
// fallback when no rollout spec is configured or Default is omitted.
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
	case RolloutFlagDockerDinDImage:
		spec = c.Rollouts.DockerDinDImage
	case RolloutFlagDockerStorageVolumeMode:
		spec = c.Rollouts.DockerStorageVolumeMode
	case RolloutFlagArchiveKopiaImage:
		spec = c.Rollouts.ArchiveKopiaImage
	case RolloutFlagArchiveRestoreMode:
		spec = c.Rollouts.ArchiveRestoreMode
	case RolloutFlagArchiveFormat:
		spec = c.Rollouts.ArchiveFormat
	case RolloutFlagArchiveRestoreParallel, RolloutFlagArchiveAfterSuspended, RolloutFeatureDockerLazy:
		// Non-string rollout flags; evaluated via typed helpers.
	}

	if spec == nil {
		return Decision[string]{Value: fallback, MatchedRule: rolloutRuleDefault, Bucket: -1}
	}

	decision := spec.EvaluateWithFallback(string(flagKey), fallback, ctx)
	if !allowEmpty && strings.TrimSpace(decision.Value) == "" {
		decision.Value = fallback
	}

	return decision
}

// EvaluateBool evaluates a boolean feature flag under rollouts.features against
// ctx, returning fallback when the flag is not configured or Default is omitted.
func (c ManagerConfig) EvaluateBool(flagKey RolloutFlagKey, fallback bool, ctx EvalContext) Decision[bool] {
	rawName := strings.TrimPrefix(string(flagKey), rolloutFeaturePrefix)

	spec, ok := c.Rollouts.Features[rawName]
	if !ok {
		return Decision[bool]{Value: fallback, MatchedRule: rolloutRuleDefault, Bucket: -1}
	}

	return spec.EvaluateWithFallback(FeatureFlagKey(flagKey), fallback, ctx)
}

type rolloutRecorder struct {
	active      map[string]string
	evaluations []RolloutEvaluation
}

func (r *rolloutRecorder) record(flag, rule, variant string, isDefault, includeValue bool) {
	r.evaluations = append(r.evaluations, RolloutEvaluation{
		Flag:    flag,
		Rule:    rule,
		Variant: variant,
	})

	if isDefault || variant == "" {
		return
	}

	if r.active == nil {
		r.active = make(map[string]string)
	}

	if includeValue {
		r.active[flag] = formatRuleValue(rule, variant)
		return
	}

	r.active[flag] = rule
}

func (c ManagerConfig) applyStringRollout(
	flagKey RolloutFlagKey,
	configured bool,
	dst *string,
	ctx EvalContext,
	rec *rolloutRecorder,
	includeValue bool,
) Decision[string] {
	dec := c.EvaluateString(flagKey, *dst, ctx)
	if dec.Value != "" {
		*dst = dec.Value
	}

	if configured {
		rec.record(string(flagKey), dec.MatchedRule, dec.Value, dec.IsDefault(), includeValue)
	}

	return dec
}

// ResolveForWorkspace evaluates all configured rollouts for a single Workspace
// and returns the effective ManagerConfig (for computing per-Workspace
// RuntimeConfigHash) together with the evaluated decisions and metric records.
func (c ManagerConfig) ResolveForWorkspace(ctx EvalContext) (ManagerConfig, ResolvedRollouts) {
	effective := cloneConfig(c)

	var rec rolloutRecorder

	wsDefaults, matchedDefaultRules := c.Defaults.ResolveWorkspace(ctx)
	if wsDefaults.Image != "" {
		effective.Runtime.RunnerImage = wsDefaults.Image
	}

	if len(matchedDefaultRules) > 0 {
		rec.record("defaults", strings.Join(matchedDefaultRules, ","), strings.Join(matchedDefaultRules, ","), false, false)
	}

	defaultHomeVolumeMode := ""
	if wsDefaults.Storage != nil && wsDefaults.Storage.VolumeMode != "" {
		defaultHomeVolumeMode = wsDefaults.Storage.VolumeMode
	}

	homeVolumeMode := c.EvaluateString(RolloutFlagHomeVolumeMode, defaultHomeVolumeMode, ctx)
	if c.Rollouts.HomeVolumeMode != nil {
		rec.record(string(RolloutFlagHomeVolumeMode), homeVolumeMode.MatchedRule, homeVolumeMode.Value, homeVolumeMode.IsDefault(), true)
	}

	runnerImage := c.applyStringRollout(RolloutFlagRunnerImage, c.Rollouts.RunnerImage != nil, &effective.Runtime.RunnerImage, ctx, &rec, false)
	rcKubeImage := c.applyStringRollout(RolloutFlagRCKubeImage, c.Rollouts.RCKubeImage != nil, &effective.Runtime.RCKubeImage, ctx, &rec, false)

	lxcfsDir := c.EvaluateString(RolloutFlagLXCFSDir, effective.Runtime.LXCFSDir, ctx)
	if c.Rollouts.LXCFSDir != nil {
		effective.Runtime.LXCFSDir = lxcfsDir.Value

		variant := lxcfsDir.Value
		if variant == "" {
			variant = "disabled"
		}

		rec.record(string(RolloutFlagLXCFSDir), lxcfsDir.MatchedRule, variant, lxcfsDir.IsDefault(), true)
	}

	dockerDinDImage, dockerStorageVolumeMode, dockerLazy := c.resolveDockerRollouts(&effective.Docker, ctx, &rec)
	archiveDec := c.resolveArchiveRollouts(&effective.StorageArchive, ctx, &rec)

	return effective, ResolvedRollouts{
		HomeVolumeMode:          homeVolumeMode,
		RunnerImage:             runnerImage,
		RCKubeImage:             rcKubeImage,
		LXCFSDir:                lxcfsDir,
		DockerDinDImage:         dockerDinDImage,
		DockerStorageVolumeMode: dockerStorageVolumeMode,
		ArchiveKopiaImage:       archiveDec.kopiaImage,
		ArchiveRestoreParallel:  archiveDec.restoreParallel,
		ArchiveRestoreMode:      archiveDec.restoreMode,
		ArchiveFormat:           archiveDec.format,
		ArchiveAfterSuspended:   archiveDec.afterSuspended,
		DockerLazy:              dockerLazy,
		WorkspaceDefaults:       wsDefaults,
		ActiveDecisions:         rec.active,
		Evaluations:             rec.evaluations,
	}
}

func (c ManagerConfig) resolveDockerRollouts(
	dst *DockerConfig,
	ctx EvalContext,
	rec *rolloutRecorder,
) (Decision[string], Decision[string], Decision[bool]) {
	dindImage := c.applyStringRollout(RolloutFlagDockerDinDImage, c.Rollouts.DockerDinDImage != nil, &dst.DinDImage, ctx, rec, false)
	storageMode := c.applyStringRollout(RolloutFlagDockerStorageVolumeMode, c.Rollouts.DockerStorageVolumeMode != nil, &dst.StorageVolumeMode, ctx, rec, true)

	defaultLazy := false
	if dst.Lazy != nil {
		defaultLazy = *dst.Lazy
	}

	dockerLazy := c.EvaluateBool(RolloutFeatureDockerLazy, defaultLazy, ctx)
	if _, configured := c.Rollouts.Features[string(RolloutFeatureDockerLazy)]; configured {
		lazy := dockerLazy.Value
		dst.Lazy = &lazy

		rec.record(FeatureFlagKey(RolloutFeatureDockerLazy), dockerLazy.MatchedRule, strconv.FormatBool(dockerLazy.Value), dockerLazy.IsDefault(), true)
	}

	return dindImage, storageMode, dockerLazy
}

type archiveRolloutDecisions struct {
	kopiaImage      Decision[string]
	restoreParallel Decision[int]
	restoreMode     Decision[string]
	format          Decision[string]
	afterSuspended  Decision[metav1.Duration]
}

func (c ManagerConfig) resolveArchiveRollouts(
	dst *StorageArchiveConfig,
	ctx EvalContext,
	rec *rolloutRecorder,
) archiveRolloutDecisions {
	baseKopiaImage := dst.KopiaImage
	if dst.Kopia != nil && dst.Kopia.Image != "" {
		baseKopiaImage = dst.Kopia.Image
	}

	kopiaImage := c.applyStringRollout(RolloutFlagArchiveKopiaImage, c.Rollouts.ArchiveKopiaImage != nil, &baseKopiaImage, ctx, rec, false)
	if !kopiaImage.IsDefault() || c.Rollouts.ArchiveKopiaImage != nil {
		dst.KopiaImage = baseKopiaImage
		if dst.Kopia != nil {
			dst.Kopia.Image = baseKopiaImage
		}
	}

	restoreMode := c.applyStringRollout(RolloutFlagArchiveRestoreMode, c.Rollouts.ArchiveRestoreMode != nil, &dst.RestoreMode, ctx, rec, true)
	format := c.applyStringRollout(RolloutFlagArchiveFormat, c.Rollouts.ArchiveFormat != nil, &dst.Format, ctx, rec, true)

	defaultParallel := 0
	if dst.RestoreParallel != nil {
		defaultParallel = *dst.RestoreParallel
	}

	restoreParallel := Decision[int]{Value: defaultParallel, MatchedRule: rolloutRuleDefault, Bucket: -1}
	if c.Rollouts.ArchiveRestoreParallel != nil {
		restoreParallel = c.Rollouts.ArchiveRestoreParallel.EvaluateWithFallback(string(RolloutFlagArchiveRestoreParallel), defaultParallel, ctx)
		if restoreParallel.Value > 0 {
			val := restoreParallel.Value
			dst.RestoreParallel = &val
		}

		rec.record(string(RolloutFlagArchiveRestoreParallel), restoreParallel.MatchedRule, strconv.Itoa(restoreParallel.Value), restoreParallel.IsDefault(), true)
	}

	var defaultAfter metav1.Duration
	if dst.AfterSuspended != nil {
		defaultAfter = *dst.AfterSuspended
	}

	afterSuspended := Decision[metav1.Duration]{Value: defaultAfter, MatchedRule: rolloutRuleDefault, Bucket: -1}
	if c.Rollouts.ArchiveAfterSuspended != nil {
		afterSuspended = c.Rollouts.ArchiveAfterSuspended.EvaluateWithFallback(string(RolloutFlagArchiveAfterSuspended), defaultAfter, ctx)
		val := afterSuspended.Value
		dst.AfterSuspended = &val

		rec.record(string(RolloutFlagArchiveAfterSuspended), afterSuspended.MatchedRule, afterSuspended.Value.Duration.String(), afterSuspended.IsDefault(), true)
	}

	return archiveRolloutDecisions{
		kopiaImage:      kopiaImage,
		restoreParallel: restoreParallel,
		restoreMode:     restoreMode,
		format:          format,
		afterSuspended:  afterSuspended,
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

func validateRolloutValues[T any](
	spec *RolloutSpec[T],
	fldPath *field.Path,
	validateVal func(*field.Path, T) field.ErrorList,
) field.ErrorList {
	if spec == nil {
		return nil
	}

	errs := spec.Validate(fldPath)

	if spec.Default != nil {
		errs = append(errs, validateVal(fldPath.Child("default"), *spec.Default)...)
	}

	for i, r := range spec.Rules {
		errs = append(errs, validateVal(fldPath.Child("rules").Index(i).Child("value"), r.Value)...)
	}

	return errs
}

func validateRollouts(cfg RolloutsConfig, fldPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	errs = append(errs, validateRolloutValues(cfg.HomeVolumeMode, fldPath.Child("homeVolumeMode"), validateRequiredEnum(validateVolumeModeValue))...)
	errs = append(errs, validateNonEmptyStringRollout(cfg.RunnerImage, fldPath.Child("runnerImage"))...)
	errs = append(errs, validateNonEmptyStringRollout(cfg.RCKubeImage, fldPath.Child("rcKubeImage"))...)
	errs = append(errs, validateRolloutValues(cfg.LXCFSDir, fldPath.Child("lxcfsDir"), validateOptionalAbsPath)...)
	errs = append(errs, validateNonEmptyStringRollout(cfg.DockerDinDImage, fldPath.Child("dockerDinDImage"))...)
	errs = append(errs, validateRolloutValues(cfg.DockerStorageVolumeMode, fldPath.Child("dockerStorageVolumeMode"), validateRequiredEnum(validateDockerVolumeModeValue))...)
	errs = append(errs, validateNonEmptyStringRollout(cfg.ArchiveKopiaImage, fldPath.Child("archiveKopiaImage"))...)
	errs = append(errs, validateRolloutValues(cfg.ArchiveRestoreParallel, fldPath.Child("archiveRestoreParallel"), validatePositiveInt)...)
	errs = append(errs, validateRolloutValues(cfg.ArchiveRestoreMode, fldPath.Child("archiveRestoreMode"), validateRequiredEnum(validateArchiveRestoreModeValue))...)
	errs = append(errs, validateRolloutValues(cfg.ArchiveFormat, fldPath.Child("archiveFormat"), validateRequiredEnum(validateArchiveFormatValue))...)
	errs = append(errs, validateRolloutValues(cfg.ArchiveAfterSuspended, fldPath.Child("archiveAfterSuspended"), validateNonNegativeDuration)...)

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

func validateRequiredEnum(check func(*field.Path, string) field.ErrorList) func(*field.Path, string) field.ErrorList {
	return func(fldPath *field.Path, value string) field.ErrorList {
		if strings.TrimSpace(value) == "" {
			if strings.HasSuffix(fldPath.String(), ".default") {
				return nil
			}

			return field.ErrorList{field.Required(fldPath, "value is required")}
		}

		return check(fldPath, value)
	}
}

func validateOptionalAbsPath(fldPath *field.Path, value string) field.ErrorList {
	if value != "" && !path.IsAbs(value) {
		return field.ErrorList{field.Invalid(fldPath, value, "must be empty or an absolute path")}
	}

	return nil
}

func validatePositiveInt(fldPath *field.Path, value int) field.ErrorList {
	if value <= 0 {
		return field.ErrorList{field.Invalid(fldPath, value, "must be positive")}
	}

	return nil
}

func validateNonNegativeDuration(fldPath *field.Path, value metav1.Duration) field.ErrorList {
	if value.Duration < 0 {
		return field.ErrorList{field.Invalid(fldPath, value.Duration.String(), "must be non-negative")}
	}

	return nil
}

func validateNonEmptyStringRollout(spec *RolloutSpec[string], fldPath *field.Path) field.ErrorList {
	if spec == nil {
		return nil
	}

	errs := spec.Validate(fldPath)

	for i, r := range spec.Rules {
		if strings.TrimSpace(r.Value) == "" {
			errs = append(errs, field.Required(fldPath.Child("rules").Index(i).Child("value"), "value is required"))
		}
	}

	return errs
}

func validateDockerVolumeModeValue(fldPath *field.Path, value string) field.ErrorList {
	if value == "" ||
		value == DockerStorageVolumeModeFilesystem ||
		value == DockerStorageVolumeModeBlock {
		return nil
	}

	return field.ErrorList{
		field.NotSupported(fldPath, value, []string{
			DockerStorageVolumeModeFilesystem,
			DockerStorageVolumeModeBlock,
		}),
	}
}

func validateArchiveRestoreModeValue(fldPath *field.Path, value string) field.ErrorList {
	if value == "" ||
		value == ArchiveRestoreModePod ||
		value == ArchiveRestoreModeJob {
		return nil
	}

	return field.ErrorList{
		field.NotSupported(fldPath, value, []string{
			ArchiveRestoreModePod,
			ArchiveRestoreModeJob,
		}),
	}
}

func validateArchiveFormatValue(fldPath *field.Path, value string) field.ErrorList {
	if value == "" ||
		value == ArchiveFormatKopia ||
		value == ArchiveFormatExt4Block {
		return nil
	}

	return field.ErrorList{
		field.NotSupported(fldPath, value, []string{
			ArchiveFormatKopia,
			ArchiveFormatExt4Block,
		}),
	}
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

func cloneRolloutSpecPtr[T any](in *RolloutSpec[T]) *RolloutSpec[T] {
	if in == nil {
		return nil
	}

	cp := in.Clone()

	return &cp
}

func mergeRolloutSpecPtr[T any](dst **RolloutSpec[T], src *RolloutSpec[T]) {
	if src != nil {
		*dst = cloneRolloutSpecPtr(src)
	}
}

func cloneRollouts(in RolloutsConfig) RolloutsConfig {
	out := RolloutsConfig{
		HomeVolumeMode:          cloneRolloutSpecPtr(in.HomeVolumeMode),
		RunnerImage:             cloneRolloutSpecPtr(in.RunnerImage),
		RCKubeImage:             cloneRolloutSpecPtr(in.RCKubeImage),
		LXCFSDir:                cloneRolloutSpecPtr(in.LXCFSDir),
		DockerDinDImage:         cloneRolloutSpecPtr(in.DockerDinDImage),
		DockerStorageVolumeMode: cloneRolloutSpecPtr(in.DockerStorageVolumeMode),
		ArchiveKopiaImage:       cloneRolloutSpecPtr(in.ArchiveKopiaImage),
		ArchiveRestoreParallel:  cloneRolloutSpecPtr(in.ArchiveRestoreParallel),
		ArchiveRestoreMode:      cloneRolloutSpecPtr(in.ArchiveRestoreMode),
		ArchiveFormat:           cloneRolloutSpecPtr(in.ArchiveFormat),
		ArchiveAfterSuspended:   cloneRolloutSpecPtr(in.ArchiveAfterSuspended),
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
	mergeRolloutSpecPtr(&dst.HomeVolumeMode, src.HomeVolumeMode)
	mergeRolloutSpecPtr(&dst.RunnerImage, src.RunnerImage)
	mergeRolloutSpecPtr(&dst.RCKubeImage, src.RCKubeImage)
	mergeRolloutSpecPtr(&dst.LXCFSDir, src.LXCFSDir)
	mergeRolloutSpecPtr(&dst.DockerDinDImage, src.DockerDinDImage)
	mergeRolloutSpecPtr(&dst.DockerStorageVolumeMode, src.DockerStorageVolumeMode)
	mergeRolloutSpecPtr(&dst.ArchiveKopiaImage, src.ArchiveKopiaImage)
	mergeRolloutSpecPtr(&dst.ArchiveRestoreParallel, src.ArchiveRestoreParallel)
	mergeRolloutSpecPtr(&dst.ArchiveRestoreMode, src.ArchiveRestoreMode)
	mergeRolloutSpecPtr(&dst.ArchiveFormat, src.ArchiveFormat)
	mergeRolloutSpecPtr(&dst.ArchiveAfterSuspended, src.ArchiveAfterSuspended)

	if len(src.Features) > 0 {
		if dst.Features == nil {
			dst.Features = make(map[string]RolloutSpec[bool], len(src.Features))
		}

		for k, v := range src.Features {
			dst.Features[k] = v.Clone()
		}
	}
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
