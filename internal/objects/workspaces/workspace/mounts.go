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
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/nekomeowww/rc/pkg/k8s/conditions"

	"github.com/samber/lo"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/hotmountpods"
	"github.com/nekomeowww/rc/internal/models/runtimepods"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

// NOTICE: the hold set writes go through the raw client. A Worktree is not a
// child of the Workspace, and every change is a compare-and-swap on a live
// read with its resourceVersion, so a stale cache causes a conflict and a
// retry, never a lost or double hold.
func worktreeMountAccess(kube client.Client, live client.Reader) worktreeobj.MountAccess {
	return worktreeobj.MountAccess{
		Client: kube,
		Reader: live,
	}
}

// NOTICE: the Repository access Lease writes go through the raw client. The
// Lease is not a child of the Workspace, and every change is a
// compare-and-swap on a live read with its resourceVersion, so a stale cache
// causes a conflict and a retry, never a lost or double hold.
func repositoryGate(kube client.Client, live client.Reader) volumeaccess.Gate {
	return volumeaccess.Gate{
		Client: kube,
		Reader: live,
	}
}

// AdmitWorktreeMounts records every read-only and writable Worktree holder
// before runtime or hot-mount creation, in name order. A refusal is returned
// as a *workspaces.BlockedError.
func AdmitWorktreeMounts(
	ctx context.Context, kube client.Client, live client.Reader,
	ws *workspacesv1alpha1.Workspace,
	targets []*repositoriesv1alpha1.Worktree,
	modes map[string]holdset.Mode,
) error {
	ordered := slices.Clone(targets)
	slices.SortFunc(ordered, func(left, right *repositoriesv1alpha1.Worktree) int {
		return strings.Compare(left.Name, right.Name)
	})

	access := worktreeMountAccess(kube, live)

	for _, worktree := range ordered {
		mode := modes[worktree.Name]
		if mode == "" {
			mode = worktreeobj.Read
		}

		holder := worktreeobj.WorkspaceHolder(ws, mode)
		if heldInCache(worktree, holder) {
			continue
		}

		result, err := access.Admit(ctx, worktree, ws, holder)
		if err != nil {
			return err
		}
		if !result.Admitted {
			reason, message := worktreeRefusal(worktree, result)
			return conditions.Block(reason, message)
		}
	}

	return nil
}

// AdmitAllMountClaims acquires both Worktree and Repository mount reservations
// before creating a runtime Pod, releasing any partial holders on conflict so
// an uncreated Workspace never blocks other writers or Repository maintenance.
func (ws *Workspace) AdmitAllMountClaims(ctx context.Context, kube client.Client, live client.Reader) error {
	raw := ws.Raw

	err := AdmitWorktreeMounts(ctx, kube, live, raw, ws.Plan.WorktreeMounts, workspaceobj.WorktreeModes(ws.Plan))
	if err != nil {
		blocker, ok := conditions.AsBlockedError(err)
		if ok && blocker.Reason == workspaceobj.ReasonWorktreeInUse {
			// A writer conflict must not keep partial holders that block others.
			releaseErr := ReleaseWorktreeMounts(ctx, kube, live, raw, nil)
			if releaseErr != nil {
				return releaseErr
			}
		}

		return err
	}

	gate := repositoryGate(kube, live)
	holder := volumeaccess.Holder(volumeaccess.KindWorkspace, raw, volumeaccess.Mount)

	for _, mount := range raw.Spec.Mounts {
		if mount.RepositoryRef == nil {
			continue
		}

		key := client.ObjectKey{Namespace: raw.Namespace, Name: mount.RepositoryRef.Name}

		repository := new(repositoriesv1alpha1.Repository)
		err := kube.Get(ctx, key, repository)
		if err != nil {
			return fmt.Errorf("get: %w", err)
		}

		admission, err := gate.Acquire(ctx, repository, holder, true)
		if err != nil {
			return err
		}

		if admission != volumeaccess.Admitted {
			releaseErr := ReleaseWorktreeMounts(ctx, kube, live, raw, nil)
			if releaseErr != nil {
				return releaseErr
			}

			releaseErr = ReleaseRepositoryMounts(ctx, kube, live, raw)
			if releaseErr != nil {
				return releaseErr
			}

			return conditions.Block(workspaceobj.ReasonRepositoryNotReady, "Repository is busy or not ready for mounting")
		}
	}

	return nil
}

