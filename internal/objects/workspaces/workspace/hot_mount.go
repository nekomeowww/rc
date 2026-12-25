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
	"strconv"
	"strings"
	"sync"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/clock"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/hotmountpods"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const admissionSubjectHotMount = "hot-mount"

// ChildAccess lists, creates, and deletes the Pods a Workspace controls, with
// the reads of the controller's own writes. The Workspace controller backs it
// with its reconcilex pass, so a helper Pod one pass created is listed by the
// next pass before the cache shows it.
type ChildAccess interface {
	// ListPods lists Pods from the cache, including the Pods this controller
	// created and the cache does not show yet.
	ListPods(opts ...client.ListOption) ([]corev1.Pod, error)
	// Create makes the reconciled Workspace the controller owner of child and
	// creates it.
	Create(child client.Object) error
	// Delete deletes child with a UID precondition. A child that is already
	// gone is not an error.
	Delete(child client.Object) error
}

// HotMounter manages Linux Worktree hot-mount helper and cleanup Pods with
// per-mount crash-loop backoff and shared API admission backoff. It writes
// every helper and cleanup Pod through a ChildAccess.
//
// It intentionally exposes two separate lifecycle operations with distinct
// consistency guarantees:
//   - Sync reads the cache through ChildAccess (0 live reads in steady-state
//     Running).
//   - RemoveAll reads the live APIReader so Worktree write holders are never
//     released on stale cache misses.
type HotMounter struct {
	admissionRetries *reconcilex.AdmissionRetries
	backoff          hotMountBackoff
}

// NewHotMounter constructs a HotMounter using clk for backoff timing and
// admissionRetries for API-server admission rejection backoff.
func NewHotMounter(clk clock.PassiveClock, admissionRetries *reconcilex.AdmissionRetries) *HotMounter {
	if admissionRetries == nil {
		admissionRetries = reconcilex.NewAdmissionRetries(reconcilex.WithAdmissionRetryClock(clk))
	}

	return &HotMounter{
		admissionRetries: admissionRetries,
		backoff: hotMountBackoff{
			retries: reconcilex.NewAdmissionRetries(reconcilex.WithAdmissionRetryClock(clk)),
		},
	}
}

// Sync converges hot-mount helper Pods for a Running Linux Workspace using
// cached Pod listings from access (zero live reads in steady-state). It
// returns nil once every desired mount is Ready, or a *workspaces.BlockedError
// while converging or backing off.
func (m *HotMounter) Sync(
	ctx context.Context, access ChildAccess, live client.Reader,
	ws *workspacesv1alpha1.Workspace,
	runtimePod *corev1.Pod,
	desired []workspaceobj.HotWorktreeMount,
	active bool,
	runnerImage string,
) error {
	hotMountRetryKey := reconcilex.FormatAdmissionRetryKey(ws.UID, ws.Generation, admissionSubjectHotMount)
	if retryAfter, pending := m.admissionRetries.Pending(hotMountRetryKey); pending {
		return conditions.BlockFor(workspacesv1alpha1.WorkspaceReasonAdmissionRejected, "Waiting to retry a rejected Worktree hot mount", retryAfter)
	}

	listed, err := access.ListPods(hotmountpods.HelpersOf(ws)...)
	if err != nil {
		return fmt.Errorf("list hot Worktree mount Pods: %w", err)
	}

	cleanupPods, err := access.ListPods(hotmountpods.CleanupsOf(ws)...)
	if err != nil {
		return fmt.Errorf("list hot Worktree cleanup Pods: %w", err)
	}

	err = deleteOrphanCleanups(access, ws, listed, cleanupPods)
	if err != nil {
		return err
	}

	wanted := make(map[string]workspaceobj.HotWorktreeMount, len(desired))
	for _, mount := range desired {
		wanted[workspaceobj.HotMountHelperName(ws, mount)] = mount
	}

	current := make(map[string]*corev1.Pod, len(listed))

	for index := range listed {
		pod := &listed[index]
		if !metav1.IsControlledBy(pod, ws) {
			return conditions.Block(workspaceobj.ReasonHotMountConflict, "Hot mount Pod "+pod.Name+" is not owned by this Workspace")
		}

		mount, exists := wanted[pod.Name]
		if conditions.IsPodTerminal(pod) {
			err = ensureFailedHelperCleaned(ctx, access, live, ws, pod, runnerImage)
			if err != nil {
				return err
			}

			err = deletePodIfRunning(access, pod, "exited hot Worktree mount Pod")
			if err != nil {
				return err
			}
			if !exists {
				return conditions.Block(workspaceobj.ReasonUnmounting, "Hot Worktree mount is stopping")
			}

			m.backoff.recordExit(hotMountBackoffKey(ws, mount))

			return conditions.Block(workspaceobj.ReasonHotMountFailed, "Hot Worktree mount "+mount.Name+" exited; remounting")
		}

		stale := !exists ||
			pod.Annotations[workspaceobj.HotMountSignatureAnnotation] != workspaceobj.HotMountSignature(mount) ||
			runtimePod == nil ||
			pod.Annotations[workspaceobj.HotMountRuntimeUIDAnnotation] != string(runtimePod.UID)
		if stale {
			if active {
				return conditions.Block(workspaceobj.ReasonHotUnmountBlocked, "Stop active Workspace processes before removing a Worktree mount")
			}

			err = deletePodIfRunning(access, pod, "hot Worktree mount Pod")
			if err != nil {
				return err
			}

			return conditions.Block(workspaceobj.ReasonUnmounting, "Hot Worktree mount is stopping")
		}

		current[pod.Name] = pod
	}

	if runtimePod == nil || !conditions.IsPodReady(runtimePod) {
		return conditions.Block(workspaceobj.ReasonStarting, "Workspace runtime Pod is starting")
	}

	return m.reconcileDesiredMounts(access, ws, runtimePod, desired, current, hotMountRetryKey, runnerImage)
}

