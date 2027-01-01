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
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/samber/lo"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"golang.org/x/exp/collection/set"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/pkg/cfval"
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
	// RolloutFlagArchiveFormat controls the home-volume archive format
	// ("kopia", "ext4-block", or "volume-snapshot").
	RolloutFlagArchiveFormat RolloutFlagKey = "archiveFormat"
	// RolloutFlagArchiveAfterSuspended controls the default idle delay after
	// suspend before archiving a Workspace home volume.
	RolloutFlagArchiveAfterSuspended RolloutFlagKey = "archiveAfterSuspended"
	// RolloutFeatureDockerLazy is the boolean feature flag key under
	// rollouts.features for lazy Docker sidecar startup.
	RolloutFeatureDockerLazy RolloutFlagKey = "dockerLazy"

	rolloutFeaturePrefix = "features."
	rolloutRuleDefault   = cfval.DefaultRule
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
	OS                corev1.OSName
	Namespace         string
	Name              string
	UID               string
	RuntimeClass      string
	Labels            map[string]string
	Annotations       map[string]string
	HasGPU            bool
	HasResourceClaims bool
}

// RolloutRule matches a cohort of Workspaces and optionally samples by
// deterministic percentage.
type RolloutRule[T any] struct {
	RuleMatcher

	Value T `json:"value"`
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
	HomeVolumeMode          *RolloutSpec[string]          `json:"homeVolumeMode,omitempty"          rollout:"notblank,validateVolumeModeValue"`
	RunnerImage             *RolloutSpec[string]          `json:"runnerImage,omitempty"             rollout:"notblank"`
	RCKubeImage             *RolloutSpec[string]          `json:"rcKubeImage,omitempty"             rollout:"notblank"`
	LXCFSDir                *RolloutSpec[string]          `json:"lxcfsDir,omitempty"                rollout:",validateOptionalAbsPath"`
	DockerDinDImage         *RolloutSpec[string]          `json:"dockerDinDImage,omitempty"         rollout:"notblank"`
	DockerStorageVolumeMode *RolloutSpec[string]          `json:"dockerStorageVolumeMode,omitempty" rollout:"notblank,validateDockerVolumeModeValue"`
	ArchiveKopiaImage       *RolloutSpec[string]          `json:"archiveKopiaImage,omitempty"       rollout:"notblank"`
	ArchiveRestoreParallel  *RolloutSpec[int]             `json:"archiveRestoreParallel,omitempty"  rollout:",validatePositiveInt"`
	ArchiveRestoreMode      *RolloutSpec[string]          `json:"archiveRestoreMode,omitempty"      rollout:"notblank,validateArchiveRestoreModeValue"`
	ArchiveFormat           *RolloutSpec[string]          `json:"archiveFormat,omitempty"           rollout:"notblank,validateArchiveFormatValue"`
	ArchiveAfterSuspended   *RolloutSpec[metav1.Duration] `json:"archiveAfterSuspended,omitempty"   rollout:",validateNonNegativeDuration"`
	Features                map[string]RolloutSpec[bool]  `json:"features,omitempty"                rollout:"-"`
}

// RolloutEvaluation records a single evaluated rollout flag for metrics export.
type RolloutEvaluation struct {
	Flag    string
	Rule    string
	Variant string
}

// ResolvedRollouts captures all rollout decisions evaluated for one Workspace.
type ResolvedRollouts struct {
	HomeVolumeMode          cfval.Field[string]
	RunnerImage             cfval.Field[string]
	RCKubeImage             cfval.Field[string]
	LXCFSDir                cfval.Field[string]
	DockerDinDImage         cfval.Field[string]
	DockerStorageVolumeMode cfval.Field[string]
	ArchiveKopiaImage       cfval.Field[string]
	ArchiveRestoreParallel  cfval.Field[int]
	ArchiveRestoreMode      cfval.Field[string]
	ArchiveFormat           cfval.Field[string]
	ArchiveAfterSuspended   cfval.Field[metav1.Duration]
	DockerLazy              cfval.Field[bool]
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
	errs := make(field.ErrorList, 0, len(s.Rules))

	names := make(set.Set[string], len(s.Rules))
	for i, rule := range s.Rules {
		errs = append(errs, rule.validate(fldPath.Child("rules").Index(i), names)...)
	}

	return errs
}

