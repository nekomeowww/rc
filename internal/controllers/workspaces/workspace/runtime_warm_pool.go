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
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// ClaimWarmPodPhase is the ClaimWarmPod housekeeping phase: it adopts a
// warm pool Pod and its Home PVC.
type ClaimWarmPodPhase struct{}

// NewClaimWarmPodPhaseParams are the dependencies of ClaimWarmPodPhase: it has none.
type NewClaimWarmPodPhaseParams struct{}

// NewClaimWarmPodPhase returns the constructor of ClaimWarmPodPhase.
func NewClaimWarmPodPhase() func(NewClaimWarmPodPhaseParams) (*ClaimWarmPodPhase, error) {
	return func(NewClaimWarmPodPhaseParams) (*ClaimWarmPodPhase, error) {
		return &ClaimWarmPodPhase{}, nil
	}
}

// Act adopts a warm pool Pod and its Home PVC for a Workspace that
// has neither a runtime Pod nor a Home PVC, and records the claim in the
// pass state. It writes no status field.
func (p *ClaimWarmPodPhase) Act(state *workspaceState) (reconcilex.Observation, error) {
	raw := state.raw()
	if !state.planned || state.ws.DesiredSuspended() || state.ws.Pod != nil || state.ws.Home != nil || raw.Status.PodName != "" {
		return reconcilex.Observation{}, nil
	}

	claim, err := state.ws.TryClaimWarmPoolPod(state, childAccess{state.workspacePass})
	if err != nil || claim == nil {
		return reconcilex.Observation{}, err
	}

	// The Observe steps of StorageReady and RuntimeReady publish the claim to
	// status: they own status.homeVolumeClaimName, podName, runtimeImage,
	// and runtime.
	state.warmClaim = claim

	return reconcilex.Observation{}, nil
}
