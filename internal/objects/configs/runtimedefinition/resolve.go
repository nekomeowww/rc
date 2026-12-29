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

// Package runtimedefinition resolves exactly one RuntimeDefinition per
// workload into a plan, following ADR 0016
// (docs/adr/0016-resolve-one-runtime-definition-per-workload.md). The resolver
// is pure: it reads a Workload view, the RuntimeDefinitions, the built-in
// preset of the runtime build, the Feature Gate decisions, and what the
// workload recorded before, and returns a Decision. It does no I/O.
package runtimedefinition

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/util/validation/field"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"github.com/nekomeowww/rc/pkg/utils/digest"
)

// RendererVersion is part of every plan fingerprint.
//
// NOTICE: the fingerprint covers the plan, not the rendered Pod, so a change in
// how rc renders a Pod from a plan does not replace running Pods. Increase this
// on purpose when a rendering change must reach running Pods.
//
// Version 2: the Docker sidecar runs dockerd through rc-kube run and the
// docker Module (Pod Modules slice M3, decision R9), so running Docker Pods
// follow the update policy to get the Module report and the dockerd restart.
//
// Version 3: Device Pods run rc-kube run with the device Module instead of
// serve-device (Pod Modules slice M4), so running Device Pods follow the
// update policy and warm Device Pods of version 2 are recycled.
//
// Version 4: Feature renderers write the Pod Manifest and the Workspace
// runtime container runs rc-kube run --container=rc-kube instead of serve
// (Pod Modules slice M5), so running Workspace Pods follow the update policy
// and warm Pods of version 3, which carry no runtime manifest, are recycled.
//
// Version 5: the eager Docker sidecar runs `docker-init -- dockerd` instead
// of dockerd-entrypoint.sh, whose dind script can retry the cgroup v2
// nesting step forever, so running eager Docker Pods follow the update
// policy and warm Pods of version 4 are recycled.
//
// Version 6: Linux Workspace Pods, including warm Pods, receive Worktree hot
// mounts through the inline CSI bus of the rc node plugin instead of
// hostPath volumes (ADR 0018), so running Linux Workspace Pods follow the
// update policy and warm Pods of version 5, which have no bus, are recycled.
const RendererVersion = 6

// Rejection reasons.
const (
	ReasonDefinitionTie                = "RuntimeDefinitionTie"
	ReasonSchedulingConflict           = "RuntimeSchedulingConflict"
	ReasonIncompatibleCapabilities     = "IncompatibleRuntimeCapabilities"
	ReasonFeatureGateRefused           = "FeatureGateRefused"
	ReasonAppliedDefinitionUnavailable = "AppliedRuntimeDefinitionUnavailable"
)

// Input is everything one resolution reads.
type Input struct {
	Workload Workload
	// Preset is the built-in preset of the workload's runtime build, usually
	// runtimedef.ResolveDefault(Workload.RuntimeClassName). Fields the applied
	// definition leaves empty come only from it.
	Preset runtimedef.Definition
	// Definitions are all RuntimeDefinitions, accepted or not.
	Definitions []Definition
	// Gates are the Feature Gate decisions for this workload.
	Gates []Gate
	// Current is what the workload has now.
	Current Current
	// Settings are the JSON-encodable workload settings outside the
	// definition that its Pod still carries, such as the manager config
	// values the Feature renderers write into the Pod Manifest. They join
	// the plan fingerprint, so a change to them follows the update policy
	// like a definition change (decision R1 of the Pod Modules design). Nil
	// adds nothing to the fingerprint.
	Settings any
}

// Current is the workload's state that the change-safety rules read.
type Current struct {
	// HasPod reports whether the workload has a Pod now.
	HasPod bool
	// Recorded is the Resolved Runtime the workload recorded in status, or nil.
	Recorded *runtimedef.ResolvedRuntime
}

// Action is what the caller does with the workload's Pod.
type Action string