// Clone returns a deep copy of the RolloutSpec.
func (s RolloutSpec[T]) Clone() RolloutSpec[T] {
	var out RolloutSpec[T]
	if s.Default != nil {
		out.Default = new(*s.Default)
	}

	if s.Rules != nil {
		out.Rules = lo.Map(s.Rules, func(r RolloutRule[T], _ int) RolloutRule[T] {
			return RolloutRule[T]{
				RuleMatcher: r.clone(),
				Value:       r.Value,
			}
		})
	}

	return out
}

// Evaluate walks Rules in order and returns the first matching rule's value,
// or Default (or the zero value of T when Default is nil) when no rule matches.
func (s RolloutSpec[T]) Evaluate(flagKey string, ctx EvalContext) cfval.Field[T] {
	var zero T

	return s.EvaluateWithFallback(flagKey, zero, ctx)
}

// EvaluateWithFallback walks Rules in order and returns the first matching
// rule's value, Default when non-nil, or fallback when Default is omitted.
func (s RolloutSpec[T]) EvaluateWithFallback(flagKey string, fallback T, ctx EvalContext) cfval.Field[T] {
	return s.selectValue(flagKey, ctx).Or(cfval.Default(fallback))
}

// selectValue preserves omission until the owning field supplies its fallback.
func (s *RolloutSpec[T]) selectValue(flagKey string, ctx EvalContext) cfval.Field[T] {
	if s == nil {
		return cfval.Field[T]{}
	}

	// Keep every matching rule for attribution. Declaration order still selects
	// the first match, and only that match is emitted to rollout metrics.
	var candidates []cfval.Field[T]
	for _, rule := range s.Rules {
		if ok, bucket := rule.matchBucket(flagKey, ctx); ok {
			candidates = append(candidates, cfval.FromRollout(rule.Value, rule.Name, bucket))
		}
	}
	if s.Default != nil {
		candidates = append(candidates, cfval.FromRollout(*s.Default, "", -1))
	}

	return cfval.Coalesce(candidates...)
}

// Rollout matching and diagnostics share one evaluation of each configured field.
type rolloutRecorder struct {
	ctx         EvalContext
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
		rule += "=" + variant
	}

	r.active[flag] = rule
}

// Required strings inherit on an empty default in v1alpha1. LXCFSDir is
// optional and handles an explicit empty string separately to disable mounts.
func (r *rolloutRecorder) requiredString(key RolloutFlagKey, spec *RolloutSpec[string], dst *string, includeValue bool) cfval.Field[string] {
	base := cfval.Default(*dst).When(*dst != "")
	if spec == nil {
		return base
	}

	decision := spec.selectValue(string(key), r.ctx)
	decision = decision.When(strings.TrimSpace(decision.ToValue()) != "").Or(base)
	*dst = decision.ToValue()
	r.record(string(key), decision.MatchedRule(), *dst, decision.IsDefault(), includeValue)

	return decision
}

func (r *rolloutRecorder) optional[T any](key RolloutFlagKey, spec *RolloutSpec[T], dst **T, format func(T) string) cfval.Field[T] {
	base := cfval.FromPtr(*dst, cfval.SourceDefault)
	if spec == nil {
		return base
	}

	decision := spec.selectValue(string(key), r.ctx).Or(base)
	*dst = decision.ToPtr()
	r.record(string(key), decision.MatchedRule(), format(decision.ToValue()), decision.IsDefault(), true)

	return decision
}

// ResolveKopiaImage prefers the nested image over the legacy flat setting.
func (c StorageArchiveConfig) ResolveKopiaImage() string {
	if c.Kopia != nil && c.Kopia.Image != "" {
		return c.Kopia.Image
	}

	return c.KopiaImage
}

