package workspaces

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/clock"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/hotmountpods"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// hotMountBackoff tracks consecutive exits per hot mount so a helper that exits
// once (for example after a node reboot) remounts immediately, while a helper
// that exits repeatedly without becoming Ready backs off exponentially.
type hotMountBackoff struct {
	mu      sync.Mutex
	clk     clock.PassiveClock
	exits   map[string]int
	retries admissionRetries
}

func hotMountBackoffKey(workspace *workspacesv1alpha1.Workspace, mount workspaceobj.HotWorktreeMount) string {
	return string(workspace.UID) + "/" + strconv.FormatInt(workspace.Generation, 10) + "/" + mount.Name + "/" + workspaceobj.HotMountSignature(mount)
}

func (b *hotMountBackoff) syncClock() {
	b.retries.clk = b.clk
}

func (b *hotMountBackoff) pending(key string) (time.Duration, bool) {
	b.mu.Lock()
	b.syncClock()
	b.mu.Unlock()

	return b.retries.pending(key)
}

type hotMountReconcileResult struct {
	ready      bool
	reason     string
	message    string
	retryAfter time.Duration
}

func (b *hotMountBackoff) recordExit(key string) time.Duration {
	b.mu.Lock()
	b.syncClock()

	if b.exits == nil {
		b.exits = map[string]int{}
	}

	b.exits[key]++
	count := b.exits[key]
	b.mu.Unlock()

	// Remount immediately after a single transient exit; back off once the
	// replacement exits again before becoming Ready.
	if count <= 1 {
		return 0
	}

	return b.retries.record(key)
}

func (b *hotMountBackoff) clear(key string) {
	b.mu.Lock()
	delete(b.exits, key)
	b.mu.Unlock()
	b.retries.clear(key)
}

func (r *WorkspaceReconciler) cleanFailedHotMount(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	helper *corev1.Pod,
	runnerImage string,
) (bool, string, error) {
	cleaner := new(corev1.Pod)

	key := client.ObjectKey{Name: helper.Name + "-clean", Namespace: workspace.Namespace}

	err := r.APIReader.Get(ctx, key, cleaner)
	if err != nil {
		if !errors.IsNotFound(err) {
			return false, "", fmt.Errorf("get hot Worktree cleanup Pod: %w", err)
		}

		cleaner, err = workspaceobj.HotMountCleanupPod(workspace, helper, runnerImage)
		if err != nil {
			return false, "", err
		}

		err := controllerutil.SetControllerReference(workspace, cleaner, r.Scheme)
		if err != nil {
			return false, "", fmt.Errorf("set Workspace owner on hot Worktree cleanup Pod: %w", err)
		}

		err = r.Create(ctx, cleaner)
		if err != nil {
			return false, "", fmt.Errorf("create hot Worktree cleanup Pod: %w", err)
		}

		return false, "Cleaning up failed hot Worktree mount", nil
	}

	if !metav1.IsControlledBy(cleaner, workspace) {
		return false, "", fmt.Errorf("hot Worktree cleanup Pod %s is not owned by this Workspace", cleaner.Name)
	}

	if cleaner.Status.Phase == corev1.PodFailed {
		return false, "Hot Worktree mount cleanup failed", nil
	}

	if cleaner.Status.Phase != corev1.PodSucceeded {
		return false, "Cleaning up failed hot Worktree mount", nil
	}

	return true, "", nil
}

