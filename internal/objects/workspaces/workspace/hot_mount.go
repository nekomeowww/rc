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
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	corev1 "k8s.io/api/core/v1"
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

// HotMounter manages Linux Worktree hot-mount helper and cleanup Pods with
// per-mount crash-loop backoff and shared API admission backoff.
//
// It intentionally exposes two separate lifecycle operations with distinct
// consistency guarantees:
//   - Sync reads the informer cache (0 live reads in steady-state Running).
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
// cached Pod listings (zero live reads in steady-state). It returns nil once
// every desired mount is Ready, or a *workspaces.BlockedError while converging or
// backing off.
func (m *HotMounter) Sync(
	ctx context.Context, kube client.Client, live client.Reader,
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

	listed, err := hotmountpods.FindManyHelpersOf(ctx, kube, ws)
	if err != nil {
		return fmt.Errorf("list hot Worktree mount Pods: %w", err)
	}

	cleanupPods, err := hotmountpods.FindManyCleanupsOf(ctx, kube, ws)
	if err != nil {
		return fmt.Errorf("list hot Worktree cleanup Pods: %w", err)
	}

	err = deleteOrphanCleanups(ctx, kube, ws, listed, cleanupPods)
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
			return conditions.Block(workspaceobj.ReasonHotMountConflict, fmt.Sprintf("Hot mount Pod %s is not owned by this Workspace", pod.Name))
		}

		mount, exists := wanted[pod.Name]
		if conditions.IsPodTerminal(pod) {
			err = ensureFailedHelperCleaned(ctx, kube, live, ws, pod, runnerImage)
			if err != nil {
				return err
			}

			err = deletePodIfRunning(ctx, kube, pod, "exited hot Worktree mount Pod")
			if err != nil {
				return err
			}
			if !exists {
				return conditions.Block(workspaceobj.ReasonUnmounting, "Hot Worktree mount is stopping")
			}

			m.backoff.recordExit(hotMountBackoffKey(ws, mount))

			return conditions.Block(workspaceobj.ReasonHotMountFailed, fmt.Sprintf("Hot Worktree mount %s exited; remounting", mount.Name))
		}

		stale := !exists ||
			pod.Annotations[workspaceobj.HotMountSignatureAnnotation] != workspaceobj.HotMountSignature(mount) ||
			runtimePod == nil ||
			pod.Annotations[workspaceobj.HotMountRuntimeUIDAnnotation] != string(runtimePod.UID)
		if stale {
			if active {
				return conditions.Block(workspaceobj.ReasonHotUnmountBlocked, "Stop active Workspace processes before removing a Worktree mount")
			}

			err = deletePodIfRunning(ctx, kube, pod, "hot Worktree mount Pod")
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

	return m.reconcileDesiredMounts(ctx, kube, ws, runtimePod, desired, current, hotMountRetryKey, runnerImage)
}

// RemoveAll tears down every hot-mount helper and cleanup Pod for ws using
// live APIReader listings so Worktree write holders are never released while
// any mount helper or cleanup Pod still exists. It returns (true, nil) only
// when zero helpers and zero cleanups remain.
func (m *HotMounter) RemoveAll(ctx context.Context, kube client.Client, live client.Reader, ws *workspacesv1alpha1.Workspace, runnerImage string) (bool, error) {
	listed, err := hotmountpods.FindManyHelpersLiveOf(ctx, live, ws)
	if err != nil {
		return false, fmt.Errorf("list hot Worktree mount Pods: %w", err)
	}

	cleanupPods, err := hotmountpods.FindManyCleanupsLiveOf(ctx, live, ws)
	if err != nil {
		return false, fmt.Errorf("list hot Worktree cleanup Pods: %w", err)
	}

	err = deleteOrphanCleanups(ctx, kube, ws, listed, cleanupPods)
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
		err = ensureFailedHelperCleaned(ctx, kube, live, ws, pod, runnerImage)
		if err != nil {
			return false, ignoreBlocked(err)
		}
	}

	err = deletePodIfRunning(ctx, kube, pod, "hot Worktree mount Pod")

	return false, err
}