// EnforceRunningWriteClaims re-admits every Worktree writable by ws.Pod and
// evicts the runtime Pod (after stopping Linux hot-mount helpers) if a
// Worktree already mounted by this Workspace lost its write holder.
func (ws *Workspace) EnforceRunningWriteClaims(
	ctx context.Context, kube client.Client, live client.Reader,
	fingerprint string,
	hotMounts *HotMounter,
	children ChildAccess,
) error {
	raw, resolved, pod := ws.Raw, ws.Plan, ws.Pod

	currentClaims := resolved.WriteClaims
	if runtimepods.PlanFingerprint(pod) != fingerprint {
		var err error

		currentClaims, err = podWriteClaims(pod)
		if err != nil {
			return err
		}
	}

	names := lo.Map(currentClaims, func(claim workspaceobj.WorkspaceWriteClaim, _ int) string {
		return claim.Worktree
	})
	slices.Sort(names)

	access := worktreeMountAccess(kube, live)

	for _, name := range slices.Compact(names) {
		worktree, err := getCached[repositoriesv1alpha1.Worktree](ctx, kube, client.ObjectKey{Namespace: raw.Namespace, Name: name})
		if err != nil {
			return fmt.Errorf("get: %w", err)
		}
		if worktree == nil {
			continue
		}

		holder := worktreeobj.WorkspaceHolder(raw, worktreeobj.Write)
		if heldInCache(worktree, holder) {
			continue
		}

		result, err := access.Admit(ctx, worktree, raw, holder)
		if err != nil {
			return err
		}
		if result.Admitted || result.Held {
			continue
		}

		reason, message := worktreeRefusal(worktree, result)

		inUse, err := workspaceUsesClaim(ctx, live, raw, pod, worktree.Status.VolumeClaimName)
		if err != nil {
			return err
		}
		if !inUse {
			// A newly requested writable mount conflicts; the runtime keeps running.
			return conditions.Block(reason, message)
		}

		// A Worktree this runtime already writes is held by someone else: stop writing first.
		if ws.IsLinux() {
			removed, err := hotMounts.RemoveAll(ctx, children, live, raw, ws.RunnerImage())
			if err != nil {
				return err
			}
			if !removed {
				return conditions.Block(reason, message)
			}
		}

		if pod.DeletionTimestamp == nil {
			// NOTICE: raw delete with a UID precondition, so a stale copy never deletes
			// a replacement Pod. Candidate to move to Pass.Delete.
			err = runtimepods.Delete(ctx, kube, pod)
			if err != nil {
				return fmt.Errorf("stop Workspace runtime after losing its Worktree writer: %w", err)
			}
		}

		return conditions.Block(reason, message)
	}

	return nil
}

// HasHotMountPods reports from the cache whether any hot-mount helper or
// cleanup Pod of ws exists.
func HasHotMountPods(ctx context.Context, kube client.Client, ws *workspacesv1alpha1.Workspace) (bool, error) {
	helpers, err := hotmountpods.FindManyHelpersOf(ctx, kube, ws)
	if err != nil {
		return false, fmt.Errorf("list hot Worktree mount Pods: %w", err)
	}

	cleanups, err := hotmountpods.FindManyCleanupsOf(ctx, kube, ws)
	if err != nil {
		return false, fmt.Errorf("list hot Worktree cleanup Pods: %w", err)
	}

	return len(helpers) > 0 || len(cleanups) > 0, nil
}

// WorktreeHolderIndex indexes Worktrees by the UIDs of the Workspaces in
// their hold set, so a Workspace finds the Worktrees it holds from the cache
// instead of listing every Worktree in its namespace.
const WorktreeHolderIndex = "rc.workspace.worktreeHolders"

// WorktreeHolderIndexValues extracts WorktreeHolderIndex values. An
// unreadable hold set indexes nothing; admission fails closed on it.
func WorktreeHolderIndexValues(object client.Object) []string {
	worktree, ok := object.(*repositoriesv1alpha1.Worktree)
	if !ok {
		return nil
	}

	state, err := worktreeobj.Decode(worktree)
	if err != nil {
		return nil
	}

	return lo.Uniq(lo.FilterMap(state.Holders, func(holder holdset.Holder, _ int) (string, bool) {
		return string(holder.UID), holder.Kind == worktreeobj.KindWorkspace && holder.UID != ""
	}))
}

// FindHeldWorktrees lists, from the cache, the Worktrees whose hold set
// names ws.
func FindHeldWorktrees(ctx context.Context, kube client.Client, ws *workspacesv1alpha1.Workspace) ([]repositoriesv1alpha1.Worktree, error) {
	held := new(repositoriesv1alpha1.WorktreeList)

	err := kube.List(ctx, held, client.InNamespace(ws.Namespace), client.MatchingFields{WorktreeHolderIndex: string(ws.UID)})
	if err != nil {
		return nil, fmt.Errorf("list Worktrees held by Workspace %s: %w", ws.Name, err)
	}

	return held.Items, nil
}