// settleExitedHotMount cleans up after an exited helper and then deletes it so
// reconcileHotMounts can start a replacement. It returns an empty reason when
// the helper has not exited.
func (r *WorkspaceReconciler) settleExitedHotMount(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	helper *corev1.Pod,
	mount workspaceobj.HotWorktreeMount,
	desired bool,
	runnerImage string,
) (string, string, error) {
	if !conditions.IsPodTerminal(helper) {
		return "", "", nil
	}

	cleaned, message, err := r.cleanFailedHotMount(ctx, workspace, helper, runnerImage)
	if err != nil {
		return "", "", err
	}

	if !cleaned {
		return "HotMountCleanup", message, nil
	}
	// An exited helper (for example after a node reboot restarted the runtime
	// container in place) no longer holds its mount once cleanup succeeded.
	// Replace it so the mount is published again; active processes do not
	// block this because nothing is mounted any more. Repeated exits without
	// becoming Ready enter per-mount exponential backoff.
	if helper.DeletionTimestamp.IsZero() {
		err := r.Delete(ctx, helper, client.Preconditions{UID: &helper.UID})
		if err != nil && !errors.IsNotFound(err) {
			return "", "", fmt.Errorf("delete exited hot Worktree mount Pod: %w", err)
		}
	}

	if !desired {
		return reasonUnmounting, "Hot Worktree mount is stopping", nil
	}

	r.hotMountRetries.recordExit(hotMountBackoffKey(workspace, mount))

	return "HotMountFailed", fmt.Sprintf("Hot Worktree mount %s exited; remounting", mount.Name), nil
}

func (r *WorkspaceReconciler) removeOrphanHotMountCleanups(ctx context.Context, workspace *workspacesv1alpha1.Workspace, helpers []corev1.Pod) (bool, string, error) {
	cleanupPods, err := hotmountpods.FindManyCleanupsLiveOf(reconcilex.NewSession(ctx, r.kube()), workspace)
	if err != nil {
		return false, "", fmt.Errorf("list hot Worktree cleanup Pods: %w", err)
	}

	for index := range cleanupPods {
		cleaner := &cleanupPods[index]
		if !metav1.IsControlledBy(cleaner, workspace) {
			return false, fmt.Sprintf("Hot mount cleanup Pod %s is not owned by this Workspace", cleaner.Name), nil
		}

		helperName := strings.TrimSuffix(cleaner.Name, "-clean")
		found := false

		for helperIndex := range helpers {
			if helpers[helperIndex].Name == helperName {
				found = true
				break
			}
		}

		if !found {
			if cleaner.DeletionTimestamp.IsZero() {
				err := r.Delete(ctx, cleaner)
				if err != nil && !errors.IsNotFound(err) {
					return false, "", fmt.Errorf("delete hot Worktree cleanup Pod: %w", err)
				}
			}

			return false, "Hot Worktree cleanup Pod is stopping", nil
		}
	}

	return true, "", nil
}

