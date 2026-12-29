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

	corev1 "k8s.io/api/core/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	k8spodspec "github.com/nekomeowww/rc/pkg/k8s/podspec"
)

// RestorePlan holds the resolved inputs for injecting an in-Pod Kopia restore
// initContainer into a Workspace runtime Pod.
type RestorePlan struct {
	Target          Target
	SecretName      string
	KopiaImage      string
	HomeBlockVolume bool
	Config          Config
	Override        *workspacesv1alpha1.StorageArchiveSpec
}

// NewRestorePlan derives a RestorePlan for workspace from cluster archive
// config, resolved object-store target, and whether the home PVC uses Block
// volume mode.
func NewRestorePlan(
	workspace *workspacesv1alpha1.Workspace,
	cfg Config,
	target Target,
	homeBlockVolume bool,
) *RestorePlan {
	return &RestorePlan{
		Target:          target,
		SecretName:      CredsSecretName(workspace),
		KopiaImage:      cfg.KopiaImageOrDefault(),
		HomeBlockVolume: homeBlockVolume,
		Config:          cfg,
		Override:        workspaceArchiveSpec(workspace),
	}
}

// buildKopiaRestoreContainer builds the shared Kopia restore container spec
// used by both standalone restore Jobs and in-Pod restore initContainers.
func buildKopiaRestoreContainer(
	target Target,
	secretName string,
	resolved resolvedContainer,
	layout homeVolumeLayout,
) corev1.Container {
	cmd, args := kopiaCommandAndArgs(restoreCommand(), resolved.kopiaExtraArgs)

	return corev1.Container{
		Name:            RestoreInitName,
		Image:           resolved.image,
		ImagePullPolicy: resolved.imagePullPolicy,
		Command:         cmd,
		Args:            args,
		Env:             resolved.envFor(target, layout.homeDir, layout.markerPath, true),
		Resources:       resolved.resources,
		SecurityContext: nonRootRestrictedSecurityContext(),
		EnvFrom: []corev1.EnvFromSource{
			{
				SecretRef: &corev1.SecretEnvSource{
					Name: secretName,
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
}

// InjectRestoreInitContainer injects the Kopia restore initContainer and tmpfs
// volume into a Workspace runtime Pod according to plan.
func InjectRestoreInitContainer(pod *corev1.Pod, plan *RestorePlan) {
	if plan == nil {
		return
	}

	layout := homeLayoutForRuntimePod(plan.HomeBlockVolume)
	resolved := resolveContainer(plan.Config, plan.KopiaImage, pod.Spec.ImagePullSecrets, plan.Override)

	initContainer := buildKopiaRestoreContainer(plan.Target, plan.SecretName, resolved, layout)

	if !slices.ContainsFunc(pod.Spec.Volumes, func(v corev1.Volume) bool {
		return v.Name == KopiaTmpVolumeName
	}) {
		pod.Spec.Volumes = append(pod.Spec.Volumes, k8spodspec.Tmpfs(KopiaTmpVolumeName, plan.Config.kopiaTmpfsSize()).Volume())
	}

	// For Block-mode home volumes, insert restore-home right after mount-home
	// so the virtio-blk ext4 filesystem is mounted before kopia restores into it.
	// For Filesystem volumes, prepend before all other initContainers.
	// Note: archive credentials are only referenced via EnvFrom on this
	// initContainer and are never exposed to the main Workspace container.
	insertAt := 0

	if layout.mountInitName != "" {
		if idx := slices.IndexFunc(pod.Spec.InitContainers, func(c corev1.Container) bool {
			return c.Name == layout.mountInitName
		}); idx >= 0 {
			insertAt = idx + 1
		}
	}

	pod.Spec.InitContainers = slices.Insert(pod.Spec.InitContainers, insertAt, initContainer)
	pod.Spec.ImagePullSecrets = resolved.imagePullSecrets
}
