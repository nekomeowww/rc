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

package warmpoolctrl

import (
	"fmt"

	"github.com/nekomeowww/rc/pkg/k8s/conditions"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// observeRuntimeResolved resolves the manager config of the pool and its
// Workspace Plan through the shared RuntimeDefinition resolver, from the
// cache. A Workspace that claims a warm Pod resolves its own plan and claims
// only when both keys match (WarmRuntimeHash), so a pool and its Workspaces
// share one plan and one fingerprint.
func observeRuntimeResolved(run *pass) (reconcilex.Observation, error) {
	pool := run.Object()

	target, err := run.r.Config.ResolveForWarmPool(run, pool, run.r.RolloutMetrics)
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("resolve manager config: %w", err)
	}

	run.cfg = workspaceobj.ReconcileHomeConfig(target, archiveobj.Config{})

	defs, err := run.List[configsv1alpha1.RuntimeDefinitionList]()
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("list RuntimeDefinitions: %w", err)
	}

	plan, err := workspaceobj.ResolveRuntimePlan(run.cfg.RuntimeInput(defs.Items))
	if blocked, ok := conditions.AsBlockedError(err); ok {
		// The shared home volume planner reports an unsupported volume mode
		// as blocked. It is a spec the runtime cannot serve, so it is
		// reported, not retried.
		return reconcilex.Unhealthy(blocked.Reason, "%s", blocked.Message), nil
	}

	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("plan warm pool runtime: %w", err)
	}

	if rejection := plan.Resolution.Rejection; rejection != nil {
		return reconcilex.Unhealthy(rejection.Reason, "%s", rejection.String()), nil
	}

	hash, err := workspaceobj.WarmPoolTemplateHash(pool, run.cfg, plan)
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("compute warm pool template hash: %w", err)
	}

	run.plan = plan
	run.templateHash = hash

	return reconcilex.Healthy(reasonResolved, "Warm Pods use %s", describeRuntime(plan)), nil
}

// describeRuntime names the applied RuntimeDefinition, or the RuntimeClass
// preset when none applies.
func describeRuntime(plan *workspaceobj.PlannedRuntimeDefinition) string {
	if applied := plan.Resolution.Plan.Applied; applied != nil {
		return fmt.Sprintf("RuntimeDefinition %q", applied.Name)
	}

	if plan.RuntimeClassName == "" {
		return "the default runtime"
	}

	return fmt.Sprintf("the %q RuntimeClass preset", plan.RuntimeClassName)
}