// RemoveAll tears down every hot-mount helper and cleanup Pod for ws using
// live APIReader listings so Worktree write holders are never released while
// any mount helper or cleanup Pod still exists, and deletes and creates them
// through access. It returns (true, nil) only when zero helpers and zero
// cleanups remain.
func (m *HotMounter) RemoveAll(ctx context.Context, access ChildAccess, live client.Reader, ws *workspacesv1alpha1.Workspace, runnerImage string) (bool, error) {
	listed, err := hotmountpods.FindManyHelpersLiveOf(ctx, live, ws)
	if err != nil {
		return false, fmt.Errorf("list hot Worktree mount Pods: %w", err)
	}

	cleanupPods, err := hotmountpods.FindManyCleanupsLiveOf(ctx, live, ws)
	if err != nil {
		return false, fmt.Errorf("list hot Worktree cleanup Pods: %w", err)
	}

	err = deleteOrphanCleanups(access, ws, listed, cleanupPods)
	if err != nil {
		return false, ignoreBlocked(err)
	}
	if len(listed) == 0 {
		return true, nil
	}

	pod := &listed[0]
	if !metav1.IsControlledBy(pod, ws) {
		return false, nil
	}
	if conditions.IsPodTerminal(pod) {
		err = ensureFailedHelperCleaned(ctx, access, live, ws, pod, runnerImage)
		if err != nil {
			return false, ignoreBlocked(err)
		}
	}

	err = deletePodIfRunning(access, pod, "hot Worktree mount Pod")

	return false, err
}

func (m *HotMounter) reconcileDesiredMounts(
	access ChildAccess,
	ws *workspacesv1alpha1.Workspace,
	runtimePod *corev1.Pod,
	desired []workspaceobj.HotWorktreeMount,
	current map[string]*corev1.Pod,
	hotMountRetryKey string,
	runnerImage string,
) error {
	for _, mount := range desired {
		name := workspaceobj.HotMountHelperName(ws, mount)
		backoffKey := hotMountBackoffKey(ws, mount)

		pod, exists := current[name]
		if !exists {
			if retryAfter, pending := m.backoff.retries.Pending(backoffKey); pending {
				return conditions.BlockFor(workspaceobj.ReasonHotMountFailed, "Hot Worktree mount "+mount.Name+" is backing off after repeated exits", retryAfter)
			}

			helper, err := workspaceobj.HotMountHelperPod(ws, runtimePod, mount, runnerImage)
			if err != nil {
				return err
			}

			err = access.Create(helper)
			if err != nil {
				if reconcilex.IsAdmissionRejected(err) {
					delay := m.admissionRetries.Record(hotMountRetryKey)
					message := reconcilex.FormatAdmissionRejection("Hot Worktree mount "+mount.Name+" Pod", apiStatusError(err))

					return conditions.BlockFor(workspacesv1alpha1.WorkspaceReasonAdmissionRejected, message, delay)
				}

				return fmt.Errorf("create hot Worktree mount Pod: %w", err)
			}

			return conditions.Block(workspaceobj.ReasonMounting, "Hot Worktree mount "+mount.Name+" is starting")
		}

		if !conditions.IsPodReady(pod) {
			return conditions.Block(workspaceobj.ReasonMounting, "Hot Worktree mount "+mount.Name+" is starting")
		}

		m.backoff.clear(backoffKey)
	}

	m.admissionRetries.Clear(hotMountRetryKey)

	return nil
}

