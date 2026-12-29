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
	"time"

	"github.com/nekomeowww/rc/pkg/k8s/conditions"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/runtimepods"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

type workspacePass = reconcilex.Pass[*workspacesv1alpha1.Workspace]

// workspaceState is what the phases of one pass share. It is built from the
// cache; phases add what they plan and observe, in table order.
type workspaceState struct {
	*workspacePass

	ws  *workspace.Workspace
	cfg workspaceobj.ReconciledManagerConfig
	// timeouts are the lifecycle timeouts of the manager config this pass
	// read; Retention reads them.
	timeouts workspaceobj.LifecycleTimeouts

	// execs and processes are the Workspace's WorkspaceExecs from the cache.
	execs     []workspacesv1alpha1.WorkspaceExec
	processes workspaceexecs.ProcessSummary

	// planErr is why RuntimeResolved could not plan the Workspace. Phases
	// that need the plan check planned instead.
	planErr error
	planned bool
	// homeObserved reports that RuntimeResolved planned the platform and
	// loaded the Home PVC, even when it failed later (for example on Hold),
	// so StorageReady and MountsReady report what they observed.
	homeObserved bool
	// homeErr is the conflict found while resolving the Home PVC.
	homeErr error
	// warmClaim is the warm pool Pod adopted by this pass. Phases after the
	// adoption wait for the cache to show it; the Observe steps of
	// StorageReady and RuntimeReady publish it to status.
	warmClaim *workspace.WarmClaim
	// terminal is the diagnosis of a runtime Pod that finished or failed.
	terminal *workspaceobj.TerminalRuntimePlan
	// pendingReplacement names what changed when RuntimeReady keeps a busy
	// Pod that must be replaced once idle; Outdated reports it.
	pendingReplacement string
	// home is what StorageReady found about the Home PVC.
	home homeState
	// leaseExpiry is when the earliest executor lease expires, or zero.
	leaseExpiry time.Time
	// woken reports that ExecutorUseLeases set desiredState=Running in this
	// pass, so Retention does not decide on the suspension it just undid.
	woken bool
}

func (r *WorkspaceReconciler) newState(pass *workspacePass) (*workspaceState, error) {
	raw := pass.Object()

	cfg, err := r.resolveManagerConfig(pass, raw)
	if err != nil {
		return nil, fmt.Errorf("resolve manager config of Workspace: %w", err)
	}

	ws := workspace.New(raw)
	ws.Recorded = raw.Status.DeepCopy()

	ws.Pod, err = pass.Get[corev1.Pod](runtimepods.KeyOf(raw))
	if err != nil {
		return nil, fmt.Errorf("get Workspace runtime Pod: %w", err)
	}

	execs, err := workspaceexecs.FindManyInWorkspace(pass, pass.Kube().Client(), raw)
	if err != nil {
		return nil, fmt.Errorf("list Workspace processes: %w", err)
	}

	processes, err := workspaceexecs.SummarizeForWorkspace(pass, pass.Kube().Client(), raw)
	if err != nil {
		return nil, fmt.Errorf("summarize Workspace processes: %w", err)
	}

	return &workspaceState{
		workspacePass: pass,
		ws:            ws,
		cfg:           cfg,
		timeouts:      lifecycleTimeouts(r.Config),
		execs:         execs,
		processes:     processes,
	}, nil
}

// raw is the Workspace this pass reconciles. Its status is what the pass
// writes at its end.
func (s *workspaceState) raw() *workspacesv1alpha1.Workspace {
	return s.ws.Raw
}

func (s *workspaceState) active() bool {
	return s.processes.Active > 0
}

// recordedCondition returns the condition as it was persisted when the pass
// started.
func (s *workspaceState) recordedCondition(condType string) *metav1.Condition {
	return meta.FindStatusCondition(s.ws.Recorded.Conditions, condType)
}

// podOwned reports whether the cached runtime Pod exists and is controlled by
// the Workspace. A Pod found by name that the Workspace does not control is
// never used or deleted.
func (s *workspaceState) podOwned() bool {
	return s.ws.PodOwned()
}

// blocked maps a domain error to the observation it reports. A
// *conditions.BlockedError is a reason to report; any other error fails the
// pass.
//
// NOTICE: the requeue forwards the retry delay of the BlockFor call that built
// the error; that call states why no watch covers it.
func (s *workspaceState) blocked(err error) (reconcilex.Observation, error) {
	if blocker, ok := conditions.AsBlockedError(err); ok {
		if blocker.RetryAfter > 0 {
			s.RequeueAt(s.Now().Add(blocker.RetryAfter))
		}

		return reconcilex.Unhealthy(blocker.Reason, "%s", blocker.Message), nil
	}

	return reconcilex.Observation{}, err
}

// apiStatusError returns the API server's error inside err, so an admission
// message carries the server's words without the pass's wrapping.
func apiStatusError(err error) error {
	if statusErr, ok := errors.AsType[*apierrors.StatusError](err); ok {
		return statusErr
	}

	return err
}

// requeueAtDeadline asks for a pass at deadline when it is set.
//
// NOTICE: callers choose the deadline and state its reason at the call.
func (s *workspaceState) requeueAtDeadline(deadline time.Time) {
	if !deadline.IsZero() {
		s.RequeueAt(deadline)
	}
}

// deletePod deletes pod, with the UID precondition of Pass.Delete, and marks
// the in-memory copy terminating, so the later phases of this pass see the
// Pod stopping instead of acting on it.
func (s *workspaceState) deletePod(pod *corev1.Pod) error {
	err := s.Delete(pod)
	if err != nil {
		return err
	}

	if pod.DeletionTimestamp.IsZero() {
		now := metav1.NewTime(s.Now())
		pod.DeletionTimestamp = &now
	}

	return nil
}

// childAccess backs the domain helpers that write children of the Workspace
// with the pass: the warm pool claim (workspace.WarmPoolAccess), the hot
// mounts (workspace.ChildAccess), and the environments ConfigMap
// (workspace.ConfigMapAccess). Children it created or adopted are listed and
// read before the cache shows them.
type childAccess struct {
	pass *workspacePass
}

var (
	_ workspace.WarmPoolAccess  = childAccess{}
	_ workspace.ChildAccess     = childAccess{}
	_ workspace.ConfigMapAccess = childAccess{}
)

func (a childAccess) GetConfigMap(key client.ObjectKey) (*corev1.ConfigMap, error) {
	return a.pass.Get[corev1.ConfigMap](key)
}

func (a childAccess) ListPods(opts ...client.ListOption) ([]corev1.Pod, error) {
	list, err := a.pass.List[corev1.PodList](opts...)
	if err != nil {
		return nil, err
	}

	return list.Items, nil
}

func (a childAccess) GetClaimLive(key client.ObjectKey) (*corev1.PersistentVolumeClaim, error) {
	return a.pass.GetLive[corev1.PersistentVolumeClaim](key)
}

func (a childAccess) AdoptPod(pod *corev1.Pod, mutate func(*corev1.Pod)) error {
	return a.pass.Adopt(pod, mutate)
}

func (a childAccess) AdoptClaim(claim *corev1.PersistentVolumeClaim, mutate func(*corev1.PersistentVolumeClaim)) error {
	return a.pass.Adopt(claim, mutate)
}

func (a childAccess) Create(child client.Object) error {
	return a.pass.Create(child)
}

func (a childAccess) ApplyPodMetadata(actual, desired *corev1.Pod) error {
	_, err := a.pass.Apply(actual, desired)

	return err
}

func (a childAccess) Delete(child client.Object) error {
	return a.pass.Delete(child)
}
