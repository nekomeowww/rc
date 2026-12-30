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

package workspace

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"golang.org/x/exp/collection/set"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/clock"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/models/carrierpods"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const admissionSubjectHotMount = "hot-mount"

// ChildAccess lists, creates, patches, and deletes the Pods a Workspace
// controls, with the reads of the controller's own writes. The Workspace
// controller backs it with its reconcilex pass, so a carrier Pod one pass
// created is listed by the next pass before the cache shows it.
type ChildAccess interface {
	// ListPods lists Pods from the cache, including the Pods this controller
	// created and the cache does not show yet.
	ListPods(opts ...client.ListOption) ([]corev1.Pod, error)
	// Create makes the reconciled Workspace the controller owner of child and
	// creates it.
	Create(child client.Object) error
	// ApplyPodMetadata merges the labels and annotations of desired into
	// actual, a Pod the Workspace controls, and patches it with an
	// optimistic lock when they differ.
	ApplyPodMetadata(actual, desired *corev1.Pod) error
	// Delete deletes child with a UID precondition. A child that is already
	// gone is not an error.
	Delete(child client.Object) error
}

// HotMounter converges the Worktree hot mounts of a Linux Workspace
// (ADR 0018): the desired-mount annotation rc-node reads on the runtime
// Pod, and the carrier Pods that keep the hot-mounted PVCs staged on its
// node. It writes every carrier and the annotation through a ChildAccess.
//
// It exposes two lifecycle operations with distinct consistency guarantees:
//   - Sync reads the cache through ChildAccess and kube (no live read in a
//     steady state).
//   - RemoveAll reads the live APIReader, so Worktree holders are never
//     released while a carrier the cache misses still exists.
type HotMounter struct {
	admissionRetries *reconcilex.AdmissionRetries
}

// NewHotMounter constructs a HotMounter that backs off rejected carrier
// creates with admissionRetries, or with retries on clk when it is nil.
func NewHotMounter(clk clock.PassiveClock, admissionRetries *reconcilex.AdmissionRetries) *HotMounter {
	if admissionRetries == nil {
		admissionRetries = reconcilex.NewAdmissionRetries(reconcilex.WithAdmissionRetryClock(clk))
	}

	return &HotMounter{
		admissionRetries: admissionRetries,
	}
}

// HotMountTarget is the runtime a Sync converges.
type HotMountTarget struct {
	// Workspace owns the carriers.
	Workspace *workspacesv1alpha1.Workspace
	// RuntimePod receives the hot mounts. It may be nil while none exists.
	RuntimePod *corev1.Pod
	// Planned are the hot mounts of the Workspace Plan.
	Planned []workspaceobj.HotWorktreeMount
	// Active reports whether Workspace processes run.
	Active bool
	// CarrierImage is the rc-kube image the carriers run.
	CarrierImage string
}

