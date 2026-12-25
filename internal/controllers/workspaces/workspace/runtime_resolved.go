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

package workspacectrl

import (
	"fmt"
	"slices"
	"strings"

	"github.com/nekomeowww/rc/pkg/k8s/conditions"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/homeclaims"
	"github.com/nekomeowww/rc/internal/models/runtimedefinitions"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	reasonRuntimeResolved = "Resolved"

	eventReasonRuntimeDefinitionApplied  = "RuntimeDefinitionApplied"
	eventReasonRuntimeDefinitionSkipped  = "RuntimeDefinitionSkipped"
	eventReasonRuntimeDefinitionReplaced = "RuntimeDefinitionDeleted"
)

// RuntimeResolvedPhase owns RuntimeResolved: the plan of the platform, the
// Environments, and the RuntimeDefinition.
type RuntimeResolvedPhase struct{}

// NewRuntimeResolvedPhaseParams are the dependencies of RuntimeResolvedPhase: it has none.
type NewRuntimeResolvedPhaseParams struct{}

// NewRuntimeResolvedPhase returns the constructor of RuntimeResolvedPhase.
func NewRuntimeResolvedPhase() func(NewRuntimeResolvedPhaseParams) (*RuntimeResolvedPhase, error) {
	return func(NewRuntimeResolvedPhaseParams) (*RuntimeResolvedPhase, error) {
		return &RuntimeResolvedPhase{}, nil
	}
}

// Observe plans the Workspace from the cache: the platform,
// the Home PVC it already has, its Environments, and the RuntimeDefinition
// that applies. Every later phase reads the plan from the state.
func (p *RuntimeResolvedPhase) Observe(state *workspaceState) (reconcilex.Observation, error) {
	raw, gen := state.raw(), state.Generation()

	plan, err := workspaceobj.PlanPlatform(raw, state.cfg)
	state.ws.Plan = plan
	if plan != nil {
		plan.ObservedGeneration = gen
	}
	if err != nil {
		return state.planFailed(err)
	}

	if reason, message := workspaceobj.ValidateWorkspacePodMetadata(raw.Spec.PodMetadata); reason != "" {
		return state.planFailed(conditions.Block(reason, message))
	}

	err = state.loadHome()
	if err != nil {
		return reconcilex.Observation{}, err
	}
	if state.homeErr != nil {
		return state.planFailed(conditions.Block(workspacesv1alpha1.ReasonVolumeClaimConflict, state.homeErr.Error()))
	}

	state.homeObserved = true

	err = state.ws.ResolveEnvironments(state, state.Kube().Client())
	if err != nil {
		return state.planFailed(err)
	}

	defs, err := runtimedefinitions.FindAll(state, state.Kube().Client())
	if err != nil {
		return reconcilex.Observation{}, err
	}

	err = state.ws.ResolveRuntime(state, state.Kube().Client(), state.Kube().LiveReader())
	state.recordSkippedDefinitions(defs)
	if err != nil {
		return state.planFailed(err)
	}

	// ADR 0011: an image change never replaces a running Pod. The next Pod
	// starts on the desired image; status.runtimeImage moves when it is
	// created.
	if state.ws.Pod == nil && !state.ws.DesiredSuspended() && plan.ImageChangePending() {
		plan.Image = plan.DesiredImage
	}

	// The Home PVC records the revision and image a home was cloned from, so
	// it must be applied before the environments are pinned.
	err = state.ws.ApplyObservedHome()
	if err != nil {
		return state.planFailed(err)
	}

	raw.Status.Environments = plan.PinEnvironments(raw)
	state.planned = true

	return reconcilex.Healthy(reasonRuntimeResolved, "%s", describeRuntime(plan.RuntimeDef)), nil
}

// planFailed reports why the Workspace could not be planned. A reason is a
// RuntimeResolved=False observation; any other error fails the pass.
func (s *workspaceState) planFailed(err error) (reconcilex.Observation, error) {
	s.planErr = err

	return s.blocked(err)
}

