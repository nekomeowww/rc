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
	"strconv"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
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
	// RolloutFlagArchiveFormat controls the S3 archive format ("kopia" or "ext4-block").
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

	names := make(map[string]struct{}, len(s.Rules))
	for i, rule := range s.Rules {
		errs = append(errs, rule.validate(fldPath.Child("rules").Index(i), names)...)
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
				RuleMatcher: r.clone(),
				Value:       r.Value,
			}
		}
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
	effective := cloneConfig(c)
	effective.Defaults = DefaultsConfig{Workspace: ws}
	effective.Runtime.RunnerImage = cmp.Or(ws.Image, c.Runtime.RunnerImage)

	return effective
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
	result := ResolvedRollouts{WorkspaceDefaults: wsDefaults}

	mode := ptr.Deref(wsDefaults.Storage, StorageDefaults{}).VolumeMode
	result.HomeVolumeMode = rec.requiredString(RolloutFlagHomeVolumeMode, specs.HomeVolumeMode, &mode, true)
	result.RunnerImage = rec.requiredString(RolloutFlagRunnerImage, specs.RunnerImage, &runtime.RunnerImage, false)
	result.RCKubeImage = rec.requiredString(RolloutFlagRCKubeImage, specs.RCKubeImage, &runtime.RCKubeImage, false)

	result.LXCFSDir = specs.LXCFSDir.selectValue(string(RolloutFlagLXCFSDir), ctx).Or(cfval.Default(runtime.LXCFSDir))
	if specs.LXCFSDir != nil {
		runtime.LXCFSDir = result.LXCFSDir.ToValue()
		rec.record(string(RolloutFlagLXCFSDir), result.LXCFSDir.MatchedRule(), cmp.Or(runtime.LXCFSDir, "disabled"), result.LXCFSDir.IsDefault(), true)
	}

	result.DockerDinDImage = rec.requiredString(RolloutFlagDockerDinDImage, specs.DockerDinDImage, &docker.DinDImage, false)
	result.DockerStorageVolumeMode = rec.requiredString(RolloutFlagDockerStorageVolumeMode, specs.DockerStorageVolumeMode, &docker.StorageVolumeMode, true)
	result.DockerLazy = cfval.FromPtr(docker.Lazy, cfval.SourceDefault)
	if lazy, ok := specs.Features[string(RolloutFeatureDockerLazy)]; ok {
		result.DockerLazy = rec.optional(RolloutFlagKey(FeatureFlagKey(RolloutFeatureDockerLazy)), &lazy, &docker.Lazy, strconv.FormatBool)
	}

	// Keep the legacy flat image and the nested Kopia image in sync on assignment.
	image := archive.KopiaImage
	if archive.Kopia != nil {
		image = cmp.Or(archive.Kopia.Image, image)
	}

	result.ArchiveKopiaImage = rec.requiredString(RolloutFlagArchiveKopiaImage, specs.ArchiveKopiaImage, &image, false)
	if result.ArchiveKopiaImage.Source() == cfval.SourceRollout {
		archive.KopiaImage = image
		if archive.Kopia != nil {
			archive.Kopia.Image = image
		}
	}

	result.ArchiveRestoreMode = rec.requiredString(RolloutFlagArchiveRestoreMode, specs.ArchiveRestoreMode, &archive.RestoreMode, true)
	result.ArchiveFormat = rec.requiredString(RolloutFlagArchiveFormat, specs.ArchiveFormat, &archive.Format, true)
	result.ArchiveRestoreParallel = rec.optional(RolloutFlagArchiveRestoreParallel, specs.ArchiveRestoreParallel, &archive.RestoreParallel, strconv.Itoa)
	result.ArchiveAfterSuspended = rec.optional(RolloutFlagArchiveAfterSuspended, specs.ArchiveAfterSuspended, &archive.AfterSuspended, func(v metav1.Duration) string { return v.Duration.String() })
	result.ActiveDecisions = rec.active
	result.Evaluations = rec.evaluations

	return effective, result
}

// RolloutsHash returns a deterministic short hash of the RolloutsConfig so the
// reload hook can detect rollout-only changes and re-evaluate affected Workspaces.
func (c ManagerConfig) RolloutsHash() string {
	return shortJSONHash(c.Rollouts)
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

func (o overlay) applyRollout[T any](key RolloutFlagKey, dst **RolloutSpec[T], src *RolloutSpec[T]) {
	if src != nil {
		*dst = new(src.Clone())

		o.record("rollouts." + string(key))
	}
}

func (o overlay) applyRollouts(dst *RolloutsConfig, src RolloutsConfig) {
	o.applyRollout(RolloutFlagHomeVolumeMode, &dst.HomeVolumeMode, src.HomeVolumeMode)
	o.applyRollout(RolloutFlagRunnerImage, &dst.RunnerImage, src.RunnerImage)
	o.applyRollout(RolloutFlagRCKubeImage, &dst.RCKubeImage, src.RCKubeImage)
	o.applyRollout(RolloutFlagLXCFSDir, &dst.LXCFSDir, src.LXCFSDir)
	o.applyRollout(RolloutFlagDockerDinDImage, &dst.DockerDinDImage, src.DockerDinDImage)
	o.applyRollout(RolloutFlagDockerStorageVolumeMode, &dst.DockerStorageVolumeMode, src.DockerStorageVolumeMode)
	o.applyRollout(RolloutFlagArchiveKopiaImage, &dst.ArchiveKopiaImage, src.ArchiveKopiaImage)
	o.applyRollout(RolloutFlagArchiveRestoreParallel, &dst.ArchiveRestoreParallel, src.ArchiveRestoreParallel)
	o.applyRollout(RolloutFlagArchiveRestoreMode, &dst.ArchiveRestoreMode, src.ArchiveRestoreMode)
	o.applyRollout(RolloutFlagArchiveFormat, &dst.ArchiveFormat, src.ArchiveFormat)
	o.applyRollout(RolloutFlagArchiveAfterSuspended, &dst.ArchiveAfterSuspended, src.ArchiveAfterSuspended)

	if len(src.Features) > 0 {
		if dst.Features == nil {
			dst.Features = make(map[string]RolloutSpec[bool], len(src.Features))
		}

		for k, v := range src.Features {
			dst.Features[k] = v.Clone()
			o.record("rollouts.features." + k)
		}
	}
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
