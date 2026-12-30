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
	"path"
	"strings"

	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	k8spodspec "github.com/nekomeowww/rc/pkg/k8s/podspec"
	"golang.org/x/exp/collection/set"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
)

const reasonNeedyNotConfigured = "NeedyNotConfigured"

type resolvedMount struct {
	volume      corev1.Volume
	volumeMount corev1.VolumeMount
	claim       *workspaceobj.WorkspaceWriteClaim
	initializer *workspaceobj.WorkspaceInitializer
}

// ResolveDependencies validates and resolves all read-only dependencies for ws
// (environments mounts, Worktree/Repository mounts, ConfigMap/Secret refs,
// credentials, lifecycle actions, services, and ServiceAccount) onto ws.Plan.
// It performs zero cluster writes.
func (ws *Workspace) ResolveDependencies(ctx context.Context, kube client.Reader) error {
	raw, resolved := ws.Raw, ws.Plan

	err := resolved.MountEnvironments(raw)
	if err != nil {
		return err
	}

	err = workspaceobj.PlanMountConstraints(raw.Spec.Mounts, resolved.Runtime.OS(), resolved.LXCFSDir)
	if err != nil {
		return err
	}

	initializerNames := make(set.Set[string])
	worktreeRootMountIndexes := make(map[string]int)
	hotWorktreeNames := make(set.Set[string])
	runnerImage := resolved.ManagerConfig.WorktreeInitializerImage

	for _, mount := range raw.Spec.Mounts {
		entry, err := resolveMount(ctx, kube, raw.Namespace, mount, resolved.Runtime, runnerImage)
		if err != nil {
			return err
		}

		if mount.WorktreeRef != nil {
			hotMounted, err := captureWorktreeMount(ctx, kube, raw.Namespace, mount, entry, resolved, hotWorktreeNames)
			if err != nil {
				return err
			}
			if hotMounted {
				continue
			}
		}

		resolved.Volumes = append(resolved.Volumes, entry.volume)
		resolved.VolumeMounts = append(resolved.VolumeMounts, entry.volumeMount)

		if mount.WorktreeRef != nil && entry.volumeMount.SubPath != "" {
			rootMountPath := resolved.Runtime.MountPath(worktreeobj.VolumeRootMountPath(mount.WorktreeRef.Name))
			if index, exists := worktreeRootMountIndexes[rootMountPath]; exists {
				// Native Git metadata is shared by every visible mount of the same
				// Worktree, so its hidden root must be writable when any mount is writable.
				if resolved.VolumeMounts[index].ReadOnly && !entry.volumeMount.ReadOnly {
					resolved.VolumeMounts[index].Name = entry.volumeMount.Name
					resolved.VolumeMounts[index].ReadOnly = false
				}
			} else {
				resolved.VolumeMounts = append(resolved.VolumeMounts, corev1.VolumeMount{
					Name:      entry.volumeMount.Name,
					MountPath: rootMountPath,
					ReadOnly:  entry.volumeMount.ReadOnly,
				})
				worktreeRootMountIndexes[rootMountPath] = len(resolved.VolumeMounts) - 1
			}
		}

		if entry.claim != nil {
			resolved.WriteClaims = append(resolved.WriteClaims, *entry.claim)
		}

		if entry.initializer != nil {
			if resolved.Runtime.OS() == corev1.Windows {
				// Windows initializers execute inside the main runtime image.
				entry.initializer.Image = resolved.Image
			}

			if !initializerNames.Contains(entry.initializer.Name) {
				resolved.Initializers = append(resolved.Initializers, *entry.initializer)
				initializerNames.Insert(entry.initializer.Name)
			}
		}
	}

	for index, ref := range raw.Spec.ConfigMapRefs {
		key := client.ObjectKey{Namespace: raw.Namespace, Name: ref.Name}

		_, err = requireCached[corev1.ConfigMap](ctx, kube, key, workspaceobj.ReasonConfigMapNotFound, "Referenced ConfigMap "+ref.Name+" does not exist")
		if err != nil {
			return err
		}

		volumeName := fmt.Sprintf("config-%d", index)
		resolved.Volumes = append(resolved.Volumes, corev1.Volume{Name: volumeName, ConfigMap: &corev1.ConfigMapVolumeSource{Name: ref.Name}})
		resolved.VolumeMounts = append(resolved.VolumeMounts, corev1.VolumeMount{Name: volumeName, MountPath: resolved.Runtime.ConfigMapMountPath(ref.Name), ReadOnly: true})
	}

	for index, ref := range raw.Spec.SecretRefs {
		key := client.ObjectKey{Namespace: raw.Namespace, Name: ref.Name}

		_, err = requireCached[corev1.Secret](ctx, kube, key, workspaceobj.ReasonSecretNotFound, "Referenced Secret "+ref.Name+" does not exist")
		if err != nil {
			return err
		}

		volumeName := fmt.Sprintf("secret-%d", index)
		secretMode := k8spodspec.SecretFileMode
		resolved.Volumes = append(resolved.Volumes, corev1.Volume{Name: volumeName, Secret: &corev1.SecretVolumeSource{SecretName: ref.Name, DefaultMode: &secretMode}})
		resolved.VolumeMounts = append(resolved.VolumeMounts, corev1.VolumeMount{Name: volumeName, MountPath: resolved.Runtime.SecretMountPath(ref.Name), ReadOnly: true})
	}

	credentials, err := workspaceobj.ResolveWorkspaceCredentials(
		ctx, kube,
		raw.Namespace,
		raw.Spec.AgentCredentialRefs,
		raw.Spec.CredentialRefs,
		resolved.Runtime,
	)
	if err != nil {
		return err
	}

	resolved.ApplyCredentials(credentials)

	initializers, beforeStop, err := workspaceobj.PlanLifecycle(raw.Spec.Lifecycle, resolved.Image)
	if err != nil {
		return err
	}

	resolved.Initializers = append(resolved.Initializers, initializers...)
	resolved.BeforeStop = append(resolved.BeforeStop, beforeStop...)

	err = ws.ResolveServices(ctx, kube)
	if err != nil {
		return err
	}

	resolved.ServiceAccount, resolved.AutomountSAToken = workspaceobj.PlanServiceAccount(
		raw,
		resolved.Runtime,
		resolved.ManagerConfig.AutomountServiceAccountToken(),
	)

	return nil
}

