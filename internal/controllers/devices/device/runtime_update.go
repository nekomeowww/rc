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

package devicectrl

import (
	"fmt"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// OutdatedPhase owns Outdated: drift between the Device Pod and the resolved
// runtime, and its replacement under ReplaceWhenIdle.
type OutdatedPhase struct {
	newLifecycleClient func(podIP, token string) (LifecycleClient, error)
}

// NewOutdatedPhaseParams are the dependencies of OutdatedPhase.
type NewOutdatedPhaseParams struct {
	// NewLifecycleClient opens the lifecycle client of a Device Pod.
	NewLifecycleClient func(podIP, token string) (LifecycleClient, error)
}

// NewOutdatedPhase returns the constructor of OutdatedPhase.
func NewOutdatedPhase() func(params NewOutdatedPhaseParams) (*OutdatedPhase, error) {
	return func(params NewOutdatedPhaseParams) (*OutdatedPhase, error) {
		return &OutdatedPhase{
			newLifecycleClient: params.NewLifecycleClient,
		}, nil
	}
}

// Observe reports whether the Device Pod runs an older Resolved
// Runtime than the one that resolves now (ADR 0016 update policy).
func (p *OutdatedPhase) Observe(run *pass) (reconcilex.Observation, error) {
	switch {
	case run.plan == nil:
		return reconcilex.Unknown(reasonRuntimeUnresolved, "The runtime is not resolved"), nil
	case run.pod == nil:
		return reconcilex.Healthy(reasonUpToDate, "No Device Pod runs"), nil
	}

	decision := run.plan.Resolution
	if !decision.Outdated() {
		return reconcilex.Healthy(reasonUpToDate, "The Device Pod runs the resolved runtime"), nil
	}

	recorded := run.Object().Status.Runtime
	next := decision.Runtime()

	policy := "it is replaced when the Device has no active streams"
	if decision.Action == runtimedefinition.ActionPin {
		policy = "the update policy is Pin, so it is kept until the Pod is created again"
	}

	return reconcilex.Unhealthy(
		deviceobj.ReasonRuntimeDefinitionAdvanced,
		"The Device Pod runs fingerprint %s; %s now resolves to fingerprint %s, and %s",
		recordedFingerprint(recorded),
		describeApplied(next.Definition),
		next.Fingerprint,
		policy,
	), nil
}

// Act deletes an Outdated Device Pod under ReplaceWhenIdle once
// the guest reports no active streams. The next pass creates the Pod again
// from the resolved plan and records its runtime. A Paused or booting Device
// is not replaced.
func (p *OutdatedPhase) Act(run *pass) (reconcilex.Observation, error) {
	dev := run.Object()

	if run.plan == nil ||
		run.pod == nil ||
		run.plan.Resolution.Action != runtimedefinition.ActionReplaceWhenIdle ||
		deviceobj.DesiredState(dev) != devicesv1alpha1.DeviceDesiredStateRunning ||
		dev.Status.Phase != devicesv1alpha1.DevicePhaseRunning ||
		run.guest == nil ||
		run.guest.GetActiveStreams() > 0 {
		return reconcilex.Observation{}, nil
	}

	run.stopGuest(run.pod, p.newLifecycleClient)

	err := run.Delete(run.pod)
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("delete Outdated Device Pod %s: %w", run.pod.Name, err)
	}

	return reconcilex.Unhealthy(
		deviceobj.ReasonRuntimeDefinitionAdvanced,
		"Replacing idle Device Pod %s with %s",
		run.pod.Name,
		describeApplied(run.plan.Resolution.Runtime().Definition),
	), nil
}

func recordedFingerprint(recorded *runtimedef.ResolvedRuntime) string {
	if recorded == nil || recorded.Fingerprint == "" {
		return "(none recorded)"
	}

	return recorded.Fingerprint
}
