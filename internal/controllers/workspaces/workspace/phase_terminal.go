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
	"errors"
	"fmt"
	"strings"

	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"

	corev1 "k8s.io/api/core/v1"

	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// RecoverTerminalRuntimePhase is the RecoverTerminalRuntime housekeeping
// phase: it replaces a runtime Pod that finished or failed.
type RecoverTerminalRuntimePhase struct {
	hotMounter *workspace.HotMounter
}

// NewRecoverTerminalRuntimePhaseParams are the dependencies of RecoverTerminalRuntimePhase.
type NewRecoverTerminalRuntimePhaseParams struct {
	// HotMounter runs the Worktree hot-mount helper Pods.
	HotMounter *workspace.HotMounter
}

// NewRecoverTerminalRuntimePhase returns the constructor of RecoverTerminalRuntimePhase.
func NewRecoverTerminalRuntimePhase() func(params NewRecoverTerminalRuntimePhaseParams) (*RecoverTerminalRuntimePhase, error) {
	return func(params NewRecoverTerminalRuntimePhaseParams) (*RecoverTerminalRuntimePhase, error) {
		if params.HotMounter == nil {
			return nil, errors.New("the RecoverTerminalRuntime phase needs HotMounter")
		}

		return &RecoverTerminalRuntimePhase{
			hotMounter: params.HotMounter,
		}, nil
	}
}

// Act diagnoses a runtime Pod that finished or failed and
// deletes it so RuntimeReady can start a replacement. It runs before the
// dependency checks matter, so a lost Worktree or Environment never hides a
// terminal runtime or blocks its cleanup.
//
// The diagnosis is the only record of why the Pod exited, so the deletion is
// a two-pass protocol: the first pass reports RuntimeReady=False with reason
// RuntimeTerminal, and a later pass that sees it persisted deletes the Pod.
func (p *RecoverTerminalRuntimePhase) Act(state *workspaceState) (reconcilex.Observation, error) {
	pod := state.ws.Pod
	if state.ws.DesiredSuspended() || !state.podOwned() || !conditions.IsPodTerminal(pod) {
		return reconcilex.Observation{}, nil
	}

	plan := workspaceobj.PlanTerminalRuntime(pod, workspaceexecs.HasActiveOnPod(state.execs, pod))
	state.terminal = plan

	if !plan.Replace {
		return reconcilex.Observation{}, nil
	}

	// Do not release write reservations until the old runtime AND every
	// helper have disappeared. Failed helpers require their existing node
	// cleanup Pods. Removing the mounts loses no diagnosis, so it starts in
	// the first pass.
	removed, err := p.hotMounter.RemoveAll(state, state.Kube().Client(), state.Kube().LiveReader(), state.raw(), state.cfg.HotMountImage)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if !removed {
		plan.Message += "; waiting for old Worktree mounts to unmount"
		return reconcilex.Observation{}, nil
	}

	recorded := state.recordedCondition(workspacesv1alpha1.WorkspaceConditionRuntimeReady)
	persisted := recorded != nil &&
		recorded.Reason == workspacesv1alpha1.WorkspaceReasonRuntimeTerminal &&
		strings.HasPrefix(recorded.Message, plan.Message)
	if !persisted {
		return reconcilex.Observation{}, nil
	}

	if pod.DeletionTimestamp.IsZero() {
		err = state.deletePod(pod)
		if err != nil {
			return reconcilex.Observation{}, fmt.Errorf("delete terminal Workspace runtime Pod: %w", err)
		}

		logf.FromContext(state).Info("Deleted terminal Workspace runtime Pod", "name", pod.Name)
	}

	return reconcilex.Observation{}, nil
}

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