// ResolveServices compiles Workspace services and verifies that every required
// referenced Secret and ConfigMap exists.
func (ws *Workspace) ResolveServices(ctx context.Context, kube client.Reader) error {
	raw, resolved := ws.Raw, ws.Plan

	if raw.Spec.Needy != nil && raw.Spec.Needy.Executor != nil {
		needyImg := resolved.ManagerConfig.Effective.Needy.Image
		if needyImg == "" {
			return conditions.Block(reasonNeedyNotConfigured, "The manager has no needy image (--needy-image)")
		}

		resolved.NeedyImage = needyImg
	}

	services, environment, reason, message := workspaceobj.CompileWorkspaceServices(raw)
	if reason != "" {
		return conditions.Block(reason, message)
	}

	for _, variable := range environment {
		if source := variable.ValueFrom; source.SecretKeyRef != nil {
			if source.SecretKeyRef.Optional != nil && *source.SecretKeyRef.Optional {
				continue
			}

			_, err := requireCached[corev1.Secret](
				ctx, kube, client.ObjectKey{Namespace: raw.Namespace, Name: source.SecretKeyRef.Name},
				workspaceobj.ReasonSecretNotFound, "Secret "+source.SecretKeyRef.Name+" referenced by a service variable does not exist",
			)
			if err != nil {
				return err
			}
		} else {
			if source.ConfigMapKeyRef.Optional != nil && *source.ConfigMapKeyRef.Optional {
				continue
			}

			_, err := requireCached[corev1.ConfigMap](
				ctx, kube, client.ObjectKey{Namespace: raw.Namespace, Name: source.ConfigMapKeyRef.Name},
				workspaceobj.ReasonConfigMapNotFound, "ConfigMap "+source.ConfigMapKeyRef.Name+" referenced by a service variable does not exist",
			)
			if err != nil {
				return err
			}
		}
	}

	resolved.Services = services
	resolved.ServiceEnvironment = environment

	return nil
}