func (r *WorkspaceReconciler) reconcileHotMounts(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	runtime *corev1.Pod,
	desired []workspaceobj.HotWorktreeMount,
	active bool,
	runnerImage string,
) (hotMountReconcileResult, error) {
	listed, err := hotmountpods.FindManyHelpersLiveOf(reconcilex.NewSession(ctx, r.kube()), workspace)
	if err != nil {
		return hotMountReconcileResult{}, fmt.Errorf("list hot Worktree mount Pods: %w", err)
	}

	clean, message, err := r.removeOrphanHotMountCleanups(ctx, workspace, listed)
	if err != nil {
		return hotMountReconcileResult{}, err
	}

	if !clean {
		return hotMountReconcileResult{reason: reasonUnmounting, message: message}, nil
	}

	wanted := make(map[string]workspaceobj.HotWorktreeMount, len(desired))
	for _, mount := range desired {
		wanted[workspaceobj.HotMountHelperName(workspace, mount)] = mount
	}

	current := make(map[string]*corev1.Pod, len(listed))

	for index := range listed {
		pod := &listed[index]
		if !metav1.IsControlledBy(pod, workspace) {
			return hotMountReconcileResult{
				reason:  "HotMountConflict",
				message: fmt.Sprintf("Hot mount Pod %s is not owned by this Workspace", pod.Name),
			}, nil
		}

		mount, exists := wanted[pod.Name]
		signature := workspaceobj.HotMountSignature(mount)

		reason, message, err := r.settleExitedHotMount(ctx, workspace, pod, mount, exists, runnerImage)
		if err != nil {
			return hotMountReconcileResult{}, err
		}

		if reason != "" {
			return hotMountReconcileResult{reason: reason, message: message}, nil
		}

		if !exists || pod.Annotations[workspaceobj.HotMountSignatureAnnotation] != signature || runtime == nil || pod.Annotations[workspaceobj.HotMountRuntimeUIDAnnotation] != string(runtime.UID) {
			if active {
				return hotMountReconcileResult{
					reason:  "HotUnmountBlocked",
					message: "Stop active Workspace processes before removing a Worktree mount",
				}, nil
			}

			if pod.DeletionTimestamp.IsZero() {
				err := r.Delete(ctx, pod)
				if err != nil && !errors.IsNotFound(err) {
					return hotMountReconcileResult{}, fmt.Errorf("delete hot Worktree mount Pod: %w", err)
				}
			}

			return hotMountReconcileResult{reason: reasonUnmounting, message: "Hot Worktree mount is stopping"}, nil
		}

		current[pod.Name] = pod
	}

	if runtime == nil && len(desired) == 0 {
		return hotMountReconcileResult{ready: true}, nil
	}

	if runtime == nil || !conditions.IsPodReady(runtime) {
		return hotMountReconcileResult{reason: workspaceobj.ReasonStarting, message: "Workspace runtime Pod is starting"}, nil
	}

	for _, mount := range desired {
		name := workspaceobj.HotMountHelperName(workspace, mount)

		backoffKey := hotMountBackoffKey(workspace, mount)

		pod, exists := current[name]
		if !exists {
			if retryAfter, pending := r.hotMountRetries.pending(backoffKey); pending {
				return hotMountReconcileResult{
					reason:     "HotMountFailed",
					message:    fmt.Sprintf("Hot Worktree mount %s is backing off after repeated exits", mount.Name),
					retryAfter: retryAfter,
				}, nil
			}

			pod, err := workspaceobj.HotMountHelperPod(workspace, runtime, mount, runnerImage)
			if err != nil {
				return hotMountReconcileResult{}, err
			}

			err = controllerutil.SetControllerReference(workspace, pod, r.Scheme)
			if err != nil {
				return hotMountReconcileResult{}, fmt.Errorf("set Workspace owner on hot Worktree mount Pod: %w", err)
			}

			err = r.Create(ctx, pod)
			if err != nil {
				if admissionRejected(err) {
					return hotMountReconcileResult{
						reason:  workspacesv1alpha1.WorkspaceReasonAdmissionRejected,
						message: admissionRejectionMessage(fmt.Sprintf("Hot Worktree mount %s Pod", mount.Name), err),
					}, nil
				}

				return hotMountReconcileResult{}, fmt.Errorf("create hot Worktree mount Pod: %w", err)
			}

			return hotMountReconcileResult{
				reason:  "Mounting",
				message: fmt.Sprintf("Hot Worktree mount %s is starting", mount.Name),
			}, nil
		}

		if !conditions.IsPodReady(pod) {
			return hotMountReconcileResult{
				reason:  "Mounting",
				message: fmt.Sprintf("Hot Worktree mount %s is starting", mount.Name),
			}, nil
		}

		r.hotMountRetries.clear(backoffKey)
	}

	return hotMountReconcileResult{ready: true}, nil
}

func (r *WorkspaceReconciler) hotMountRequeueAfter(retryKey string, result hotMountReconcileResult) time.Duration {
	if result.reason == workspacesv1alpha1.WorkspaceReasonAdmissionRejected {
		return r.admissionRetries.record(retryKey)
	}

	if result.retryAfter > 0 {
		return result.retryAfter
	}

	return workspaceDependencyRequeue
}

func (r *WorkspaceReconciler) removeHotMounts(ctx context.Context, workspace *workspacesv1alpha1.Workspace, runnerImage string) (bool, error) {
	result, err := r.reconcileHotMounts(ctx, workspace, nil, nil, false, runnerImage)
	return result.ready, err
}
