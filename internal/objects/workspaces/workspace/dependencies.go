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
	"fmt"
	"path"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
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
func (ws *Workspace) ResolveDependencies(session reconcilex.Session) error {
	raw, resolved := ws.Raw, ws.Plan

	err := resolved.MountEnvironments(raw)
	if err != nil {
		return err
	}

	err = workspaceobj.PlanMountConstraints(raw.Spec.Mounts, resolved.Runtime.OS(), resolved.LXCFSDir)
	if err != nil {
		return err
	}

	initializerNames := make(map[string]struct{})
	worktreeRootMountIndexes := make(map[string]int)
	hotWorktreeNames := make(map[string]struct{})
	runnerImage := resolved.ManagerConfig.HotMountImage

	for _, mount := range raw.Spec.Mounts {
		entry, err := resolveMount(session, raw.Namespace, mount, resolved.Runtime, runnerImage)
		if err != nil {
			return err
		}

		if mount.WorktreeRef != nil {
			hotMounted, err := captureWorktreeMount(session, raw.Namespace, mount, entry, resolved, hotWorktreeNames)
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
			rootMountPath := resolved.Runtime.MountPath(worktrees.VolumeRootMountPath(mount.WorktreeRef.Name))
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

			if _, exists := initializerNames[entry.initializer.Name]; !exists {
				resolved.Initializers = append(resolved.Initializers, *entry.initializer)
				initializerNames[entry.initializer.Name] = struct{}{}
			}
		}
	}

	for index, ref := range raw.Spec.ConfigMapRefs {
		key := client.ObjectKey{Namespace: raw.Namespace, Name: ref.Name}

		_, err = session.Kube().RequireCached[*corev1.ConfigMap](session, key, workspaceobj.ReasonConfigMapNotFound, fmt.Sprintf("Referenced ConfigMap %s does not exist", ref.Name), workspaceobj.DefaultDependencyRequeue)
		if err != nil {
			return err
		}

		volumeName := fmt.Sprintf("config-%d", index)
		resolved.Volumes = append(resolved.Volumes, corev1.Volume{Name: volumeName, ConfigMap: &corev1.ConfigMapVolumeSource{Name: ref.Name}})
		resolved.VolumeMounts = append(resolved.VolumeMounts, corev1.VolumeMount{Name: volumeName, MountPath: resolved.Runtime.ConfigMapMountPath(ref.Name), ReadOnly: true})
	}

	for index, ref := range raw.Spec.SecretRefs {
		key := client.ObjectKey{Namespace: raw.Namespace, Name: ref.Name}

		_, err = session.Kube().RequireCached[*corev1.Secret](session, key, workspaceobj.ReasonSecretNotFound, fmt.Sprintf("Referenced Secret %s does not exist", ref.Name), workspaceobj.DefaultDependencyRequeue)
		if err != nil {
			return err
		}

		volumeName := fmt.Sprintf("secret-%d", index)
		resolved.Volumes = append(resolved.Volumes, corev1.Volume{Name: volumeName, Secret: &corev1.SecretVolumeSource{SecretName: ref.Name}})
		resolved.VolumeMounts = append(resolved.VolumeMounts, corev1.VolumeMount{Name: volumeName, MountPath: resolved.Runtime.SecretMountPath(ref.Name), ReadOnly: true})
	}

	credentials, err := workspaceobj.ResolveWorkspaceCredentials(
		session,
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

	err = ws.ResolveServices(session)
	if err != nil {
		return err
	}

	resolved.ServiceAccount, resolved.AutomountSAToken = workspaceobj.PlanServiceAccount(raw, resolved.Runtime.OS())

	return nil
}

// ResolveServices compiles Workspace services and verifies that every required
// referenced Secret and ConfigMap exists.
func (ws *Workspace) ResolveServices(session reconcilex.Session) error {
	raw, resolved := ws.Raw, ws.Plan

	if raw.Spec.Needy != nil && raw.Spec.Needy.Executor != nil {
		needyImg := resolved.ManagerConfig.Effective.Needy.Image
		if needyImg == "" {
			return reconcilex.PermanentRejection(reasonNeedyNotConfigured, "The manager has no needy image (--needy-image)")
		}

		resolved.NeedyImage = needyImg
	}

	services, environment, reason, message := workspaceobj.CompileWorkspaceServices(raw)
	if reason != "" {
		return reconcilex.PermanentRejection(reason, message)
	}

	for _, variable := range environment {
		if source := variable.ValueFrom; source.SecretKeyRef != nil {
			if source.SecretKeyRef.Optional != nil && *source.SecretKeyRef.Optional {
				continue
			}

			_, err := session.Kube().RequireCached[*corev1.Secret](
				session, client.ObjectKey{Namespace: raw.Namespace, Name: source.SecretKeyRef.Name},
				workspaceobj.ReasonSecretNotFound, fmt.Sprintf("Secret %s referenced by a service variable does not exist", source.SecretKeyRef.Name), workspaceobj.DefaultDependencyRequeue,
			)
			if err != nil {
				return err
			}
		} else {
			if source.ConfigMapKeyRef.Optional != nil && *source.ConfigMapKeyRef.Optional {
				continue
			}

			_, err := session.Kube().RequireCached[*corev1.ConfigMap](
				session, client.ObjectKey{Namespace: raw.Namespace, Name: source.ConfigMapKeyRef.Name},
				workspaceobj.ReasonConfigMapNotFound, fmt.Sprintf("ConfigMap %s referenced by a service variable does not exist", source.ConfigMapKeyRef.Name), workspaceobj.DefaultDependencyRequeue,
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

func captureWorktreeMount(session reconcilex.Session, namespace string, mount workspacesv1alpha1.WorkspaceMount, entry resolvedMount, resolved *workspaceobj.ResolvedWorkspace, hotWorktreeNames map[string]struct{}) (bool, error) {
	captured, err := session.Kube().GetOne[*repositoriesv1alpha1.Worktree](session, client.ObjectKey{Namespace: namespace, Name: mount.WorktreeRef.Name})
	if err != nil {
		return false, fmt.Errorf("get: %w", err)
	}
	if captured.Status.VolumeClaimName != entry.volume.PersistentVolumeClaim.ClaimName || worktrees.MountsClosed(captured) {
		return false, reconcilex.PermanentRejection(workspaceobj.ReasonWorktreeDeleting, "Worktree changed while resolving the mount")
	}

	resolved.WorktreeMounts = append(resolved.WorktreeMounts, captured)
	if resolved.Runtime.OS() != corev1.Linux {
		return false, nil
	}

	if _, duplicate := hotWorktreeNames[mount.WorktreeRef.Name]; duplicate {
		return false, reconcilex.PermanentRejection(workspaceobj.ReasonDuplicateHotMount, "A hot-mount Workspace can mount each Worktree only once")
	}

	hotWorktreeNames[mount.WorktreeRef.Name] = struct{}{}

	if worktrees.Deferred(captured) {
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

func resolveMount(session reconcilex.Session, namespace string, mount workspacesv1alpha1.WorkspaceMount, platform rcplatform.Runtime, runnerImage string) (resolvedMount, error) {
	cleanPath, err := workspaceobj.PlanMountPath(mount)
	if err != nil {
		return resolvedMount{}, err
	}

	entry := resolvedMount{
		volume:      corev1.Volume{Name: mount.Name},
		volumeMount: corev1.VolumeMount{Name: mount.Name, MountPath: platform.MountPath(path.Join(workspaceRootMountPath, cleanPath)), ReadOnly: mount.ReadOnly},
	}

	if mount.WorktreeRef != nil {
		return resolveWorktreeMount(session, namespace, mount, entry, platform, runnerImage)
	}

	if mount.RepositoryRef != nil {
		key := client.ObjectKey{Namespace: namespace, Name: mount.RepositoryRef.Name}

		repository, err := session.Kube().RequireCached[*repositoriesv1alpha1.Repository](session, key, workspaceobj.ReasonRepositoryNotFound, fmt.Sprintf("Mounted Repository %s does not exist", mount.RepositoryRef.Name), workspaceobj.DefaultDependencyRequeue)
		if err != nil {
			return entry, err
		}

		if !meta.IsStatusConditionTrue(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady) || repository.Status.VolumeClaimName == "" {
			return entry, reconcilex.RetryableRejection(workspaceobj.ReasonRepositoryNotReady, fmt.Sprintf("Mounted Repository %s is not ready", repository.Name), workspaceobj.DefaultDependencyRequeue)
		}

		entry.volume.PersistentVolumeClaim = &corev1.PersistentVolumeClaimVolumeSource{ClaimName: repository.Status.VolumeClaimName, ReadOnly: true}
		entry.volumeMount.ReadOnly = true

		return entry, nil
	}

	return entry, reconcilex.PermanentRejection(workspaceobj.ReasonInvalidMount, fmt.Sprintf("Mount %s has no source", mount.Name))
}

func resolveWorktreeMount(session reconcilex.Session, namespace string, mount workspacesv1alpha1.WorkspaceMount, entry resolvedMount, platform rcplatform.Runtime, runnerImage string) (resolvedMount, error) {
	key := client.ObjectKey{Namespace: namespace, Name: mount.WorktreeRef.Name}

	worktree, err := session.Kube().RequireCached[*repositoriesv1alpha1.Worktree](session, key, workspaceobj.ReasonWorktreeNotFound, fmt.Sprintf("Mounted Worktree %s does not exist", mount.WorktreeRef.Name), workspaceobj.DefaultDependencyRequeue)
	if err != nil {
		return entry, err
	}
	if worktrees.MountsClosed(worktree) {
		return entry, reconcilex.PermanentRejection(workspaceobj.ReasonWorktreeDeleting, fmt.Sprintf("Mounted Worktree %s is being deleted or has lost its storage", worktree.Name))
	}

	worktreeReady := meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
	deferred := worktrees.Deferred(worktree)
	volumeReady := meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionVolumeReady)

	if (!worktreeReady && (!deferred || !volumeReady)) || worktree.Status.VolumeClaimName == "" {
		return entry, reconcilex.RetryableRejection(workspaceobj.ReasonWorktreeNotReady, fmt.Sprintf("Mounted Worktree %s is not ready", worktree.Name), workspaceobj.DefaultDependencyRequeue)
	}

	entry.volume.PersistentVolumeClaim = &corev1.PersistentVolumeClaimVolumeSource{ClaimName: worktree.Status.VolumeClaimName, ReadOnly: mount.ReadOnly}

	if cleanWorktreePath := path.Clean(worktree.Status.WorktreePath); cleanWorktreePath != repositoryRootMountPath {
		entry.volumeMount.SubPath = strings.TrimPrefix(cleanWorktreePath, repositoryRootMountPath+"/")
	}

	if deferred && !worktreeReady {
		if mount.ReadOnly {
			return entry, reconcilex.RetryableRejection(workspaceobj.ReasonWorktreeNotReady, "Deferred Worktree initialization requires a writable mount", workspaceobj.DefaultDependencyRequeue)
		}

		action := worktrees.Action(worktree.Spec.Branch, entry.volumeMount.MountPath)
		if platform.OS() == corev1.Windows {
			action = worktrees.WindowsAction(worktree.Spec.Branch, entry.volumeMount.MountPath)
		}

		entry.initializer = &workspaceobj.WorkspaceInitializer{
			Name:   worktrees.ContainerName(worktree.Namespace, worktree.Name, worktree.UID),
			Image:  runnerImage,
			Action: action,
		}
	}

	if !mount.ReadOnly {
		entry.claim = &workspaceobj.WorkspaceWriteClaim{Worktree: worktree.Name}
	}

	return entry, nil
}