func captureWorktreeMount(ctx context.Context, kube client.Reader, namespace string, mount workspacesv1alpha1.WorkspaceMount, entry resolvedMount, resolved *workspaceobj.ResolvedWorkspace, hotWorktreeNames set.Set[string]) (bool, error) {
	// The cache is enough here: before a Pod mounts the Worktree, admission
	// either records this Workspace's hold on the live object or finds it in
	// the cache, and a held Worktree cannot close its mounts.
	captured, err := getCached[repositoriesv1alpha1.Worktree](ctx, kube, client.ObjectKey{Namespace: namespace, Name: mount.WorktreeRef.Name})
	if err != nil {
		return false, fmt.Errorf("get: %w", err)
	}
	if captured == nil {
		return false, conditions.Block(workspaceobj.ReasonWorktreeDeleting, "Worktree changed while resolving the mount")
	}
	if captured.Status.VolumeClaimName != entry.volume.PersistentVolumeClaim.ClaimName || worktreeobj.MountsClosed(captured) {
		return false, conditions.Block(workspaceobj.ReasonWorktreeDeleting, "Worktree changed while resolving the mount")
	}

	resolved.WorktreeMounts = append(resolved.WorktreeMounts, captured)
	if resolved.Runtime.OS() != corev1.Linux {
		return false, nil
	}

	if !resolved.HotMountsEnabled() {
		// The runtime cannot receive hot mounts, so the Worktree is a static
		// Pod volume, and a mount change replaces the Pod.
		resolved.StaticWorktreeMounts = append(resolved.StaticWorktreeMounts, mount)
		return false, nil
	}

	if hotWorktreeNames.Contains(mount.WorktreeRef.Name) {
		return false, conditions.Block(workspaceobj.ReasonDuplicateHotMount, "A hot-mount Workspace can mount each Worktree only once")
	}

	hotWorktreeNames.Insert(mount.WorktreeRef.Name)

	if worktreeobj.Deferred(captured) {
		resolved.StaticWorktreeMounts = append(resolved.StaticWorktreeMounts, mount)
		return false, nil
	}

	resolved.HotMounts = append(resolved.HotMounts, workspaceobj.HotWorktreeMount{
		Name:      mount.Name,
		Worktree:  mount.WorktreeRef.Name,
		Path:      path.Clean(mount.Path),
		ClaimName: entry.volume.PersistentVolumeClaim.ClaimName,
		SubPath:   entry.volumeMount.SubPath,
		ReadOnly:  mount.ReadOnly,
	})
	if entry.claim != nil {
		resolved.WriteClaims = append(resolved.WriteClaims, *entry.claim)
	}

	return true, nil
}