// Sync converges the hot mounts of a running Linux Workspace from the cache.
// It writes the desired annotation on the runtime Pod, creates the carriers
// it needs, and deletes older carriers once the current ones run
// (make-before-break). It reads the state of each mount from the conditions
// rc-node writes on the runtime Pod. It returns nil once every planned mount
// is attached and every removed mount is released and held by no carrier,
// or a *conditions.BlockedError while they converge.
func (m *HotMounter) Sync(ctx context.Context, access ChildAccess, kube client.Reader, target HotMountTarget) error {
	ws, runtimePod := target.Workspace, target.RuntimePod

	if runtimePod == nil || !runtimePod.DeletionTimestamp.IsZero() || runtimePod.Spec.NodeName == "" {
		if len(target.Planned) == 0 {
			return nil
		}

		return conditions.Block(workspaceobj.ReasonStarting, "Workspace runtime Pod is starting")
	}

	if !metav1.IsControlledBy(runtimePod, ws) {
		return conditions.Block(workspaceobj.ReasonRuntimePodConflict, "Workspace runtime Pod "+runtimePod.Name+" is not owned by this Workspace")
	}

	current, err := hotmount.Decode(runtimePod.Annotations[hotmount.DesiredAnnotation])
	if err != nil {
		return conditions.Block(workspaceobj.ReasonHotMountConflict, "Workspace runtime Pod has an unreadable hot-mount annotation: "+err.Error())
	}

	carriers, err := access.ListPods(carrierpods.Of(ws)...)
	if err != nil {
		return fmt.Errorf("list hot-mount carrier Pods: %w", err)
	}

	if len(target.Planned) == 0 && len(current.Mounts) == 0 && len(carriers) == 0 {
		return nil
	}

	dedicated, err := dedicatedClaims(ctx, kube, ws.Namespace, target.Planned, current.Mounts)
	if err != nil {
		return err
	}

	plan := workspaceobj.PlanHotMounts(workspaceobj.HotMountInput{
		WorkspaceName: ws.Name,
		Planned:       target.Planned,
		Current:       current.Mounts,
		Conditions:    runtimePod.Status.Conditions,
		Active:        target.Active,
		Dedicated:     dedicated,
		CarrierVolume: carrierpods.VolumeName,
	})

	pendingCarrier, carrierErr := m.syncCarriers(access, ws, runtimePod, carriers, plan.Carriers, target.CarrierImage)

	// The annotation is written even when a carrier could not be created, so
	// a removed mount detaches without waiting for it. rc-node waits for a
	// carrier that does not run yet, and keeps a mount on the carrier that
	// holds it until then.
	err = applyDesiredMounts(access, runtimePod, plan.Desired)
	if carrierErr != nil {
		return carrierErr
	}

	if err != nil {
		return err
	}

	if plan.Blocked != nil {
		// A mount that waits to attach usually waits for its carrier, which
		// says why.
		if plan.Blocked.Reason == workspaceobj.ReasonMounting && pendingCarrier != nil {
			return pendingCarrier
		}

		return plan.Blocked
	}

	if pendingCarrier != nil {
		return pendingCarrier
	}

	// A removed Worktree is released only once no carrier, not even one
	// that rc-node still holds while it terminates, references its claim.
	return waitForDroppedClaims(carriers, plan.Carriers)
}

// RemoveAll deletes every carrier Pod of ws and reports true once the live
// APIReader shows none, so the caller may release the Worktree holders. Call
// it only after the runtime Pod is gone: rc-node keeps a deleted carrier
// running until no hot mount on the node needs its claims, and the runtime
// Pod's bus is the last such user.
func (m *HotMounter) RemoveAll(ctx context.Context, access ChildAccess, live client.Reader, ws *workspacesv1alpha1.Workspace) (bool, error) {
	listed, err := carrierpods.FindManyLiveOf(ctx, live, ws)
	if err != nil {
		return false, err
	}

	for index := range listed {
		carrier := &listed[index]
		if !metav1.IsControlledBy(carrier, ws) || !carrier.DeletionTimestamp.IsZero() {
			continue
		}

		err = access.Delete(carrier)
		if err != nil {
			return false, fmt.Errorf("delete hot-mount carrier Pod: %w", err)
		}
	}

	// A carrier this Workspace does not control never held its claims, so
	// only controlled carriers delay the release.
	remaining := slices.ContainsFunc(listed, func(carrier corev1.Pod) bool { return metav1.IsControlledBy(&carrier, ws) })

	return !remaining, nil
}

