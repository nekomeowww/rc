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

package archive

import (
	"slices"
	"strings"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// Enabled reports whether storage archiving is enabled on workspace.
func Enabled(workspace *workspacesv1alpha1.Workspace) bool {
	spec := workspaceArchiveSpec(workspace)

	return spec != nil && spec.Enabled
}

// IsArchived reports whether workspace's home volume is currently archived.
func IsArchived(workspace *workspacesv1alpha1.Workspace) bool {
	return hasArchiveState(workspace, workspacesv1alpha1.WorkspaceStorageArchiveStateArchived)
}

// IsArchiving reports whether workspace's home volume is currently archiving.
func IsArchiving(workspace *workspacesv1alpha1.Workspace) bool {
	return hasArchiveState(workspace, workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving)
}

// IsRestoring reports whether workspace's home volume is currently restoring.
func IsRestoring(workspace *workspacesv1alpha1.Workspace) bool {
	return hasArchiveState(workspace, workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring)
}

func hasArchiveState(workspace *workspacesv1alpha1.Workspace, state workspacesv1alpha1.WorkspaceStorageArchiveState) bool {
	return workspace != nil &&
		workspace.Status.StorageArchive != nil &&
		workspace.Status.StorageArchive.State == state
}

// HoldPodName returns the warm-suspend hold Pod name for workspace.
func HoldPodName(workspace *workspacesv1alpha1.Workspace) string {
	return k8sutils.FormatDNS1123LabelWithHash(workspace.Name, HoldPodSuffix)
}

// PushJobName returns the archive push Job name for workspace.
func PushJobName(workspace *workspacesv1alpha1.Workspace) string {
	return k8sutils.FormatDNS1123LabelWithHash(workspace.Name, PushJobSuffix)
}

// RestoreJobName returns the archive restore Job name for workspace.
func RestoreJobName(workspace *workspacesv1alpha1.Workspace) string {
	return k8sutils.FormatDNS1123LabelWithHash(workspace.Name, RestoreJobSuffix)
}

// CredsSecretName returns the scoped archive credentials Secret name for workspace.
func CredsSecretName(workspace *workspacesv1alpha1.Workspace) string {
	return k8sutils.FormatDNS1123LabelWithHash(workspace.Name, CredsSecretSuffix)
}

// IsBlockPushJob reports whether job runs the ext4-block push container.
func IsBlockPushJob(job *batchv1.Job) bool {
	if job == nil {
		return false
	}

	return slices.ContainsFunc(job.Spec.Template.Spec.Containers, func(c corev1.Container) bool {
		return c.Name == BlockPushContainerName
	})
}

// IsNodePinnedHoldPod reports whether pod is a warm-suspend hold Pod pinned
// directly to a node via HoldNodeAnnotation without mounting homeClaimName.
func IsNodePinnedHoldPod(pod *corev1.Pod, homeClaimName string) bool {
	if pod == nil || strings.TrimSpace(pod.Annotations[HoldNodeAnnotation]) == "" {
		return false
	}

	return !volumeclaim.PodUsesClaim(pod, homeClaimName)
}

// PodHasRestoreInitContainer reports whether pod includes the Kopia restore initContainer.
func PodHasRestoreInitContainer(pod *corev1.Pod) bool {
	if pod == nil {
		return false
	}

	return slices.ContainsFunc(pod.Spec.InitContainers, func(c corev1.Container) bool {
		return c.Name == RestoreInitName
	})
}

// RestoreInitSucceeded reports whether pod's Kopia restore initContainer exited 0.
func RestoreInitSucceeded(pod *corev1.Pod) bool {
	if pod == nil {
		return false
	}

	return slices.ContainsFunc(pod.Status.InitContainerStatuses, func(status corev1.ContainerStatus) bool {
		return status.Name == RestoreInitName &&
			status.State.Terminated != nil &&
			status.State.Terminated.ExitCode == 0
	})
}

// JobSucceeded reports whether job completed successfully.
func JobSucceeded(job *batchv1.Job) bool {
	if job == nil {
		return false
	}

	if slices.ContainsFunc(job.Status.Conditions, func(cond batchv1.JobCondition) bool {
		return cond.Type == batchv1.JobComplete && cond.Status == corev1.ConditionTrue
	}) {
		return true
	}

	return job.Status.Succeeded > 0
}

// JobFailed reports whether job has failed.
func JobFailed(job *batchv1.Job) bool {
	if job == nil {
		return false
	}

	return slices.ContainsFunc(job.Status.Conditions, func(cond batchv1.JobCondition) bool {
		return cond.Type == batchv1.JobFailed && cond.Status == corev1.ConditionTrue
	})
}