type hotMountBackoff struct {
	mu      sync.Mutex
	exits   map[string]int
	retries *reconcilex.AdmissionRetries
}

func hotMountBackoffKey(ws *workspacesv1alpha1.Workspace, mount workspaceobj.HotWorktreeMount) string {
	return string(ws.UID) + "/" + strconv.FormatInt(ws.Generation, 10) + "/" + mount.Name + "/" + workspaceobj.HotMountSignature(mount)
}

func (b *hotMountBackoff) recordExit(key string) {
	b.mu.Lock()
	if b.exits == nil {
		b.exits = make(map[string]int)
	}

	b.exits[key]++
	count := b.exits[key]
	b.mu.Unlock()

	// Remount immediately after a single transient exit; back off once the
	// replacement exits again before becoming Ready.
	if count > 1 {
		b.retries.Record(key)
	}
}

func (b *hotMountBackoff) clear(key string) {
	b.mu.Lock()
	delete(b.exits, key)
	b.mu.Unlock()
	b.retries.Clear(key)
}

func ignoreBlocked(err error) error {
	if _, isBlocker := conditions.AsBlockedError(err); isBlocker {
		return nil
	}

	return err
}

// apiStatusError returns the API server's error inside err, so an admission
// message carries the server's words without the wrapping of ChildAccess.
func apiStatusError(err error) error {
	if statusErr, ok := errors.AsType[*apierrors.StatusError](err); ok {
		return statusErr
	}

	return err
}

func deletePodIfRunning(access ChildAccess, pod *corev1.Pod, desc string) error {
	if !pod.DeletionTimestamp.IsZero() {
		return nil
	}

	err := access.Delete(pod)
	if err != nil {
		return fmt.Errorf("delete %s: %w", desc, err)
	}

	return nil
}

func ensureFailedHelperCleaned(ctx context.Context, access ChildAccess, live client.Reader, ws *workspacesv1alpha1.Workspace, helper *corev1.Pod, runnerImage string) error {
	cleaner, err := hotmountpods.FindOneCleanupLive(ctx, live, ws.Namespace, helper.Name+"-clean")
	if err != nil {
		return err
	}

	if cleaner == nil {
		cleaner, err = workspaceobj.HotMountCleanupPod(ws, helper, runnerImage)
		if err != nil {
			return err
		}

		err = access.Create(cleaner)
		if err != nil {
			return fmt.Errorf("create hot Worktree cleanup Pod: %w", err)
		}

		return conditions.Block(workspaceobj.ReasonHotMountCleanup, "Cleaning up failed hot Worktree mount")
	}

	if !metav1.IsControlledBy(cleaner, ws) {
		return errors.New("hot Worktree cleanup Pod " + cleaner.Name + " is not owned by this Workspace")
	}
	if cleaner.Status.Phase == corev1.PodFailed {
		return conditions.Block(workspaceobj.ReasonHotMountCleanup, "Hot Worktree mount cleanup failed")
	}
	if cleaner.Status.Phase != corev1.PodSucceeded {
		return conditions.Block(workspaceobj.ReasonHotMountCleanup, "Cleaning up failed hot Worktree mount")
	}

	return nil
}

func deleteOrphanCleanups(access ChildAccess, ws *workspacesv1alpha1.Workspace, helpers, cleanupPods []corev1.Pod) error {
	for index := range cleanupPods {
		cleaner := &cleanupPods[index]
		if !metav1.IsControlledBy(cleaner, ws) {
			return conditions.Block(workspaceobj.ReasonUnmounting, "Hot mount cleanup Pod "+cleaner.Name+" is not owned by this Workspace")
		}

		helperName := strings.TrimSuffix(cleaner.Name, "-clean")
		if slices.ContainsFunc(helpers, func(p corev1.Pod) bool { return p.Name == helperName }) {
			continue
		}

		err := deletePodIfRunning(access, cleaner, "hot Worktree cleanup Pod")
		if err != nil {
			return err
		}

		return conditions.Block(workspaceobj.ReasonUnmounting, "Hot Worktree cleanup Pod is stopping")
	}

	return nil
}
