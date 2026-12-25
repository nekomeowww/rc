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
	"errors"
	"fmt"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// RuntimeResolvedPhase owns RuntimeResolved: it plans the Device runtime through
// the shared RuntimeDefinition resolver.
type RuntimeResolvedPhase struct {
	config      *managerconfig.Store
	rcKubeImage string
}

// NewRuntimeResolvedPhaseParams are the dependencies of RuntimeResolvedPhase.
type NewRuntimeResolvedPhaseParams struct {
	// Config is the hot-reloaded manager config the plan reads.
	Config *managerconfig.Store

	// RCKubeImage is the static rc-kube image of this manager build.
	RCKubeImage string
}

// NewRuntimeResolvedPhase returns the constructor of RuntimeResolvedPhase.
func NewRuntimeResolvedPhase() func(params NewRuntimeResolvedPhaseParams) (*RuntimeResolvedPhase, error) {
	return func(params NewRuntimeResolvedPhaseParams) (*RuntimeResolvedPhase, error) {
		return &RuntimeResolvedPhase{
			config:      params.Config,
			rcKubeImage: params.RCKubeImage,
		}, nil
	}
}

// Observe plans the Device's runtime in one pure pass: the
// DeviceDefinition merged with the Device, the single RuntimeDefinition that
// applies (ADR 0016), the gpu Feature when the Device asks for a GPU, and
// the change-safety Action against the Pod and the recorded Resolved
// Runtime. A spec that cannot be planned is an observation, not an error.
func (p *RuntimeResolvedPhase) Observe(run *pass) (reconcilex.Observation, error) {
	dev := run.Object()
	if run.definition == nil {
		// Not healthy, so the runner reports that it waits for
		// DefinitionResolved.
		return reconcilex.Unknown(reasonRuntimeUnresolved, "The DeviceDefinition is not resolved"), nil
	}

	defs, err := run.List[configsv1alpha1.RuntimeDefinitionList]()
	if err != nil {
		return reconcilex.Observation{}, err
	}

	current, deleted := deviceobj.NewCurrent(run.pod != nil, dev.Status.Runtime, defs.Items)

	plan, err := deviceobj.PlanRuntime(p.config.Current(), managerconfig.DeviceInput{
		Device:             dev,
		Definition:         run.definition,
		RuntimeDefinitions: defs.Items,
		StaticRCKubeImage:  p.rcKubeImage,
	}, deviceobj.WithCurrent(current))
	if rejection, ok := errors.AsType[*deviceobj.Rejection](err); ok {
		run.rejection = rejection

		return reconcilex.Unhealthy(rejection.Reason, "%s", rejection.Message), nil
	}

	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("plan Device runtime: %w", err)
	}

	run.plan = plan
	run.deletedDefinition = deleted

	dev.Status.Platform = run.definition.Spec.Platform
	dev.Status.DriverKind = plan.Driver.Kind()
	dev.Status.Model = plan.Model

	runtime := plan.Resolution.Runtime()
	if runtime.Definition == nil {
		return reconcilex.Healthy(reasonResolved, "Resolved the built-in preset of RuntimeClass %q", plan.RuntimeClassName.ToValue()), nil
	}

	return reconcilex.Healthy(
		reasonResolved,
		"Resolved RuntimeDefinition %q generation %d",
		runtime.Definition.Name,
		runtime.Definition.Generation,
	), nil
}
