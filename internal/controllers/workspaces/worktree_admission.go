package workspaces

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/hotmountpods"
	"github.com/nekomeowww/rc/internal/models/runtimepods"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

func (r *WorkspaceReconciler) worktreeAccess() worktrees.MountAccess {
	return worktrees.MountAccess{Client: r.Client, Reader: r.APIReader}
}

// admitWorktreeMounts records every read-only and writable consumer before
// runtime or hot-mount creation, in name order. Partial/ambiguous successes
// remain protected until normal cleanup verifies the runtime and hot-mount
// helpers are gone. A refusal returns a Ready reason and message.
func (r *WorkspaceReconciler) admitWorktreeMounts(ctx context.Context, workspace *workspacesv1alpha1.Workspace, targets []*repositoriesv1alpha1.Worktree, modes map[string]holdset.Mode) (string, string, error) {
	ordered := slices.Clone(targets)
	slices.SortFunc(ordered, func(left, right *repositoriesv1alpha1.Worktree) int { return strings.Compare(left.Name, right.Name) })

	for _, worktree := range ordered {
		mode := modes[worktree.Name]
		if mode == "" {
			mode = worktrees.Read
		}

		result, err := r.worktreeAccess().Admit(ctx, worktree, workspace, worktrees.WorkspaceHolder(workspace, mode))
		if err != nil {
			return "", "", err
		}

		if !result.Admitted {
			reason, message := refusal(worktree, result)
			return reason, message, nil
		}
	}

	return "", "", nil
}

// refusal explains why admission refused a holder.
func refusal(worktree *repositoriesv1alpha1.Worktree, result holdset.Result) (string, string) {
	if len(result.Conflicts) == 0 {
		return reasonWorktreeDeleting, "Worktree mount admission is closed"
	}

	holders := make([]string, 0, len(result.Conflicts))
	for _, holder := range result.Conflicts {
		holders = append(holders, holder.Kind+"/"+holder.Name)
	}

	return workspaceobj.ReasonWorktreeInUse, fmt.Sprintf("Worktree %s is held for writing by %s; the writable mount starts after it is released", worktree.Name, strings.Join(holders, ", "))
}

// verifyWriteClaims confirms that this Workspace still holds every Worktree
// the running Pod writes, admitting writable mounts not yet in use. lost means
// a Worktree the runtime or a helper already uses is held by someone else;
// otherwise a refusal is a conflict to report while the runtime keeps running.
func (r *WorkspaceReconciler) verifyWriteClaims(ctx context.Context, workspace *workspacesv1alpha1.Workspace, pod *corev1.Pod, claims []workspaceobj.WorkspaceWriteClaim) (bool, string, string, error) {
	names := make([]string, 0, len(claims))
	for _, claim := range claims {
		names = append(names, claim.Worktree)
	}

	slices.Sort(names)

	for _, name := range slices.Compact(names) {
		worktree := new(repositoriesv1alpha1.Worktree)

		err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: workspace.Namespace, Name: name}, worktree)
		if err != nil {
			if errors.IsNotFound(err) {
				continue
			}

			return false, "", "", fmt.Errorf("get: %w", err)
		}

		result, err := r.worktreeAccess().Admit(ctx, worktree, workspace, worktrees.WorkspaceHolder(workspace, worktrees.Write))
		if err != nil {
			return false, "", "", err
		}

		if result.Admitted || result.Held {
			continue
		}

		reason, message := refusal(worktree, result)

		inUse, err := r.workspaceUsesClaim(ctx, workspace, pod, worktree.Status.VolumeClaimName)
		if err != nil {
			return false, "", "", err
		}

		return inUse, reason, message, nil
	}

	return false, "", "", nil
}