func (r *rolloutRecorder) kopiaImage(spec *RolloutSpec[string], archive *StorageArchiveConfig) cfval.Field[string] {
	image := archive.ResolveKopiaImage()
	decision := r.requiredString(RolloutFlagArchiveKopiaImage, spec, &image, false)
	if decision.Source() != cfval.SourceRollout {
		return decision
	}

	// Keep the legacy flat image and the nested Kopia image in sync on assignment.
	archive.KopiaImage = image
	if archive.Kopia != nil {
		archive.Kopia.Image = image
	}

	return decision
}

func (r *rolloutRecorder) lxcfsDir(spec *RolloutSpec[string], dst *string) cfval.Field[string] {
	if spec == nil {
		return cfval.Default(*dst)
	}

	const key = string(RolloutFlagLXCFSDir)

	decision := spec.EvaluateWithFallback(key, *dst, r.ctx)
	*dst = decision.ToValue()
	r.record(key, decision.MatchedRule(), cmp.Or(*dst, "disabled"), decision.IsDefault(), true)

	return decision
}

// ResolveForWorkspace evaluates all configured rollouts for a single Workspace
// and returns the effective ManagerConfig (for computing per-Workspace
// RuntimeConfigHash) together with the evaluated decisions and metric records.
func (c ManagerConfig) ResolveForWorkspace(ctx EvalContext) (ManagerConfig, ResolvedRollouts) {
	wsDefaults, matchedDefaultRules := c.Defaults.ResolveWorkspace(ctx)

	return c.ResolveForWorkspaceWithDefaults(ctx, wsDefaults, matchedDefaultRules)
}

// ResolveRolloutDefaults returns the effective manager settings before rollout
// rules run. Only this target's defaults belong in its RuntimeConfigHash.
func (c ManagerConfig) ResolveRolloutDefaults(ws WorkspaceDefaults) ManagerConfig {
	c.Defaults = DefaultsConfig{Workspace: ws}
	c.Runtime.RunnerImage = cmp.Or(ws.Image, c.Runtime.RunnerImage)

	return cloneManagerConfig(c)
}

