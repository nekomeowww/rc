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

package workspacemodel

import (
	"context"
	"fmt"
	"path"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

// RepositoryRootMountPath is the repository checkout root inside its source volume.
const RepositoryRootMountPath = "/repository"

// ReasonWorktreeDeleting identifies a closed mount that must not block suspension.
const ReasonWorktreeDeleting = "WorktreeDeleting"

// MountQuery holds the common inputs for projecting a Workspace's mount sources.
type MountQuery struct {
	Reader      client.Reader
	LiveReader  client.Reader
	Image       string
	Namespace   string
	Runtime     rcplatform.Runtime
	RunnerImage string
}

// PodMounts contains the volume projections and admission inputs of the
// Workspace's explicit mounts, ConfigMaps and Secrets, in spec order.
type PodMounts struct {
	Volumes              []corev1.Volume
	VolumeMounts         []corev1.VolumeMount
	WorktreeMounts       []*repositoriesv1alpha1.Worktree
	StaticWorktreeMounts []workspacesv1alpha1.WorkspaceMount
	HotMounts            []workspaceobj.HotWorktreeMount
	WriteClaims          []workspaceobj.WorkspaceWriteClaim
	Initializers         []workspaceobj.WorkspaceInitializer
}

// ResolvePodMounts confirms each Worktree's storage identity with the live reader.
// A closing Worktree may reject a mount while suspension still needs the
// preceding admissions for cleanup. Return that prefix alongside the error.
func (q MountQuery) ResolvePodMounts(ctx context.Context, spec *workspacesv1alpha1.WorkspaceSpec) (PodMounts, error) {
	var result PodMounts

	initializerNames := make(map[string]struct{})
	worktreeRootMountIndexes := make(map[string]int)
	hotWorktreeNames := make(map[string]struct{})

	for _, mount := range spec.Mounts {
		projected, err := q.resolve(ctx, mount)
		if err != nil {
			return result, err
		}

		volume, volumeMount := projected.Volume, projected.VolumeMount
		claim, initializer := projected.WriteClaim, projected.Initializer

		if mount.WorktreeRef != nil {
			captured := new(repositoriesv1alpha1.Worktree)

			err := q.LiveReader.Get(ctx, client.ObjectKey{Namespace: q.Namespace, Name: mount.WorktreeRef.Name}, captured)
			if err != nil {
				return result, fmt.Errorf("get: %w", err)
			}

			if captured.Status.VolumeClaimName != volume.PersistentVolumeClaim.ClaimName || worktrees.MountsClosed(captured) {
				return result, workspaceobj.PermanentRejection(ReasonWorktreeDeleting, "Worktree changed while resolving the mount")
			}

			result.WorktreeMounts = append(result.WorktreeMounts, captured)
		}

		if q.Runtime.OS() == corev1.Linux && mount.WorktreeRef != nil {
			if _, duplicate := hotWorktreeNames[mount.WorktreeRef.Name]; duplicate {
				return result, workspaceobj.PermanentRejection("DuplicateHotMount", "A hot-mount Workspace can mount each Worktree only once")
			}

			hotWorktreeNames[mount.WorktreeRef.Name] = struct{}{}

			if projected.Deferred {
				result.StaticWorktreeMounts = append(result.StaticWorktreeMounts, mount)
			} else {
				result.HotMounts = append(result.HotMounts, workspaceobj.HotWorktreeMount{
					Name:      mount.Name,
					Worktree:  mount.WorktreeRef.Name,
					Path:      path.Clean(mount.Path),
					ClaimName: volume.PersistentVolumeClaim.ClaimName,
					SubPath:   volumeMount.SubPath,
					ReadOnly:  mount.ReadOnly,
				})
				if claim != nil {
					result.WriteClaims = append(result.WriteClaims, *claim)
				}

				continue
			}
		}

		result.Volumes = append(result.Volumes, volume)

		result.VolumeMounts = append(result.VolumeMounts, volumeMount)

		if mount.WorktreeRef != nil && volumeMount.SubPath != "" {
			rootMountPath := q.Runtime.MountPath(worktrees.VolumeRootMountPath(mount.WorktreeRef.Name))
			if index, exists := worktreeRootMountIndexes[rootMountPath]; exists {
				// Native Git metadata is shared by every visible mount of the same
				// Worktree, so its hidden root must be writable when any mount is writable.
				if result.VolumeMounts[index].ReadOnly && !volumeMount.ReadOnly {
					result.VolumeMounts[index].Name = volumeMount.Name
					result.VolumeMounts[index].ReadOnly = false
				}
			} else {
				result.VolumeMounts = append(result.VolumeMounts, corev1.VolumeMount{
					Name:      volumeMount.Name,
					MountPath: rootMountPath,
					ReadOnly:  volumeMount.ReadOnly,
				})
				worktreeRootMountIndexes[rootMountPath] = len(result.VolumeMounts) - 1
			}
		}

		if claim != nil {
			result.WriteClaims = append(result.WriteClaims, *claim)
		}

		if initializer != nil {
			if q.Runtime.OS() == corev1.Windows {
				// Windows initializers execute inside the main runtime image.
				initializer.Image = q.Image
			}

			if _, exists := initializerNames[initializer.Name]; !exists {
				result.Initializers = append(result.Initializers, *initializer)
				initializerNames[initializer.Name] = struct{}{}
			}
		}
	}

	for index, reference := range spec.ConfigMapRefs {
		configMap := new(corev1.ConfigMap)

		err := q.Reader.Get(ctx, types.NamespacedName{Name: reference.Name, Namespace: q.Namespace}, configMap)
		if err != nil {
			if errors.IsNotFound(err) {
				return result, workspaceobj.RetryableRejection("ConfigMapNotFound", fmt.Sprintf("Referenced ConfigMap %s does not exist", reference.Name))
			}

			return result, fmt.Errorf("get Workspace ConfigMap: %w", err)
		}

		volumeName := fmt.Sprintf("config-%d", index)
		result.Volumes = append(result.Volumes, corev1.Volume{Name: volumeName, ConfigMap: &corev1.ConfigMapVolumeSource{Name: reference.Name}})
		result.VolumeMounts = append(result.VolumeMounts, corev1.VolumeMount{Name: volumeName, MountPath: q.Runtime.ConfigMapMountPath(reference.Name), ReadOnly: true})
	}

	for index, reference := range spec.SecretRefs {
		secret := new(corev1.Secret)

		err := q.Reader.Get(ctx, types.NamespacedName{Name: reference.Name, Namespace: q.Namespace}, secret)
		if err != nil {
			if errors.IsNotFound(err) {
				return result, workspaceobj.RetryableRejection("SecretNotFound", fmt.Sprintf("Referenced Secret %s does not exist", reference.Name))
			}

			return result, fmt.Errorf("get Workspace Secret: %w", err)
		}

		volumeName := fmt.Sprintf("secret-%d", index)
		result.Volumes = append(result.Volumes, corev1.Volume{Name: volumeName, Secret: &corev1.SecretVolumeSource{SecretName: reference.Name}})
		result.VolumeMounts = append(result.VolumeMounts, corev1.VolumeMount{Name: volumeName, MountPath: q.Runtime.SecretMountPath(reference.Name), ReadOnly: true})
	}

	return result, nil
}

// mountProjection is a Pod volume and its optional worktree admission and bootstrap requirements.
type mountProjection struct {
	Deferred    bool
	Volume      corev1.Volume
	VolumeMount corev1.VolumeMount
	WriteClaim  *workspaceobj.WorkspaceWriteClaim
	Initializer *workspaceobj.WorkspaceInitializer
}

// resolve checks the cached source's readiness and projects it into a Pod mount.
// Admission still requires live confirmation of the Worktree's storage identity.
func (q MountQuery) resolve(ctx context.Context, mount workspacesv1alpha1.WorkspaceMount) (mountProjection, error) {
	cleanPath, err := workspaceobj.PlanMountPath(mount)
	if err != nil {
		return mountProjection{}, err
	}

	volume := corev1.Volume{Name: mount.Name}

	volumeMount := corev1.VolumeMount{Name: mount.Name, MountPath: q.Runtime.MountPath(path.Join("/workspace", cleanPath)), ReadOnly: mount.ReadOnly}

	if mount.WorktreeRef != nil { //nolint:nestif // legacy multi-step branch
		worktree := new(repositoriesv1alpha1.Worktree)

		key := types.NamespacedName{Name: mount.WorktreeRef.Name, Namespace: q.Namespace}

		err := q.Reader.Get(ctx, key, worktree)
		if err != nil {
			if errors.IsNotFound(err) {
				return mountProjection{}, workspaceobj.RetryableRejection("WorktreeNotFound", fmt.Sprintf("Mounted Worktree %s does not exist", mount.WorktreeRef.Name))
			}

			return mountProjection{}, fmt.Errorf("get mounted Worktree: %w", err)
		}

		if worktrees.MountsClosed(worktree) {
			return mountProjection{}, workspaceobj.PermanentRejection(ReasonWorktreeDeleting, fmt.Sprintf("Mounted Worktree %s is being deleted or has lost its storage", worktree.Name))
		}

		ready := meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
		worktreeReady := ready != nil && ready.Status == metav1.ConditionTrue
		deferred := worktrees.Deferred(worktree)

		volumeReady := meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionVolumeReady)

		if (!worktreeReady && (!deferred || !volumeReady)) || worktree.Status.VolumeClaimName == "" {
			return mountProjection{}, workspaceobj.RetryableRejection("WorktreeNotReady", fmt.Sprintf("Mounted Worktree %s is not ready", worktree.Name))
		}

		volume.PersistentVolumeClaim = &corev1.PersistentVolumeClaimVolumeSource{ClaimName: worktree.Status.VolumeClaimName, ReadOnly: mount.ReadOnly}

		cleanWorktreePath := path.Clean(worktree.Status.WorktreePath)
		if cleanWorktreePath != RepositoryRootMountPath {
			volumeMount.SubPath = strings.TrimPrefix(cleanWorktreePath, RepositoryRootMountPath+"/")
		}

		var initializer *workspaceobj.WorkspaceInitializer

		if deferred && !worktreeReady {
			if mount.ReadOnly {
				return mountProjection{}, workspaceobj.RetryableRejection("WorktreeNotReady", "Deferred Worktree initialization requires a writable mount")
			}

			initializer = &workspaceobj.WorkspaceInitializer{
				Name:   worktrees.ContainerName(worktree.Namespace, worktree.Name, worktree.UID),
				Image:  q.RunnerImage,
				Action: worktrees.Action(worktree.Spec.Branch, volumeMount.MountPath),
			}
			if q.Runtime.OS() == corev1.Windows {
				initializer.Action = worktrees.WindowsAction(worktree.Spec.Branch, volumeMount.MountPath)
			}
		}

		result := mountProjection{
			Deferred:    deferred,
			Volume:      volume,
			VolumeMount: volumeMount,
			Initializer: initializer,
		}

		if !mount.ReadOnly {
			result.WriteClaim = &workspaceobj.WorkspaceWriteClaim{Worktree: worktree.Name}
		}

		return result, nil
	}

	if mount.RepositoryRef != nil {
		repository := new(repositoriesv1alpha1.Repository)

		key := types.NamespacedName{Name: mount.RepositoryRef.Name, Namespace: q.Namespace}

		err := q.Reader.Get(ctx, key, repository)
		if err != nil {
			if errors.IsNotFound(err) {
				return mountProjection{}, workspaceobj.RetryableRejection("RepositoryNotFound", fmt.Sprintf("Mounted Repository %s does not exist", mount.RepositoryRef.Name))
			}

			return mountProjection{}, fmt.Errorf("get mounted Repository: %w", err)
		}

		ready := meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)
		if ready == nil || ready.Status != metav1.ConditionTrue || repository.Status.VolumeClaimName == "" {
			return mountProjection{}, workspaceobj.RetryableRejection("RepositoryNotReady", fmt.Sprintf("Mounted Repository %s is not ready", repository.Name))
		}

		volume.PersistentVolumeClaim = &corev1.PersistentVolumeClaimVolumeSource{ClaimName: repository.Status.VolumeClaimName, ReadOnly: true}
		volumeMount.ReadOnly = true

		return mountProjection{Volume: volume, VolumeMount: volumeMount}, nil
	}

	return mountProjection{}, workspaceobj.PermanentRejection("InvalidMount", fmt.Sprintf("Mount %s has no source", mount.Name))
}

// WorktreeModes returns the holder mode each mounted Worktree needs.
func (mounts PodMounts) WorktreeModes() map[string]holdset.Mode {
	modes := make(map[string]holdset.Mode, len(mounts.WorktreeMounts))
	for _, worktree := range mounts.WorktreeMounts {
		modes[worktree.Name] = worktrees.Read
	}

	for _, claim := range mounts.WriteClaims {
		modes[claim.Worktree] = worktrees.Write
	}

	return modes
}