// ReleaseWorktreeMounts retains only the Worktree holders in keep (or releases
// every holder owned by ws when keep is nil). The candidates come from the
// cache through WorktreeHolderIndex; each change is a compare-and-swap on the
// live Worktree. A cached hold that keep already allows is skipped without a
// read. A hold the cache does not show yet is released on the pass its
// Worktree event starts: only ws adds or upgrades its own hold, and the
// Worktree watch maps every holder back to its Workspace.
func ReleaseWorktreeMounts(
	ctx context.Context, kube client.Client, live client.Reader,
	ws *workspacesv1alpha1.Workspace,
	keep map[string]holdset.Mode,
) error {
	held, err := FindHeldWorktrees(ctx, kube, ws)
	if err != nil {
		return err
	}

	key := worktreeobj.WorkspaceHolder(ws, worktreeobj.Read).Key()
	candidates := lo.Filter(held, func(worktree repositoriesv1alpha1.Worktree, _ int) bool {
		return holdNeedsRelease(&worktree, key, keep)
	})

	return worktreeMountAccess(kube, live).Retain(ctx, ws, candidates, keep)
}

// holdNeedsRelease reports whether the cached worktree shows the holder key
// in a mode keep no longer allows. An unreadable hold set reports true, so
// the live compare-and-swap decides.
func holdNeedsRelease(worktree *repositoriesv1alpha1.Worktree, key string, keep map[string]holdset.Mode) bool {
	state, err := worktreeobj.Decode(worktree)
	if err != nil {
		return true
	}

	existing, found := state.Find(key)
	if !found {
		return false
	}

	mode, kept := keep[worktree.Name]

	return !kept || (mode == worktreeobj.Read && existing.Mode == worktreeobj.Write)
}

// SyncLinuxHotMounts admits desired Worktree mounts, converges Linux hot-mount
// helper Pods through children, and releases stale Worktree holders once mounted.
func (ws *Workspace) SyncLinuxHotMounts(ctx context.Context, kube client.Client, live client.Reader, hotMounts *HotMounter, children ChildAccess, active bool) error {
	err := AdmitWorktreeMounts(ctx, kube, live, ws.Raw, ws.Plan.WorktreeMounts, workspaceobj.WorktreeModes(ws.Plan))
	if err != nil {
		return err
	}

	err = hotMounts.Sync(ctx, children, live, ws.Raw, ws.Pod, ws.Plan.HotMounts, active, ws.RunnerImage())
	if err != nil {
		return err
	}

	return ws.ReleaseOldWorktreeMounts(ctx, kube, live)
}

// ReleaseOldWorktreeMounts releases unmounted Worktrees and downgrades writers
// that became read-only. It acts on the holds the cache shows, so a
// steady-state pass reads nothing live; a hold the cache has not delivered
// yet is released by the pass its Worktree event starts.
func (ws *Workspace) ReleaseOldWorktreeMounts(ctx context.Context, kube client.Client, live client.Reader) error {
	return ReleaseWorktreeMounts(ctx, kube, live, ws.Raw, workspaceobj.WorktreeModes(ws.Plan))
}

// RepositoryHolderIndex indexes Repository access Leases by the UIDs of the
// Workspaces in their hold set, so a Workspace finds the Repositories it
// holds from the cache instead of listing every Repository in its namespace.
const RepositoryHolderIndex = "rc.workspace.repositoryHolders"

// RepositoryHolderIndexValues extracts RepositoryHolderIndex values. An
// unreadable hold set indexes nothing; the Repository controller's sweep
// fails closed on it.
func RepositoryHolderIndexValues(object client.Object) []string {
	lease, ok := object.(*coordinationv1.Lease)
	if !ok {
		return nil
	}

	state, err := volumeaccess.Decode(lease)
	if err != nil {
		return nil
	}

	return lo.Uniq(lo.FilterMap(state.Holders, func(holder holdset.Holder, _ int) (string, bool) {
		return string(holder.UID), holder.Kind == volumeaccess.KindWorkspace && holder.UID != ""
	}))
}

// FindHeldRepositoryLeases lists, from the cache, the Repository access
// Leases whose hold set names ws.
func FindHeldRepositoryLeases(ctx context.Context, kube client.Client, ws *workspacesv1alpha1.Workspace) ([]coordinationv1.Lease, error) {
	held := new(coordinationv1.LeaseList)

	err := kube.List(ctx, held, client.InNamespace(ws.Namespace), client.MatchingFields{RepositoryHolderIndex: string(ws.UID)})
	if err != nil {
		return nil, fmt.Errorf("list Repository access Leases held by Workspace %s: %w", ws.Name, err)
	}

	return held.Items, nil
}