// ResolveForWorkspaceWithDefaults evaluates all configured rollouts using
// pre-resolved WorkspaceDefaults and matched default rule names. Callers that
// compute effective RuntimeClass or Docker settings from post-defaults values
// resolve Defaults first against base target metadata, then pass the enriched
// EvalContext here so rollouts match post-defaults attributes.
func (c ManagerConfig) ResolveForWorkspaceWithDefaults(
	ctx EvalContext,
	wsDefaults WorkspaceDefaults,
	matchedDefaultRules []string,
) (ManagerConfig, ResolvedRollouts) {
	effective := c.ResolveRolloutDefaults(wsDefaults)

	rec := rolloutRecorder{ctx: ctx}
	if len(matchedDefaultRules) > 0 {
		names := strings.Join(matchedDefaultRules, ",")
		rec.record("defaults", names, names, false, false)
	}

	specs := c.Rollouts
	runtime, docker, archive := &effective.Runtime, &effective.Docker, &effective.StorageArchive
	// NOTICE: HomeVolumeMode intentionally evaluates into a local variable instead
	// of writing back to effective.Defaults.Workspace.Storage.VolumeMode.
	// Root cause: RuntimeConfigHash hashes effective.Defaults to find the
	// Workspaces a hot reload affects, whereas home PVC VolumeMode is
	// creation-bound and immutable once a Workspace's home PVC exists. Writing
	// the rollout back to effective would change RuntimeConfigHash on
	// homeVolumeMode ramps/toggles and enqueue every Workspace although
	// recreating their Pod cannot alter an existing PVC. Consumers read the decision from
	// ResolvedRollouts.HomeVolumeMode (surfaced via ResolvedHomeConfig.HomeVolumeMode);
	// WarmPool hashes it directly in WarmRuntimeHash so idle warm Pods recycle.
	// Reference: `docs/design/manager-configmap-rollouts-and-hardening-spec.md` (Section 4.3).
	mode := ptr.Deref(wsDefaults.Storage, StorageDefaults{}).VolumeMode

	var lazy *RolloutSpec[bool]
	if spec, ok := specs.Features[string(RolloutFeatureDockerLazy)]; ok {
		lazy = &spec
	}

	lazyKey := RolloutFlagKey(FeatureFlagKey(RolloutFeatureDockerLazy))

	result := ResolvedRollouts{
		WorkspaceDefaults:       wsDefaults,
		HomeVolumeMode:          rec.requiredString(RolloutFlagHomeVolumeMode, specs.HomeVolumeMode, &mode, true),
		RunnerImage:             rec.requiredString(RolloutFlagRunnerImage, specs.RunnerImage, &runtime.RunnerImage, false),
		RCKubeImage:             rec.requiredString(RolloutFlagRCKubeImage, specs.RCKubeImage, &runtime.RCKubeImage, false),
		LXCFSDir:                rec.lxcfsDir(specs.LXCFSDir, &runtime.LXCFSDir),
		DockerDinDImage:         rec.requiredString(RolloutFlagDockerDinDImage, specs.DockerDinDImage, &docker.DinDImage, false),
		DockerStorageVolumeMode: rec.requiredString(RolloutFlagDockerStorageVolumeMode, specs.DockerStorageVolumeMode, &docker.StorageVolumeMode, true),
		DockerLazy:              rec.optional(lazyKey, lazy, &docker.Lazy, strconv.FormatBool),
		ArchiveKopiaImage:       rec.kopiaImage(specs.ArchiveKopiaImage, archive),
		ArchiveRestoreMode:      rec.requiredString(RolloutFlagArchiveRestoreMode, specs.ArchiveRestoreMode, &archive.RestoreMode, true),
		ArchiveFormat:           rec.requiredString(RolloutFlagArchiveFormat, specs.ArchiveFormat, &archive.Format, true),
		ArchiveRestoreParallel:  rec.optional(RolloutFlagArchiveRestoreParallel, specs.ArchiveRestoreParallel, &archive.RestoreParallel, strconv.Itoa),
		ArchiveAfterSuspended:   rec.optional(RolloutFlagArchiveAfterSuspended, specs.ArchiveAfterSuspended, &archive.AfterSuspended, func(v metav1.Duration) string { return v.Duration.String() }),
	}
	result.ActiveDecisions = rec.active
	result.Evaluations = rec.evaluations

	return effective, result
}

// RolloutsHash returns a deterministic short hash of the RolloutsConfig so the
// reload hook can detect rollout-only changes and re-evaluate affected Workspaces.
func (c ManagerConfig) RolloutsHash() string {
	return shortJSONHash(c.Rollouts)
}

func validateRollouts(cfg RolloutsConfig, fldPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	for _, flag := range rolloutFields {
		errs = append(errs, flag.validate(&cfg, fldPath)...)
	}

	if len(cfg.Features) > 0 {
		fp := fldPath.Child("features")

		for name, spec := range cfg.Features {
			if constraints.Var(name, "notblank") != nil {
				errs = append(errs, field.Required(fp, "feature flag name must not be empty"))
				continue
			}

			errs = append(errs, spec.Validate(fp.Key(name))...)
		}
	}

	return errs
}

func validateOptionalAbsPath(fldPath *field.Path, value string) field.ErrorList {
	if value != "" && !path.IsAbs(value) {
		return field.ErrorList{field.Invalid(fldPath, value, "must be empty or an absolute path")}
	}

	return nil
}

func validatePositiveInt(fldPath *field.Path, value int) field.ErrorList {
	if constraints.Var(value, "gt=0") != nil {
		return field.ErrorList{field.Invalid(fldPath, value, "must be positive")}
	}

	return nil
}

func validateNonNegativeDuration(fldPath *field.Path, value metav1.Duration) field.ErrorList {
	if constraints.Var(value.Duration, "gte=0") != nil {
		return field.ErrorList{field.Invalid(fldPath, value.Duration.String(), "must be non-negative")}
	}

	return nil
}