const (
	// ActionCreate: the workload has no Pod. Create one from Plan and record
	// Runtime().
	ActionCreate Action = "Create"
	// ActionAdopt: the workload has a Pod but no recorded fingerprint, for
	// example after a manager upgrade. Record Runtime() and keep the Pod. The
	// workload is not Outdated.
	ActionAdopt Action = "Adopt"
	// ActionKeep: the Pod runs the current plan. Record Runtime() when it
	// differs from the recorded one (for example a new winner with an equal
	// plan).
	ActionKeep Action = "Keep"
	// ActionReplaceWhenIdle: the plan changed. The workload is Outdated with
	// reason RuntimeDefinitionAdvanced; replace the Pod when it has no active
	// processes and record Runtime() then.
	ActionReplaceWhenIdle Action = "ReplaceWhenIdle"
	// ActionPin: the plan changed. The workload is Outdated and keeps its Pod
	// and recorded runtime until the Pod is recreated for another reason.
	ActionPin Action = "Pin"
	// ActionHold: resolution failed while the workload has a Pod.
	// RuntimeResolved=False with Rejection; keep the Pod and the recorded
	// runtime. Never fall back to another definition.
	ActionHold Action = "Hold"
	// ActionBlock: resolution failed and the workload has no Pod.
	// RuntimeResolved=False with Rejection; do not start a Pod.
	ActionBlock Action = "Block"
)

// Decision is the result of one resolution.
type Decision struct {
	Action Action
	// Plan is the plan resolved now. It is nil when Rejection is set.
	Plan *Plan
	// Rejection explains why resolution failed, for ActionHold and ActionBlock.
	Rejection *Rejection
	// Skipped lists the definitions that would select the workload but are not
	// accepted, sorted by name.
	Skipped []runtimedef.SkippedDefinition
	// Candidates names every accepted definition that selects the workload,
	// by priority (highest first), then by name. Only the first one applies;
	// more than one shows a workload that relied on stacking definitions.
	Candidates []string
}

// Resolved reports whether resolution produced a plan.
func (d Decision) Resolved() bool { return d.Rejection == nil }

// Outdated reports whether the workload's Pod runs a plan other than Plan.
func (d Decision) Outdated() bool {
	return d.Action == ActionReplaceWhenIdle || d.Action == ActionPin
}

// Runtime returns the Resolved Runtime summary of Plan for status.runtime, or
// nil when resolution failed. For an Outdated decision it describes the plan
// the replacement Pod will run, so record it only when that Pod is created.
func (d Decision) Runtime() *runtimedef.ResolvedRuntime {
	if d.Plan == nil {
		return nil
	}

	return &runtimedef.ResolvedRuntime{
		Definition:   d.Plan.Applied.DeepCopy(),
		Fingerprint:  d.Plan.Fingerprint,
		Features:     slices.Clone(d.Plan.Features),
		FeatureGates: slices.Clone(d.Plan.FeatureGates),
		Skipped:      slices.Clone(d.Skipped),
	}
}

// Plan is the resolved runtime of one workload.
type Plan struct {
	RuntimeClassName string
	// Applied is the applied definition, or nil when only the preset applies.
	Applied *runtimedef.AppliedDefinition
	// UpdatePolicy is the applied definition's policy; ReplaceWhenIdle when
	// only the preset applies.
	UpdatePolicy configsv1alpha1.RuntimeDefinitionUpdatePolicy
	// Definition holds the effective Capabilities (applied definition over the
	// preset) and the Pod requirements after merging with the workload.
	Definition runtimedef.Definition
	// Features lists each enabled Feature with its mode, sorted by name.
	Features []runtimedef.EnabledFeature
	// FeatureGates lists the gates the plan consulted, sorted.
	FeatureGates []string
	// Fingerprint identifies the plan. Equal plans have equal fingerprints.
	Fingerprint string
}

// FeatureMode returns the mode of an enabled Feature.
func (p *Plan) FeatureMode(feature runtimedef.Feature) (string, bool) {
	if p == nil {
		return "", false
	}

	enabled, ok := lo.Find(p.Features, func(f runtimedef.EnabledFeature) bool { return f.Name == feature })

	return enabled.Mode, ok
}

// Rejection is a failed resolution: a reason, the field path that caused it
// when there is one, and a message.
type Rejection struct {
	Reason  string
	Path    *field.Path
	Message string
}

// String returns the message prefixed with the field path.
func (r *Rejection) String() string {
	if r.Path == nil {
		return r.Message
	}

	return r.Path.String() + ": " + r.Message
}