// syncCarriers creates the planned carriers that are missing, and deletes
// the other carriers once every planned carrier runs. A carrier being
// deleted keeps running until rc-node releases it, so deleting the old
// carrier right after the new one runs never unstages a claim in use. It
// returns what a planned carrier that does not run yet waits for.
func (m *HotMounter) syncCarriers(
	access ChildAccess,
	ws *workspacesv1alpha1.Workspace,
	runtimePod *corev1.Pod,
	listed []corev1.Pod,
	planned []workspaceobj.HotMountCarrier,
	image string,
) (*conditions.BlockedError, error) {
	byName := make(map[string]*corev1.Pod, len(listed))

	for index := range listed {
		carrier := &listed[index]
		if !metav1.IsControlledBy(carrier, ws) {
			return nil, conditions.Block(workspaceobj.ReasonHotMountConflict, "Hot-mount carrier Pod "+carrier.Name+" is not owned by this Workspace")
		}

		byName[carrier.Name] = carrier
	}

	current := make(set.Set[string])

	var pending *conditions.BlockedError

	for _, want := range planned {
		carrier, exists := byName[want.Name]

		switch {
		case exists && !carrier.DeletionTimestamp.IsZero():
			// An older carrier for the same claim set still terminates;
			// rc-node releases it, and its deletion wakes the Workspace.
			pending = conditions.Block(workspaceobj.ReasonMounting, "Hot-mount carrier "+want.Name+" waits for its previous Pod to stop")
		case exists && (!carrierpods.Serves(carrier, runtimePod) || !slices.Equal(carrierpods.ClaimNames(carrier), want.Claims)):
			err := access.Delete(carrier)
			if err != nil {
				return nil, fmt.Errorf("delete stale hot-mount carrier Pod: %w", err)
			}

			pending = conditions.Block(workspaceobj.ReasonMounting, "Hot-mount carrier "+want.Name+" is being replaced")
		case exists && conditions.IsPodTerminal(carrier):
			err := access.Delete(carrier)
			if err != nil {
				return nil, fmt.Errorf("delete exited hot-mount carrier Pod: %w", err)
			}

			return nil, conditions.Block(workspaceobj.ReasonHotMountFailed, "Hot-mount carrier "+want.Name+" exited; recreating it")
		case exists:
			current.Insert(want.Name)

			if !carrierpods.IsRunning(carrier) {
				pending = carrierStarting(carrier)
			}
		default:
			err := m.createCarrier(access, ws, runtimePod, want, image)
			if err != nil {
				return nil, err
			}

			current.Insert(want.Name)
			pending = conditions.Block(workspaceobj.ReasonMounting, "Hot-mount carrier "+want.Name+" is starting")
		}
	}

	if pending != nil {
		// Make before break: older carriers keep publishing their claims
		// until every planned carrier runs.
		return pending, nil
	}

	for index := range listed {
		carrier := &listed[index]
		if current.Contains(carrier.Name) || !carrier.DeletionTimestamp.IsZero() {
			continue
		}

		err := access.Delete(carrier)
		if err != nil {
			return nil, fmt.Errorf("delete old hot-mount carrier Pod: %w", err)
		}
	}

	return nil, nil
}

// carrierStarting says what a carrier that does not run yet waits for.
func carrierStarting(carrier *corev1.Pod) *conditions.BlockedError {
	message := "Hot-mount carrier " + carrier.Name + " is starting"

	if reason, unschedulable := conditions.PodUnschedulable(carrier); unschedulable {
		message += ": " + reason
	}

	return conditions.Block(workspaceobj.ReasonMounting, message)
}

func (m *HotMounter) createCarrier(
	access ChildAccess,
	ws *workspacesv1alpha1.Workspace,
	runtimePod *corev1.Pod,
	want workspaceobj.HotMountCarrier,
	image string,
) error {
	retryKey := reconcilex.FormatAdmissionRetryKey(ws.UID, ws.Generation, admissionSubjectHotMount)
	if retryAfter, pending := m.admissionRetries.Pending(retryKey); pending {
		// NOTICE: an admission webhook that rejected the carrier reports
		// nothing a watch sees when it would accept it; the retry backoff is
		// the deadline.
		return conditions.BlockFor(workspacesv1alpha1.WorkspaceReasonAdmissionRejected, "Waiting to retry a rejected hot-mount carrier Pod", retryAfter)
	}

	if image == "" {
		return conditions.Block(workspaceobj.ReasonHotMountFailed, "The manager has no rc-kube image for hot-mount carrier Pods")
	}

	carrier := carrierpods.New(ws, runtimePod, carrierpods.Inputs{
		Name:   want.Name,
		Claims: want.Claims,
		Image:  image,
	})

	err := access.Create(carrier)
	if err != nil {
		if reconcilex.IsAdmissionRejected(err) {
			delay := m.admissionRetries.Record(retryKey)
			message := reconcilex.FormatAdmissionRejection("Hot-mount carrier Pod "+want.Name, apiStatusError(err))

			// NOTICE: no watch reports when the rejecting webhook or policy
			// would accept the carrier; retry after the recorded backoff.
			return conditions.BlockFor(workspacesv1alpha1.WorkspaceReasonAdmissionRejected, message, delay)
		}

		return fmt.Errorf("create hot-mount carrier Pod: %w", err)
	}

	m.admissionRetries.Clear(retryKey)

	return nil
}

