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
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/hotmountpods"
	"github.com/nekomeowww/rc/internal/models/runtimepods"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/repositoryaccess"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

func worktreeMountAccess(session reconcilex.Session) worktrees.MountAccess {
	return worktrees.MountAccess{
		Client: session.Kube().Client(),
		Reader: session.Kube().LiveReader(),
	}
}

func repositoryGate(session reconcilex.Session) repositoryaccess.Gate {
	return repositoryaccess.Gate{
		Client: session.Kube().Client(),
		Reader: session.Kube().LiveReader(),
	}
}

// AdmitWorktreeMounts records every read-only and writable Worktree holder
// before runtime or hot-mount creation, in name order. A refusal is returned
// as a *workspaces.BlockedError.
func AdmitWorktreeMounts(
	session reconcilex.Session,
	ws *workspacesv1alpha1.Workspace,
	targets []*repositoriesv1alpha1.Worktree,
	modes map[string]holdset.Mode,
) error {
	ordered := slices.Clone(targets)
	slices.SortFunc(ordered, func(left, right *repositoriesv1alpha1.Worktree) int {
		return strings.Compare(left.Name, right.Name)
	})

	access := worktreeMountAccess(session)

	for _, worktree := range ordered {
		mode := modes[worktree.Name]
		if mode == "" {
			mode = worktrees.Read
		}

		holder := worktrees.WorkspaceHolder(ws, mode)
		if heldInCache(worktree, holder) {
			continue
		}

		result, err := access.Admit(session, worktree, ws, holder)
		if err != nil {
			return err
		}
		if !result.Admitted {
			reason, message := worktreeRefusal(worktree, result)
			return workspaceobj.Block(reason, message)
		}
	}

	return nil
}

// AdmitAllMountClaims acquires both Worktree and Repository mount reservations
// before creating a runtime Pod, releasing any partial holders on conflict so
// an uncreated Workspace never blocks other writers or Repository maintenance.
func (ws *Workspace) AdmitAllMountClaims(session reconcilex.Session) error {
	raw := ws.Raw

	err := AdmitWorktreeMounts(session, raw, ws.Plan.WorktreeMounts, workspaceobj.WorktreeModes(ws.Plan))
	if err != nil {
		blocker, ok := workspaceobj.AsBlockedError(err)
		if ok && blocker.Reason == workspaceobj.ReasonWorktreeInUse {
			// A writer conflict must not keep partial holders that block others.
			releaseErr := ReleaseWorktreeMounts(session, raw, nil)
			if releaseErr != nil {
				return releaseErr
			}
		}

		return err
	}

	gate := repositoryGate(session)
	holder := repositoryaccess.Holder(repositoryaccess.KindWorkspace, raw, repositoryaccess.Mount)

	for _, mount := range raw.Spec.Mounts {
		if mount.RepositoryRef == nil {
			continue
		}

		key := client.ObjectKey{Namespace: raw.Namespace, Name: mount.RepositoryRef.Name}

		repository, err := session.Kube().GetCachedOne[*repositoriesv1alpha1.Repository](session, key)
		if err != nil {
			return fmt.Errorf("get: %w", err)
		}

		admission, err := gate.Acquire(session, repository, holder, true)
		if err != nil {
			return err
		}

		if admission != repositoryaccess.Admitted {
			releaseErr := ReleaseWorktreeMounts(session, raw, nil)
			if releaseErr != nil {
				return releaseErr
			}

			releaseErr = ReleaseRepositoryMounts(session, raw)
			if releaseErr != nil {
				return releaseErr
			}

			return workspaceobj.Block(workspaceobj.ReasonRepositoryNotReady, "Repository is busy or not ready for mounting")
		}
	}

	return nil
}