// loadHome finds the Home PVC in the cache. A claim this controller created
// that the cache does not show yet comes from the pass's own records.
func (s *workspaceState) loadHome() error {
	ws := s.ws
	if !ws.UsesHomePVC() {
		ws.Home = nil
		ws.Plan.HomeClaimName = ""

		return nil
	}

	name, _, err := homeclaims.FindOneOf(s, s.Kube().Client(), ws.Raw)
	if err != nil {
		if volumeclaim.IsConflict(err) {
			s.homeErr = err
			return nil
		}

		return fmt.Errorf("get Workspace home PersistentVolumeClaim: %w", err)
	}

	var home *corev1.PersistentVolumeClaim
	if name != "" {
		home, err = s.Get[corev1.PersistentVolumeClaim](client.ObjectKey{Namespace: ws.Raw.Namespace, Name: name})
		if err != nil {
			return err
		}
	}

	// NOTICE: the read above may return a same-name claim that the cache
	// delivered after FindOneOf checked it, so the object used as Home is
	// checked again.
	var conflict error
	if home != nil {
		conflict = volumeclaim.CheckOwner(home, ws.Raw)
	}

	if volumeclaim.IsConflict(conflict) {
		s.homeErr = conflict
		return nil
	}

	ws.Home = home
	if home != nil || ws.Raw.Status.HomeVolumeClaimName != "" {
		ws.Plan.HomeClaimName = name
	}

	return nil
}

// decision is the resolver's decision for this pass, or nil before
// RuntimeResolved resolved a RuntimeDefinition.
func (s *workspaceState) decision() *runtimedefinition.Decision {
	if s.ws.Plan == nil || s.ws.Plan.RuntimeDef == nil {
		return nil
	}

	return &s.ws.Plan.RuntimeDef.Resolution
}

// recordSkippedDefinitions emits a Warning Event when the set of
// RuntimeDefinitions skipped for this Workspace changes, and one when the
// definition its last Pod ran on was deleted and the Workspace resolved
// again.
func (s *workspaceState) recordSkippedDefinitions(defs []configsv1alpha1.RuntimeDefinition) {
	decision := s.decision()
	if decision == nil {
		return
	}

	recorded := s.ws.Recorded.Runtime

	var recordedSkipped []runtimedef.SkippedDefinition
	if recorded != nil {
		recordedSkipped = recorded.Skipped
	}

	if len(decision.Skipped) > 0 && !slices.Equal(decision.Skipped, recordedSkipped) {
		names := lo.Map(decision.Skipped, func(skipped runtimedef.SkippedDefinition, _ int) string {
			return skipped.Name + " (" + skipped.Reason + ")"
		})
		s.Eventf(nil, corev1.EventTypeWarning, eventReasonRuntimeDefinitionSkipped, "ResolveRuntime",
			"Skipped RuntimeDefinitions that select this Workspace but are not accepted: %s", strings.Join(names, ", "))
	}

	// A Pod kept on its recorded runtime (Pin, Hold, or a replacement that
	// waits for idle) keeps its applied definition and fingerprint, but
	// status.runtime still lists what this pass skipped, so the Warning
	// above fires once per change.
	if current := s.raw().Status.Runtime; current != nil && !slices.Equal(decision.Skipped, current.Skipped) {
		updated := current.DeepCopy()
		updated.Skipped = slices.Clone(decision.Skipped)
		s.raw().Status.Runtime = updated
	}

	if s.ws.Pod == nil && workspaceobj.AppliedRuntimeDefinitionDeleted(recorded, defs) && decision.Resolved() {
		s.Eventf(nil, corev1.EventTypeWarning, eventReasonRuntimeDefinitionReplaced, "ResolveRuntime",
			"RuntimeDefinition %s that the last runtime Pod ran on was deleted; the next Pod runs on %s",
			recorded.Definition.Name, appliedName(decision.Runtime()))
	}
}

// recordRuntime sets status.runtime to the runtime the Pod runs and emits a
// Normal Event when the applied definition or the fingerprint changes.
func (s *workspaceState) recordRuntime(runtime *runtimedef.ResolvedRuntime) {
	raw := s.raw()
	previous := raw.Status.Runtime

	raw.Status.Runtime = runtime
	if runtime == nil || (previous != nil && previous.Fingerprint == runtime.Fingerprint && appliedName(previous) == appliedName(runtime)) {
		return
	}

	s.Eventf(nil, corev1.EventTypeNormal, eventReasonRuntimeDefinitionApplied, "ResolveRuntime",
		"Runtime Pod runs on %s with fingerprint %s", appliedName(runtime), runtime.Fingerprint)
}

func appliedName(runtime *runtimedef.ResolvedRuntime) string {
	if runtime == nil || runtime.Definition == nil {
		return "the built-in preset"
	}

	return "RuntimeDefinition " + runtime.Definition.Name
}

func describeRuntime(plan *workspaceobj.PlannedRuntimeDefinition) string {
	if plan == nil || plan.Resolution.Plan == nil {
		return "Workspace runtime is planned"
	}

	return "Workspace runtime resolves to " + appliedName(plan.Resolution.Runtime())
}