func resolveMount(ctx context.Context, kube client.Reader, namespace string, mount workspacesv1alpha1.WorkspaceMount, platform podspec.Runtime, runnerImage string) (resolvedMount, error) {
	cleanPath, err := workspaceobj.PlanMountPath(mount)
	if err != nil {
		return resolvedMount{}, err
	}

	entry := resolvedMount{
		volume:      corev1.Volume{Name: mount.Name},
		volumeMount: corev1.VolumeMount{Name: mount.Name, MountPath: platform.MountPath(path.Join(workspaceRootMountPath, cleanPath)), ReadOnly: mount.ReadOnly},
	}

	if mount.WorktreeRef != nil {
		return resolveWorktreeMount(ctx, kube, namespace, mount, entry, platform, runnerImage)
	}

	if mount.RepositoryRef != nil {
		key := client.ObjectKey{Namespace: namespace, Name: mount.RepositoryRef.Name}

		repository, err := requireCached[repositoriesv1alpha1.Repository](ctx, kube, key, workspaceobj.ReasonRepositoryNotFound, "Mounted Repository "+mount.RepositoryRef.Name+" does not exist")
		if err != nil {
			return entry, err
		}

		if !meta.IsStatusConditionTrue(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady) || repository.Status.VolumeClaimName == "" {
			return entry, conditions.Block(workspaceobj.ReasonRepositoryNotReady, "Mounted Repository "+repository.Name+" is not ready")
		}

		// NOTICE: keep PVC.ReadOnly=false and enforce read-only on VolumeMount
		// so XFS block devices are not superblock-poisoned RO on the node.
		entry.volume.PersistentVolumeClaim = &corev1.PersistentVolumeClaimVolumeSource{ClaimName: repository.Status.VolumeClaimName, ReadOnly: false}
		entry.volumeMount.ReadOnly = true

		return entry, nil
	}

	return entry, conditions.Block(workspaceobj.ReasonInvalidMount, "Mount "+mount.Name+" has no source")
}

func resolveWorktreeMount(ctx context.Context, kube client.Reader, namespace string, mount workspacesv1alpha1.WorkspaceMount, entry resolvedMount, platform podspec.Runtime, runnerImage string) (resolvedMount, error) {
	key := client.ObjectKey{Namespace: namespace, Name: mount.WorktreeRef.Name}

	worktree, err := requireCached[repositoriesv1alpha1.Worktree](ctx, kube, key, workspaceobj.ReasonWorktreeNotFound, "Mounted Worktree "+mount.WorktreeRef.Name+" does not exist")
	if err != nil {
		return entry, err
	}
	if worktreeobj.MountsClosed(worktree) {
		return entry, conditions.Block(workspaceobj.ReasonWorktreeDeleting, "Mounted Worktree "+worktree.Name+" is being deleted or has lost its storage")
	}

	worktreeReady := meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
	deferred := worktreeobj.Deferred(worktree)
	volumeReady := meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionVolumeReady)

	if (!worktreeReady && (!deferred || !volumeReady)) || worktree.Status.VolumeClaimName == "" {
		return entry, conditions.Block(workspaceobj.ReasonWorktreeNotReady, "Mounted Worktree "+worktree.Name+" is not ready")
	}

	// NOTICE: keep PVC.ReadOnly=false and enforce read-only on VolumeMount
	// so XFS block devices are not superblock-poisoned RO on the node.
	entry.volume.PersistentVolumeClaim = &corev1.PersistentVolumeClaimVolumeSource{ClaimName: worktree.Status.VolumeClaimName, ReadOnly: false}

	if cleanWorktreePath := path.Clean(worktree.Status.WorktreePath); cleanWorktreePath != repositoryRootMountPath {
		entry.volumeMount.SubPath = strings.TrimPrefix(cleanWorktreePath, repositoryRootMountPath+"/")
	}

	if deferred && !worktreeReady {
		if mount.ReadOnly {
			return entry, conditions.Block(workspaceobj.ReasonWorktreeNotReady, "Deferred Worktree initialization requires a writable mount")
		}

		action := worktreeobj.Action(worktree.Spec.Branch, entry.volumeMount.MountPath)
		if platform.OS() == corev1.Windows {
			action = worktreeobj.WindowsAction(worktree.Spec.Branch, entry.volumeMount.MountPath)
		}

		entry.initializer = &workspaceobj.WorkspaceInitializer{
			Name:   worktreeobj.ContainerName(worktree.Namespace, worktree.Name, worktree.UID),
			Image:  runnerImage,
			Action: action,
		}
	}

	if !mount.ReadOnly {
		entry.claim = &workspaceobj.WorkspaceWriteClaim{Worktree: worktree.Name}
	}

	return entry, nil
}