// EnforceRunningWriteClaims re-admits every Worktree writable by ws.Pod and
// evicts the runtime Pod (after stopping Linux hot-mount helpers) if a
// Worktree already mounted by this Workspace lost its write holder.
func (ws *Workspace) EnforceRunningWriteClaims(
	session reconcilex.Session,
	expectedTopology string,
	hotMounts *HotMounter,
) error {
	raw, resolved, pod := ws.Raw, ws.Plan, ws.Pod

	currentClaims := resolved.WriteClaims
	if pod.Annotations[workspaceobj.WorkspaceTopologyAnnotation] != expectedTopology {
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

	access := worktreeMountAccess(session)

	for _, name := range slices.Compact(names) {
		worktree, err := getCached[repositoriesv1alpha1.Worktree](session, client.ObjectKey{Namespace: raw.Namespace, Name: name})
		if err != nil {
			return fmt.Errorf("get: %w", err)
		}
		if worktree == nil {
			continue
		}

		holder := worktrees.WorkspaceHolder(raw, worktrees.Write)
		if heldInCache(worktree, holder) {
			continue
		}

		result, err := access.Admit(session, worktree, raw, holder)
		if err != nil {
			return err
		}
		if result.Admitted || result.Held {
			continue
		}

		reason, message := worktreeRefusal(worktree, result)

		inUse, err := workspaceUsesClaim(session, raw, pod, worktree.Status.VolumeClaimName)
		if err != nil {
			return err
		}
		if !inUse {
			// A newly requested writable mount conflicts; the runtime keeps running.
			return workspaceobj.Block(reason, message)
		}

		// A Worktree this runtime already writes is held by someone else: stop writing first.
		if ws.IsLinux() {
			removed, err := hotMounts.RemoveAll(session, raw, ws.RunnerImage())
			if err != nil {
				return err
			}
			if !removed {
				return workspaceobj.Block(reason, message)
			}
		}

		if pod.DeletionTimestamp == nil {
			err = runtimepods.Delete(session, pod)
			if err != nil {
				return fmt.Errorf("stop Workspace runtime after losing its Worktree writer: %w", err)
			}
		}

		return workspaceobj.Block(reason, message)
	}

	return nil
}

// HasHotMountPods reports from the cache whether any hot-mount helper or
// cleanup Pod of ws exists.
func HasHotMountPods(session reconcilex.Session, ws *workspacesv1alpha1.Workspace) (bool, error) {
	helpers, err := hotmountpods.FindManyHelpersOf(session, ws)
	if err != nil {
		return false, fmt.Errorf("list hot Worktree mount Pods: %w", err)
	}

	cleanups, err := hotmountpods.FindManyCleanupsOf(session, ws)
	if err != nil {
		return false, fmt.Errorf("list hot Worktree cleanup Pods: %w", err)
	}

	return len(helpers) > 0 || len(cleanups) > 0, nil
}

// CheckHotMountsGone verifies outside the informer cache that no hot-mount
// helper or cleanup Pods remain for ws.
func CheckHotMountsGone(session reconcilex.Session, ws *workspacesv1alpha1.Workspace) (bool, error) {
	helpers, err := hotmountpods.FindManyHelpersLiveOf(session, ws)
	if err != nil {
		return false, fmt.Errorf("list: %w", err)
	}
	if len(helpers) > 0 {
		return false, nil
	}

	cleanups, err := hotmountpods.FindManyCleanupsLiveOf(session, ws)
	if err != nil {
		return false, fmt.Errorf("list: %w", err)
	}

	return len(cleanups) == 0, nil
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

	state, err := worktrees.Decode(worktree)
	if err != nil {
		return nil
	}

	return lo.Uniq(lo.FilterMap(state.Holders, func(holder holdset.Holder, _ int) (string, bool) {
		return string(holder.UID), holder.Kind == worktrees.KindWorkspace && holder.UID != ""
	}))
}

// FindHeldWorktrees lists, from the cache, the Worktrees whose hold set
// names ws.
func FindHeldWorktrees(session reconcilex.Session, ws *workspacesv1alpha1.Workspace) ([]repositoriesv1alpha1.Worktree, error) {
	held := new(repositoriesv1alpha1.WorktreeList)

	err := session.Kube().Client().List(session, held, client.InNamespace(ws.Namespace), client.MatchingFields{WorktreeHolderIndex: string(ws.UID)})
	if err != nil {
		return nil, fmt.Errorf("list Worktrees held by Workspace %s: %w", ws.Name, err)
	}

	return held.Items, nil
}

// ReleaseWorktreeMounts retains only the Worktree holders in keep (or releases
// every holder owned by ws when keep is nil). The candidates come from the
// cache through WorktreeHolderIndex; each change is a compare-and-swap on the
// live Worktree. A hold the cache does not show yet is released on the pass
// its Worktree event starts.
func ReleaseWorktreeMounts(
	session reconcilex.Session,
	ws *workspacesv1alpha1.Workspace,
	keep map[string]holdset.Mode,
) error {
	candidates, err := FindHeldWorktrees(session, ws)
	if err != nil {
		return err
	}

	return worktreeMountAccess(session).Retain(session, ws, candidates, keep)
}

// SyncLinuxHotMounts admits desired Worktree mounts, converges Linux hot-mount
// helper Pods (cached), and releases stale Worktree holders once mounted.
func (ws *Workspace) SyncLinuxHotMounts(session reconcilex.Session, hotMounts *HotMounter, active bool) error {
	err := AdmitWorktreeMounts(session, ws.Raw, ws.Plan.WorktreeMounts, workspaceobj.WorktreeModes(ws.Plan))
	if err != nil {
		return err
	}

	err = hotMounts.Sync(session, ws.Raw, ws.Pod, ws.Plan.HotMounts, active, ws.RunnerImage())
	if err != nil {
		return err
	}

	return ws.ReleaseOldWorktreeMounts(session)
}

// ReleaseOldWorktreeMounts releases unmounted Worktrees and downgrades writers
// that became read-only, checkpointing the reconciled mount generation on
// ws.Pod so steady-state Ready passes skip live Worktree scans.
func (ws *Workspace) ReleaseOldWorktreeMounts(session reconcilex.Session) error {
	const annotation = metadata.AnnotationWorkspaceWorktreeMountGeneration

	generation := strconv.FormatInt(ws.Raw.Generation, 10)
	if ws.Pod.Annotations[annotation] == generation {
		return nil
	}

	err := ReleaseWorktreeMounts(session, ws.Raw, workspaceobj.WorktreeModes(ws.Plan))
	if err != nil {
		return err
	}

	before := ws.Pod.DeepCopy()
	if ws.Pod.Annotations == nil {
		ws.Pod.Annotations = make(map[string]string)
	}

	ws.Pod.Annotations[annotation] = generation

	err = runtimepods.PatchWithOptimisticLock(session, before, ws.Pod)
	if err != nil {
		return fmt.Errorf("patch: %w", err)
	}

	return nil
}

// ReleaseRepositoryMounts drops ws's mount reservations from every Repository
// in its namespace. Call only after the runtime and hot-mount helpers are gone.
func ReleaseRepositoryMounts(session reconcilex.Session, ws *workspacesv1alpha1.Workspace) error {
	repositories, err := session.Kube().ListMany[*repositoriesv1alpha1.RepositoryList](session, client.InNamespace(ws.Namespace))
	if err != nil {
		return fmt.Errorf("list Repositories to release Workspace mounts: %w", err)
	}

	gate := repositoryGate(session)
	key := repositoryaccess.Holder(repositoryaccess.KindWorkspace, ws, repositoryaccess.Mount).Key()

	for index := range repositories.Items {
		err = gate.Release(session, &repositories.Items[index], key)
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
	session reconcilex.Session,
	ws *workspacesv1alpha1.Workspace,
	hotMounts *HotMounter,
	runnerImage string,
) (bool, error) {
	pod, err := runtimepods.FindOneLiveOf(session, ws)
	if err != nil {
		return false, fmt.Errorf("get: %w", err)
	}
	// A same-name Pod another owner controls never mounted ws's Worktrees.
	if pod != nil && metav1.IsControlledBy(pod, ws) {
		return false, nil
	}

	// RemoveAll verifies helper and cleanup Pod absence through the live
	// APIReader; cached absence must not release another writer into an old mount.
	removed, err := hotMounts.RemoveAll(session, ws, runnerImage)
	if err != nil || !removed {
		return false, err
	}

	err = ReleaseWorktreeMounts(session, ws, nil)
	if err != nil {
		return false, err
	}

	err = ReleaseRepositoryMounts(session, ws)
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
	if worktrees.MountsClosed(worktree) {
		return false
	}

	state, err := worktrees.Decode(worktree)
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

	return workspaceobj.ReasonWorktreeInUse, fmt.Sprintf(
		"Worktree %s is held for writing by %s; the writable mount starts after it is released",
		worktree.Name,
		strings.Join(holders, ", "),
	)
}

func workspaceUsesClaim(session reconcilex.Session, ws *workspacesv1alpha1.Workspace, pod *corev1.Pod, claimName string) (bool, error) {
	if claimName == "" {
		return false, nil
	}

	helpers, err := hotmountpods.FindManyHelpersLiveOf(session, ws)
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