// Resolve applies ADR 0016 to one workload: it selects the single winning
// definition, merges it with the preset and the workload, decides each
// requested Feature, and then applies the change-safety rules against
// Current.
func Resolve(in Input) Decision {
	ctx := evalContext(in.Workload)
	skipped := skippedDefinitions(in.Definitions, ctx)
	candidates := candidateDefinitions(in.Definitions, ctx)

	plan, rejection := resolvePlan(in, candidates)
	if rejection == nil {
		rejection = checkNoFallback(in.Definitions, in.Current.Recorded)
	}

	decision := Decision{
		Plan:       plan,
		Rejection:  rejection,
		Skipped:    skipped,
		Candidates: lo.Map(candidates, func(def *Definition, _ int) string { return def.Name }),
	}
	if rejection != nil {
		decision.Plan = nil
		decision.Action = lo.Ternary(in.Current.HasPod, ActionHold, ActionBlock)

		return decision
	}

	decision.Action = decideAction(in, plan)

	return decision
}

func evalContext(w Workload) managerconfig.EvalContext {
	return managerconfig.EvalContext{
		Namespace:         w.Namespace,
		Name:              w.Name,
		UID:               w.UID,
		RuntimeClass:      w.RuntimeClassName,
		Labels:            w.Labels,
		Annotations:       w.Annotations,
		HasGPU:            w.HasGPU,
		HasResourceClaims: w.HasResourceClaims,
	}
}

func skippedDefinitions(defs []Definition, ctx managerconfig.EvalContext) []runtimedef.SkippedDefinition {
	skipped := lo.FilterMap(defs, func(def Definition, _ int) (runtimedef.SkippedDefinition, bool) {
		if def.NotAccepted == "" || !def.Match.Matches(ctx) {
			return runtimedef.SkippedDefinition{}, false
		}

		return runtimedef.SkippedDefinition{Name: def.Name, Reason: def.NotAccepted}, true
	})
	slices.SortFunc(skipped, func(a, b runtimedef.SkippedDefinition) int { return cmp.Compare(a.Name, b.Name) })

	return skipped
}

// candidateDefinitions returns the accepted definitions that select the
// workload, by priority (highest first), then by name.
func candidateDefinitions(defs []Definition, ctx managerconfig.EvalContext) []*Definition {
	candidates := make([]*Definition, 0, len(defs))

	for i := range defs {
		def := &defs[i]
		if def.NotAccepted == "" && def.Match.Matches(ctx) {
			candidates = append(candidates, def)
		}
	}

	slices.SortFunc(candidates, func(a, b *Definition) int {
		return cmp.Or(cmp.Compare(b.Priority, a.Priority), cmp.Compare(a.Name, b.Name))
	})

	return candidates
}

func resolvePlan(in Input, candidates []*Definition) (*Plan, *Rejection) {
	winner, rejection := selectWinner(candidates)
	if rejection != nil {
		return nil, rejection
	}

	plan := &Plan{
		RuntimeClassName: in.Workload.RuntimeClassName,
		UpdatePolicy:     configsv1alpha1.RuntimeDefinitionUpdatePolicyReplaceWhenIdle,
	}
	source := fmt.Sprintf("the built-in preset for RuntimeClass %q", in.Workload.RuntimeClassName)

	var applied runtimedef.Definition
	if winner != nil {
		applied = winner.Spec
		plan.Applied = &runtimedef.AppliedDefinition{Name: winner.Name, UID: winner.UID, Generation: winner.Generation}
		plan.UpdatePolicy = winner.UpdatePolicy
		source = fmt.Sprintf("RuntimeDefinition %q", winner.Name)
	}

	effective := in.Preset.ApplyOverride(applied)

	pod, rejection := mergeScheduling(in.Workload, lo.FromPtr(effective.Pod), source)
	if rejection != nil {
		return nil, rejection
	}

	effective.Pod = pod
	plan.Definition = effective

	plan.Features, plan.FeatureGates, rejection = decideFeatures(in, &effective)
	if rejection != nil {
		return nil, rejection
	}

	fingerprint, err := digest.SHA256JSONHex(struct {
		RendererVersion  int
		RuntimeClassName string
		Definition       runtimedef.Definition
		Features         []runtimedef.EnabledFeature
		// Settings is omitted when nil, so workloads without settings keep
		// their fingerprint.
		Settings any `json:",omitempty"` //nolint:tagliatelle // the fingerprint keeps its Go field names
	}{
		RendererVersion:  RendererVersion,
		RuntimeClassName: plan.RuntimeClassName,
		Definition:       plan.Definition,
		Features:         plan.Features,
		Settings:         in.Settings,
	})
	if err != nil {
		// NOTICE: the plan holds only JSON-safe Kubernetes value types, so
		// encoding cannot fail; a failure here is a programming error.
		panic(fmt.Sprintf("encode runtime plan fingerprint: %v", err))
	}

	plan.Fingerprint = fingerprint

	return plan, nil
}