func validateDockerVolumeModeValue(p *field.Path, value string) field.ErrorList {
	return validateOptionalEnum(p, value, DockerStorageVolumeModeFilesystem, DockerStorageVolumeModeBlock)
}

var (
	allowedArchiveFormats      = []string{ArchiveFormatKopia, ArchiveFormatExt4Block, ArchiveFormatVolumeSnapshot}
	allowedArchiveRestoreModes = []string{ArchiveRestoreModePod, ArchiveRestoreModeJob}
)

// ValidateArchiveFormat checks that value is empty or a supported storage archive format.
func ValidateArchiveFormat(value string) error {
	if value == "" || slices.Contains(allowedArchiveFormats, value) {
		return nil
	}

	return fmt.Errorf("must be %q, %q, or %q", ArchiveFormatKopia, ArchiveFormatExt4Block, ArchiveFormatVolumeSnapshot)
}

// ValidateArchiveRestoreMode checks that value is empty or a supported storage archive restore mode.
func ValidateArchiveRestoreMode(value string) error {
	if value == "" || slices.Contains(allowedArchiveRestoreModes, value) {
		return nil
	}

	return fmt.Errorf("must be %q or %q", ArchiveRestoreModePod, ArchiveRestoreModeJob)
}

// ValidateArchiveSessionDuration checks that dur is a whole-second duration
// within [MinArchiveSessionDuration, MaxArchiveSessionDuration].
func ValidateArchiveSessionDuration(dur time.Duration) error {
	if dur < MinArchiveSessionDuration || dur > MaxArchiveSessionDuration || dur%time.Second != 0 {
		return fmt.Errorf("must be a whole-second duration between %s and %s", MinArchiveSessionDuration, MaxArchiveSessionDuration)
	}

	return nil
}

func validateArchiveRestoreModeValue(p *field.Path, value string) field.ErrorList {
	return validateOptionalEnum(p, value, allowedArchiveRestoreModes...)
}

func validateArchiveFormatValue(p *field.Path, value string) field.ErrorList {
	return validateOptionalEnum(p, value, allowedArchiveFormats...)
}

func validateVolumeModeValue(p *field.Path, value string) field.ErrorList {
	return validateOptionalEnum(p, value, string(corev1.PersistentVolumeFilesystem), string(corev1.PersistentVolumeBlock))
}

func validateOptionalEnum(p *field.Path, value string, allowed ...string) field.ErrorList {
	if value == "" || slices.Contains(allowed, value) {
		return nil
	}

	return field.ErrorList{field.NotSupported(p, value, allowed)}
}

// Each rollout replaces its condition and value together. Feature keys are independent.
func resolveRollouts[S any](layers cfval.Resolver[S, RolloutsConfig]) RolloutsConfig {
	var out RolloutsConfig
	layers.ForEach(out.apply)

	return out
}

// DeepCopy detaches all typed rollout specifications and dynamic features.
func (c *RolloutsConfig) DeepCopy() *RolloutsConfig {
	if c == nil {
		return nil
	}

	out := new(RolloutsConfig)
	out.apply(*c, func(string) {})

	return out
}

func (out *RolloutsConfig) apply(src RolloutsConfig, record func(string)) {
	for _, flag := range rolloutFields {
		flag.merge(out, &src, record)
	}
	if src.Features != nil && out.Features == nil {
		out.Features = make(map[string]RolloutSpec[bool], len(src.Features))
	}

	for key, spec := range src.Features {
		out.Features[key] = spec.Clone()
		record("features." + key)
	}
}

// HasGlob reports whether pattern uses path.Match syntax, including the
// backslash escape, so a caller cannot look it up as a literal value. It
// matches the patterns MatchesAnyGlob accepts.
func HasGlob(pattern string) bool {
	return strings.ContainsAny(pattern, `*?[\`)
}

// MatchesAnyGlob reports whether value matches any path.Match glob in patterns.
// An empty pattern list matches all values.
func MatchesAnyGlob(value string, patterns []string) bool {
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
