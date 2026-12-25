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

package devicewarmpoolctrl

import (
	"errors"
	"fmt"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// RuntimeResolvedPhase owns RuntimeResolved: it plans the warm replicas through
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

// Observe plans the pool's replicas through the shared
// RuntimeDefinition resolver, from the cache. A Device claims a warm Pod only
// when the Pod's pool key equals the key of its own plan, which carries the
// same Workspace Plan fingerprint, so the pool and its Devices share one
// plan.
func (p *RuntimeResolvedPhase) Observe(run *pass) (reconcilex.Observation, error) {
	if run.definition == nil {
		return reconcilex.Unhealthy(deviceobj.ReasonDefinitionNotFound, "DeviceDefinition %q not found", run.Object().Spec.DefinitionRef.Name), nil
	}

	defs, err := run.List[configsv1alpha1.RuntimeDefinitionList]()
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("list RuntimeDefinitions: %w", err)
	}

	plan, err := deviceobj.PlanRuntime(p.config.Current(), managerconfig.DeviceInput{
		WarmPool:           run.Object(),
		Definition:         run.definition,
		RuntimeDefinitions: defs.Items,
		StaticRCKubeImage:  p.rcKubeImage,
	})
	if rejection, ok := errors.AsType[*deviceobj.Rejection](err); ok {
		return reconcilex.Unhealthy(rejection.Reason, "%s", rejection.Message), nil
	}

	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("plan warm replicas: %w", err)
	}

	run.plan = plan

	if applied := plan.Resolution.Plan.Applied; applied != nil {
		return reconcilex.Healthy(reasonResolved, "Warm Pods use RuntimeDefinition %q", applied.Name), nil
	}

	return reconcilex.Healthy(reasonResolved, "Warm Pods use the RuntimeClass preset"), nil
}