// workspaceUsesClaim reports whether the runtime or a hot-mount helper of this
// Workspace already mounts claimName, read outside the cache.
func (r *WorkspaceReconciler) workspaceUsesClaim(ctx context.Context, workspace *workspacesv1alpha1.Workspace, pod *corev1.Pod, claimName string) (bool, error) {
	if claimName == "" {
		return false, nil
	}

	helpers, err := hotmountpods.FindManyHelpersLiveOf(reconcilex.NewSession(ctx, r.kube()), workspace)
	if err != nil {
		return false, fmt.Errorf("list: %w", err)
	}

	for _, candidate := range append([]corev1.Pod{*pod}, helpers...) {
		for _, volume := range candidate.Spec.Volumes {
			if volume.PersistentVolumeClaim != nil && volume.PersistentVolumeClaim.ClaimName == claimName {
				return true, nil
			}
		}
	}

	return false, nil
}

// workspacePodWriteClaims returns the Worktrees a running Pod was admitted to
// write.
func workspacePodWriteClaims(pod *corev1.Pod) ([]workspaceobj.WorkspaceWriteClaim, error) {
	encoded := pod.Annotations[workspaceobj.WorkspaceWriteWorktreesAnnotation]
	if encoded == "" {
		return nil, nil
	}

	names := make([]string, 0)

	err := json.Unmarshal([]byte(encoded), &names)
	if err != nil {
		return nil, fmt.Errorf("decode Workspace runtime Pod write Worktrees: %w", err)
	}

	claims := make([]workspaceobj.WorkspaceWriteClaim, 0, len(names))
	for _, name := range names {
		claims = append(claims, workspaceobj.WorkspaceWriteClaim{Worktree: name})
	}

	return claims, nil
}

// hotMountsGone verifies teardown outside the cache before releasing admission.
func (r *WorkspaceReconciler) hotMountsGone(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (bool, error) {
	session := reconcilex.NewSession(ctx, r.kube())

	helpers, err := hotmountpods.FindManyHelpersLiveOf(session, workspace)
	if err != nil {
		return false, fmt.Errorf("list: %w", err)
	}

	if len(helpers) > 0 {
		return false, nil
	}

	cleanups, err := hotmountpods.FindManyCleanupsLiveOf(session, workspace)
	if err != nil {
		return false, fmt.Errorf("list: %w", err)
	}

	return len(cleanups) == 0, nil
}

// releaseWorktreeMounts discovers cleanup candidates only during topology change
// or runtime teardown. Include old mounts and ambiguous admission successes even
// when they no longer appear in Workspace spec; Retain rechecks their UIDs.
// keep maps names still used by the current topology to their mode; nil
// releases all holders owned by workspace.
func (r *WorkspaceReconciler) releaseWorktreeMounts(ctx context.Context, workspace *workspacesv1alpha1.Workspace, keep map[string]holdset.Mode) error {
	candidates := new(repositoriesv1alpha1.WorktreeList)

	err := r.APIReader.List(ctx, candidates, client.InNamespace(workspace.Namespace))
	if err != nil {
		return fmt.Errorf("list: %w", err)
	}

	return r.worktreeAccess().Retain(ctx, workspace, candidates.Items, keep)
}

// releaseOldWorktreeMounts checkpoints the successfully reconciled mount
// generation on the runtime Pod. Generation survives intermediate status updates
// and changes again if a partially admitted topology is reverted. Only acknowledge
// it after cleanup succeeds, so failures/restarts retry without scanning on Ready.
// It releases unmounted Worktrees and downgrades writers that became read-only.
func (r *WorkspaceReconciler) releaseOldWorktreeMounts(ctx context.Context, workspace *workspacesv1alpha1.Workspace, pod *corev1.Pod, keep map[string]holdset.Mode) error {
	const annotation = "workspaces.rc.ayaka.io/worktree-mount-generation"

	generation := strconv.FormatInt(workspace.Generation, 10)
	if pod.Annotations[annotation] == generation {
		return nil
	}

	err := r.releaseWorktreeMounts(ctx, workspace, keep)
	if err != nil {
		return err
	}

	before := pod.DeepCopy()

	if pod.Annotations == nil {
		pod.Annotations = make(map[string]string)
	}

	pod.Annotations[annotation] = generation

	wrapErr := runtimepods.PatchWithOptimisticLock(reconcilex.NewSession(ctx, r.kube()), before, pod)
	if wrapErr != nil {
		return fmt.Errorf("patch: %w", wrapErr)
	}

	return nil
}