func (m *HotMounter) reconcileDesiredMounts(
	ctx context.Context, kube client.Client,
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
				return conditions.BlockFor(workspaceobj.ReasonHotMountFailed, fmt.Sprintf("Hot Worktree mount %s is backing off after repeated exits", mount.Name), retryAfter)
			}

			helper, err := workspaceobj.HotMountHelperPod(ws, runtimePod, mount, runnerImage)
			if err != nil {
				return err
			}

			err = hotmountpods.Create(ctx, kube, ws, helper)
			if err != nil {
				if reconcilex.IsAdmissionRejected(err) {
					delay := m.admissionRetries.Record(hotMountRetryKey)
					message := reconcilex.FormatAdmissionRejection(fmt.Sprintf("Hot Worktree mount %s Pod", mount.Name), err)

					return conditions.BlockFor(workspacesv1alpha1.WorkspaceReasonAdmissionRejected, message, delay)
				}

				return fmt.Errorf("create hot Worktree mount Pod: %w", err)
			}

			return conditions.Block(workspaceobj.ReasonMounting, fmt.Sprintf("Hot Worktree mount %s is starting", mount.Name))
		}

		if !conditions.IsPodReady(pod) {
			return conditions.Block(workspaceobj.ReasonMounting, fmt.Sprintf("Hot Worktree mount %s is starting", mount.Name))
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
		b.exits = map[string]int{}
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

func deletePodIfRunning(ctx context.Context, kube client.Client, pod *corev1.Pod, desc string) error {
	if !pod.DeletionTimestamp.IsZero() {
		return nil
	}

	err := hotmountpods.Delete(ctx, kube, pod)
	if err != nil {
		return fmt.Errorf("delete %s: %w", desc, err)
	}

	return nil
}

func ensureFailedHelperCleaned(ctx context.Context, kube client.Client, live client.Reader, ws *workspacesv1alpha1.Workspace, helper *corev1.Pod, runnerImage string) error {
	cleaner, err := hotmountpods.FindOneCleanupLive(ctx, live, ws.Namespace, helper.Name+"-clean")
	if err != nil {
		return err
	}

	if cleaner == nil {
		cleaner, err = workspaceobj.HotMountCleanupPod(ws, helper, runnerImage)
		if err != nil {
			return err
		}

		err = hotmountpods.Create(ctx, kube, ws, cleaner)
		if err != nil {
			return fmt.Errorf("create hot Worktree cleanup Pod: %w", err)
		}

		return conditions.Block(workspaceobj.ReasonHotMountCleanup, "Cleaning up failed hot Worktree mount")
	}

	if !metav1.IsControlledBy(cleaner, ws) {
		return fmt.Errorf("hot Worktree cleanup Pod %s is not owned by this Workspace", cleaner.Name)
	}
	if cleaner.Status.Phase == corev1.PodFailed {
		return conditions.Block(workspaceobj.ReasonHotMountCleanup, "Hot Worktree mount cleanup failed")
	}
	if cleaner.Status.Phase != corev1.PodSucceeded {
		return conditions.Block(workspaceobj.ReasonHotMountCleanup, "Cleaning up failed hot Worktree mount")
	}

	return nil
}

func deleteOrphanCleanups(ctx context.Context, kube client.Client, ws *workspacesv1alpha1.Workspace, helpers, cleanupPods []corev1.Pod) error {
	for index := range cleanupPods {
		cleaner := &cleanupPods[index]
		if !metav1.IsControlledBy(cleaner, ws) {
			return conditions.Block(workspaceobj.ReasonUnmounting, fmt.Sprintf("Hot mount cleanup Pod %s is not owned by this Workspace", cleaner.Name))
		}

		helperName := strings.TrimSuffix(cleaner.Name, "-clean")
		if slices.ContainsFunc(helpers, func(p corev1.Pod) bool { return p.Name == helperName }) {
			continue
		}

		err := deletePodIfRunning(ctx, kube, cleaner, "hot Worktree cleanup Pod")
		if err != nil {
			return err
		}

		return conditions.Block(workspaceobj.ReasonUnmounting, "Hot Worktree cleanup Pod is stopping")
	}

	return nil
}