// selectWinner returns the candidate with the highest priority, nil when no
// definition selects the workload, or a rejection on a tie. candidates is
// sorted as candidateDefinitions sorts it.
func selectWinner(candidates []*Definition) (*Definition, *Rejection) {
	if len(candidates) == 0 {
		return nil, nil
	}

	top := lo.Filter(candidates, func(def *Definition, _ int) bool { return def.Priority == candidates[0].Priority })
	if len(top) == 1 {
		return top[0], nil
	}

	names := lo.Map(top, func(def *Definition, _ int) string { return fmt.Sprintf("%q", def.Name) })

	return nil, &Rejection{
		Reason:  ReasonDefinitionTie,
		Message: fmt.Sprintf("RuntimeDefinitions %s select this workload at the same priority %d; exactly one must have the highest priority", strings.Join(names, ", "), top[0].Priority),
	}
}

// checkNoFallback rejects when the recorded applied definition was deleted or
// is no longer accepted: the resolver never falls back to another candidate.
// A definition with the recorded name but another UID was deleted and created
// again, so it counts as deleted.
//
// NOTICE: ADR 0016 lets a workload without a Pod resolve again after its
// applied definition was deleted. The caller handles that case by passing no
// Recorded runtime (see workspaces.AppliedRuntimeDefinitionDeleted), so this
// check only sees a deleted definition while a Pod runs on it.
func checkNoFallback(defs []Definition, recorded *runtimedef.ResolvedRuntime) *Rejection {
	if recorded == nil || recorded.Definition == nil {
		return nil
	}

	applied := recorded.Definition
	name := applied.Name

	def, ok := lo.Find(defs, func(def Definition) bool { return applied.Identifies(def.Name, def.UID) })
	switch {
	case !ok:
		return &Rejection{
			Reason:  ReasonAppliedDefinitionUnavailable,
			Message: fmt.Sprintf("the applied RuntimeDefinition %q was deleted; rc does not fall back to another RuntimeDefinition", name),
		}
	case def.NotAccepted != "":
		return &Rejection{
			Reason:  ReasonAppliedDefinitionUnavailable,
			Message: fmt.Sprintf("the applied RuntimeDefinition %q is not accepted (%s); rc does not fall back to another RuntimeDefinition", name, def.NotAccepted),
		}
	}

	return nil
}

func decideAction(in Input, plan *Plan) Action {
	recorded := in.Current.Recorded

	switch {
	case !in.Current.HasPod:
		return ActionCreate
	case recorded == nil || recorded.Fingerprint == "":
		return ActionAdopt
	case recorded.Fingerprint == plan.Fingerprint:
		return ActionKeep
	}

	// Pin if either the previously applied or the newly applied definition pins.
	policy := plan.UpdatePolicy
	if recorded.Definition != nil && (plan.Applied == nil || !recorded.Definition.Identifies(plan.Applied.Name, plan.Applied.UID)) {
		previous, ok := lo.Find(in.Definitions, func(def Definition) bool { return recorded.Definition.Identifies(def.Name, def.UID) })
		if ok && previous.UpdatePolicy == configsv1alpha1.RuntimeDefinitionUpdatePolicyPin {
			policy = configsv1alpha1.RuntimeDefinitionUpdatePolicyPin
		}
	}

	if policy == configsv1alpha1.RuntimeDefinitionUpdatePolicyPin {
		return ActionPin
	}

	return ActionReplaceWhenIdle
}
