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
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	k8spodspec "github.com/nekomeowww/rc/pkg/k8s/podspec"
)

// JobSpec carries the inputs for rendering an archive push or restore Job.
type JobSpec struct {
	Workspace       *workspacesv1alpha1.Workspace
	HomeClaimName   string
	HomeBlockVolume bool
	RCKubeImage     string
	Config          Config
	Target          Target
	Placement       podspec.Placement
}

// archiveJobBackend renders push and restore Jobs for one S3 archive format.
type archiveJobBackend interface {
	buildPushJob(spec JobSpec) *batchv1.Job
	buildRestoreJob(spec JobSpec) *batchv1.Job
}

var (
	kopiaBackend archiveJobBackend = kopiaJobBackend{}
	blockBackend archiveJobBackend = blockJobBackend{}
)

func selectPushBackend(spec JobSpec) archiveJobBackend {
	if spec.Config.UseExt4BlockPush(spec.HomeBlockVolume) {
		return blockBackend
	}

	return kopiaBackend
}

func selectRestoreBackend(spec JobSpec) archiveJobBackend {
	if SnapshotID(spec.Target.SnapshotID).UseExt4BlockRestore(spec.HomeBlockVolume) {
		return blockBackend
	}

	return kopiaBackend
}

// BuildPushJob constructs the archive push Job for spec using the configured
// backend (Kopia or ext4-block).
func BuildPushJob(spec JobSpec) *batchv1.Job {
	return selectPushBackend(spec).buildPushJob(spec)
}

// BuildRestoreJob constructs the standalone archive restore Job for spec using
// the backend matching spec.Target.SnapshotID.
func BuildRestoreJob(spec JobSpec) *batchv1.Job {
	return selectRestoreBackend(spec).buildRestoreJob(spec)
}

func newArchiveJob(
	workspace *workspacesv1alpha1.Workspace,
	name string,
	pullSecrets []corev1.LocalObjectReference,
	tolerations []corev1.Toleration,
	placement podspec.Placement,
	configurePod func(*k8spodspec.Pod),
) *batchv1.Job {
	return k8spodspec.NewJob(
		metav1.ObjectMeta{
			Name:      name,
			Namespace: workspace.Namespace,
			Labels: map[string]string{
				WorkspaceManagedByLabel: workspace.Name,
			},
		},
		func(j *k8spodspec.Job) {
			j.BackoffLimit(2)
			j.ActiveDeadlineSeconds(JobActiveDeadlineSeconds)
			j.PodFrom(
				baseArchivePod(pullSecrets, corev1.RestartPolicyOnFailure, tolerations, placement),
				metav1.ObjectMeta{
					Namespace: workspace.Namespace,
					Labels: map[string]string{
						WorkspaceManagedByLabel: workspace.Name,
					},
					Annotations: map[string]string{
						KarpenterDoNotDisruptKey: archiveTrueString,
					},
				},
				configurePod,
			)
		},
	).MustBuild()
}

type kopiaJobBackend struct{}

func (kopiaJobBackend) buildPushJob(spec JobSpec) *batchv1.Job {
	pushTarget := spec.Target
	pushTarget.SnapshotID = ""

	resolved := resolveContainer(
		spec.Config,
		"",
		spec.Workspace.Spec.ImagePullSecrets,
		workspaceArchiveSpec(spec.Workspace),
	)
	layout := homeLayoutForJob(spec.HomeClaimName, spec.HomeBlockVolume, spec.RCKubeImage, true)
	kopiaTmpVol := k8spodspec.Tmpfs(KopiaTmpVolumeName, spec.Config.kopiaTmpfsSize())
	cmd, args := kopiaCommandAndArgs(pushCommand(), resolved.kopiaExtraArgs)

	container := corev1.Container{
		Name:            kopiaPushContainerName,
		Image:           resolved.image,
		ImagePullPolicy: resolved.imagePullPolicy,
		Command:         cmd,
		Args:            args,
		Env:             resolved.envFor(pushTarget, layout.homeDir, layout.markerPath, false),
		Resources:       resolved.resources,
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: new(false),
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{"ALL"},
			},
		},
		EnvFrom: []corev1.EnvFromSource{
			{
				SecretRef: &corev1.SecretEnvSource{
					Name: CredsSecretName(spec.Workspace),
				},
			},
		},
		VolumeMounts: []corev1.VolumeMount{
			layout.mount,
			{
				Name:      KopiaTmpVolumeName,
				MountPath: KopiaTmpMountPath,
			},
		},
	}

	layout.volumes = append(layout.volumes, kopiaTmpVol)

	return newArchiveJob(
		spec.Workspace,
		PushJobName(spec.Workspace),
		resolved.imagePullSecrets,
		archiveTolerations(spec.Placement.Tolerations),
		spec.Placement,
		func(p *k8spodspec.Pod) {
			p.SecurityContext(&corev1.PodSecurityContext{
				SeccompProfile: &corev1.SeccompProfile{
					Type: corev1.SeccompProfileTypeRuntimeDefault,
				},
			})
			p.InitContainers(layout.initContainers...)
			p.Containers(k8spodspec.FromContainer(container, layout.volumes...))
		},
	)
}

