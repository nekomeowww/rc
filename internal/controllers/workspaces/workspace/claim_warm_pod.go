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
	corev1 "k8s.io/api/core/v1"

	"sigs.k8s.io/controller-runtime/pkg/client"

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
// has neither a runtime Pod nor a Home PVC.
func (p *ClaimWarmPodPhase) Act(state *workspaceState) (reconcilex.Observation, error) {
	raw := state.raw()
	if !state.planned || state.ws.DesiredSuspended() || state.ws.Pod != nil || state.ws.Home != nil || raw.Status.PodName != "" {
		return reconcilex.Observation{}, nil
	}

	claim, err := state.ws.TryClaimWarmPoolPod(state, warmPoolAccess{state.workspacePass})
	if err != nil || claim == nil {
		return reconcilex.Observation{}, err
	}

	state.warmClaim = claim
	raw.Status.PodName = claim.PodName
	raw.Status.HomeVolumeClaimName = claim.HomeClaimName
	if raw.Status.RuntimeImage == "" {
		raw.Status.RuntimeImage = state.ws.Plan.Image
	}

	if decision := state.decision(); decision != nil {
		state.recordRuntime(decision.Runtime())
	}

	return reconcilex.Observation{}, nil
}

// warmPoolAccess backs a warm pool claim with the pass, so Pods and PVCs the
// claim adopted are listed and read before the cache shows them.
type warmPoolAccess struct {
	pass *workspacePass
}

func (a warmPoolAccess) ListPods(opts ...client.ListOption) ([]corev1.Pod, error) {
	list, err := a.pass.List[corev1.PodList](opts...)
	if err != nil {
		return nil, err
	}

	return list.Items, nil
}

func (a warmPoolAccess) GetClaimLive(key client.ObjectKey) (*corev1.PersistentVolumeClaim, error) {
	return a.pass.GetLive[corev1.PersistentVolumeClaim](key)
}

func (a warmPoolAccess) AdoptPod(pod *corev1.Pod, mutate func(*corev1.Pod)) error {
	return a.pass.Adopt(pod, mutate)
}

func (a warmPoolAccess) AdoptClaim(claim *corev1.PersistentVolumeClaim, mutate func(*corev1.PersistentVolumeClaim)) error {
	return a.pass.Adopt(claim, mutate)
}