// ReleaseRepositoryMounts drops ws's mount reservations from every Repository
// whose access Lease the cache shows ws holding; each release is a
// compare-and-swap on the live Lease. Call only after the runtime and
// hot-mount helpers are gone. A hold the cache does not show yet is released
// by the pass its Lease event starts, or, once ws is gone, by the Repository
// controller's sweep.
func ReleaseRepositoryMounts(ctx context.Context, kube client.Client, live client.Reader, ws *workspacesv1alpha1.Workspace) error {
	leases, err := FindHeldRepositoryLeases(ctx, kube, ws)
	if err != nil {
		return err
	}

	gate := repositoryGate(kube, live)
	key := volumeaccess.Holder(volumeaccess.KindWorkspace, ws, volumeaccess.Mount).Key()

	for index := range leases {
		err = gate.ReleaseLease(ctx, client.ObjectKeyFromObject(&leases[index]), key)
		if err != nil {
			return err
		}
	}

	return nil
}

// ReleaseAllClaims releases every Worktree and Repository mount holder of ws
// once the runtime Pod it controls and all hot-mount helpers and cleanup Pods are absent,
// verified live because a release lets another writer mount. It returns
// false, releasing nothing, while any of them remains.
func ReleaseAllClaims(
	ctx context.Context, kube client.Client, live client.Reader,
	ws *workspacesv1alpha1.Workspace,
	hotMounts *HotMounter,
	children ChildAccess,
	runnerImage string,
) (bool, error) {
	pod, err := runtimepods.FindOneLiveOf(ctx, live, ws)
	if err != nil {
		return false, fmt.Errorf("get: %w", err)
	}
	// A same-name Pod another owner controls never mounted ws's Worktrees.
	if pod != nil && metav1.IsControlledBy(pod, ws) {
		return false, nil
	}

	// RemoveAll verifies helper and cleanup Pod absence through the live
	// APIReader; cached absence must not release another writer into an old mount.
	removed, err := hotMounts.RemoveAll(ctx, children, live, ws, runnerImage)
	if err != nil || !removed {
		return false, err
	}

	err = ReleaseWorktreeMounts(ctx, kube, live, ws, nil)
	if err != nil {
		return false, err
	}

	err = ReleaseRepositoryMounts(ctx, kube, live, ws)
	if err != nil {
		return false, err
	}

	return true, nil
}

// heldInCache reports whether the cached worktree already records holder
// with its mode. Only the holder's own Workspace releases a hold, so a hold
// the cache shows is still held, and admitting it again would change nothing.
// A missing or stale hold falls through to the live admission.
func heldInCache(worktree *repositoriesv1alpha1.Worktree, holder holdset.Holder) bool {
	if worktreeobj.MountsClosed(worktree) {
		return false
	}

	state, err := worktreeobj.Decode(worktree)
	if err != nil {
		return false
	}

	existing, found := state.Find(holder.Key())

	return found && existing.Mode == holder.Mode
}

func worktreeRefusal(worktree *repositoriesv1alpha1.Worktree, result holdset.Result) (string, string) {
	if len(result.Conflicts) == 0 {
		return workspaceobj.ReasonWorktreeDeleting, "Worktree mount admission is closed"
	}

	holders := lo.Map(result.Conflicts, func(holder holdset.Holder, _ int) string {
		return holder.Kind + "/" + holder.Name
	})

	return workspaceobj.ReasonWorktreeInUse, "Worktree " + worktree.Name + " is held for writing by " + strings.Join(holders, ", ") + "; the writable mount starts after it is released"
}

func workspaceUsesClaim(ctx context.Context, live client.Reader, ws *workspacesv1alpha1.Workspace, pod *corev1.Pod, claimName string) (bool, error) {
	if claimName == "" {
		return false, nil
	}

	helpers, err := hotmountpods.FindManyHelpersLiveOf(ctx, live, ws)
	if err != nil {
		return false, fmt.Errorf("list: %w", err)
	}

	hasClaim := func(candidate corev1.Pod) bool {
		return slices.ContainsFunc(candidate.Spec.Volumes, func(v corev1.Volume) bool {
			return v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == claimName
		})
	}

	return hasClaim(*pod) || slices.ContainsFunc(helpers, hasClaim), nil
}

func podWriteClaims(pod *corev1.Pod) ([]workspaceobj.WorkspaceWriteClaim, error) {
	encoded := pod.Annotations[workspaceobj.WorkspaceWriteWorktreesAnnotation]
	if encoded == "" {
		return nil, nil
	}

	var names []string

	err := json.Unmarshal([]byte(encoded), &names)
	if err != nil {
		return nil, fmt.Errorf("decode Workspace runtime Pod write Worktrees: %w", err)
	}

	return lo.Map(names, func(name string, _ int) workspaceobj.WorkspaceWriteClaim {
		return workspaceobj.WorkspaceWriteClaim{Worktree: name}
	}), nil
}