// applyDesiredMounts writes desired into the annotation of runtimePod when
// it changed.
func applyDesiredMounts(access ChildAccess, runtimePod *corev1.Pod, desired hotmount.Desired) error {
	encoded, err := hotmount.Encode(desired)
	if err != nil {
		return conditions.Block(workspaceobj.ReasonHotMountConflict, "Hot Worktree mounts are invalid: "+err.Error())
	}

	if runtimePod.Annotations[hotmount.DesiredAnnotation] == encoded {
		return nil
	}

	patched := &corev1.Pod{
		Annotations: map[string]string{
			hotmount.DesiredAnnotation: encoded,
		},
	}

	err = access.ApplyPodMetadata(runtimePod, patched)
	if apierrors.IsConflict(err) {
		// rc-node writes conditions on the same Pod; the event of that write
		// starts the next pass, which patches the fresh copy.
		return conditions.Block(workspaceobj.ReasonMounting, "Workspace runtime Pod changed while writing its hot mounts")
	}

	if err != nil {
		return fmt.Errorf("write hot mounts of Workspace runtime Pod: %w", err)
	}

	return nil
}

// waitForDroppedClaims blocks while a listed carrier, running or
// terminating, references a claim that no planned carrier holds.
func waitForDroppedClaims(listed []corev1.Pod, planned []workspaceobj.HotMountCarrier) error {
	kept := make(set.Set[string])

	for _, carrier := range planned {
		for _, claim := range carrier.Claims {
			kept.Insert(claim)
		}
	}

	for index := range listed {
		for _, claim := range carrierpods.ClaimNames(&listed[index]) {
			if !kept.Contains(claim) {
				return conditions.Block(workspaceobj.ReasonUnmounting, "Hot-mount carrier "+listed[index].Name+" is releasing a removed Worktree")
			}
		}
	}

	return nil
}

// dedicatedClaims returns the ReadWriteOncePod claims among the claims of
// planned and current, read from the cache. A claim the cache does not show
// is shared; its carrier waits in Pending until the claim exists.
func dedicatedClaims(ctx context.Context, kube client.Reader, namespace string, planned []workspaceobj.HotWorktreeMount, current []hotmount.Mount) (set.Set[string], error) {
	claims := make(set.Set[string])

	for _, mount := range planned {
		claims.Insert(mount.ClaimName)
	}

	for _, mount := range current {
		claims.Insert(mount.ClaimName)
	}

	dedicated := make(set.Set[string])

	for claim := range claims.All() {
		pvc, err := getCached[corev1.PersistentVolumeClaim](ctx, kube, client.ObjectKey{Namespace: namespace, Name: claim})
		if err != nil {
			return nil, fmt.Errorf("get Worktree PVC: %w", err)
		}

		if pvc != nil && slices.Contains(pvc.Spec.AccessModes, corev1.ReadWriteOncePod) {
			dedicated.Insert(claim)
		}
	}

	return dedicated, nil
}

// apiStatusError returns the API server's error inside err, so an admission
// message carries the server's words without the wrapping of ChildAccess.
func apiStatusError(err error) error {
	if statusErr, ok := errors.AsType[*apierrors.StatusError](err); ok {
		return statusErr
	}

	return err
}