func (kopiaJobBackend) buildRestoreJob(spec JobSpec) *batchv1.Job {
	resolved := resolveContainer(
		spec.Config,
		"",
		spec.Workspace.Spec.ImagePullSecrets,
		workspaceArchiveSpec(spec.Workspace),
	)
	layout := homeLayoutForJob(spec.HomeClaimName, spec.HomeBlockVolume, spec.RCKubeImage, false)
	kopiaTmpVol := k8spodspec.Tmpfs(KopiaTmpVolumeName, spec.Config.kopiaTmpfsSize())

	container := buildKopiaRestoreContainer(spec.Target, CredsSecretName(spec.Workspace), resolved, layout)

	layout.volumes = append(layout.volumes, kopiaTmpVol)

	return newArchiveJob(
		spec.Workspace,
		RestoreJobName(spec.Workspace),
		resolved.imagePullSecrets,
		spec.Placement.Tolerations,
		spec.Placement,
		func(p *k8spodspec.Pod) {
			p.SecurityContext(podspec.AgentPodSecurityContext())
			p.InitContainers(layout.initContainers...)
			p.Containers(k8spodspec.FromContainer(container, layout.volumes...))
		},
	)
}

type blockJobBackend struct{}

func (blockJobBackend) buildPushJob(spec JobSpec) *batchv1.Job {
	pushTarget := spec.Target
	pushTarget.SnapshotID = ""

	return buildBlockArchiveJob(
		spec,
		PushJobName(spec.Workspace),
		BlockPushContainerName,
		blockPushScript,
		pushTarget,
		false,
		archiveTolerations(spec.Placement.Tolerations),
	)
}

func (blockJobBackend) buildRestoreJob(spec JobSpec) *batchv1.Job {
	return buildBlockArchiveJob(
		spec,
		RestoreJobName(spec.Workspace),
		BlockRestoreContainerName,
		blockRestoreScript,
		spec.Target,
		true,
		spec.Placement.Tolerations,
	)
}

func buildBlockArchiveJob(
	spec JobSpec,
	jobName string,
	containerName string,
	script string,
	target Target,
	includeSnapshotID bool,
	tolerations []corev1.Toleration,
) *batchv1.Job {
	homeVol := k8spodspec.PVC(HomeVolumeName, spec.HomeClaimName)
	resolved := resolveContainer(
		spec.Config,
		spec.Config.BlockArchiveImageOrDefault(),
		spec.Workspace.Spec.ImagePullSecrets,
		workspaceArchiveSpec(spec.Workspace),
	)

	return newArchiveJob(
		spec.Workspace,
		jobName,
		resolved.imagePullSecrets,
		tolerations,
		spec.Placement,
		func(p *k8spodspec.Pod) {
			p.Container(containerName, resolved.image, func(c *k8spodspec.Container) {
				c.ImagePullPolicy(resolved.imagePullPolicy)
				c.Command(archiveShell, "-c", script)
				c.Env(resolved.blockEnvFor(target, homeBlockDevicePath, includeSnapshotID)...)
				c.Resources(resolved.resources)
				c.SecurityContext(rootBlockDeviceSecurityContext())
				c.EnvFromSecret(CredsSecretName(spec.Workspace))
				c.Attach(homeVol.Device(homeBlockDevicePath))
			})
		},
	)
}
