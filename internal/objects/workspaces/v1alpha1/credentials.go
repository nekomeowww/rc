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

package workspaces

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
)

const workspaceCredentialFileMode int32 = 0o600

// PodCredentials contains the Secret volumes, mounts and environment for a runtime Pod.
type PodCredentials struct {
	Volumes     []corev1.Volume
	Mounts      []corev1.VolumeMount
	Environment []corev1.EnvVar
}

// ApplyCredentials appends validated credentials alongside existing Workspace mounts.
func (resolved *ResolvedWorkspace) ApplyCredentials(credentials PodCredentials) {
	resolved.Volumes = append(resolved.Volumes, credentials.Volumes...)
	resolved.VolumeMounts = append(resolved.VolumeMounts, credentials.Mounts...)
	resolved.CredentialMounts = append(resolved.CredentialMounts, credentials.Mounts...)
	resolved.CredentialEnvironment = append(resolved.CredentialEnvironment, credentials.Environment...)
}

// AppendSecretFile projects one Secret key as a read-only file.
func (credentials *PodCredentials) AppendSecretFile(volumeName string, ref configsv1alpha1.SecretKeyReference, itemPath string, mountPath string) {
	credentials.Volumes = append(credentials.Volumes, corev1.Volume{
		Name: volumeName,
		Secret: &corev1.SecretVolumeSource{
			SecretName:  ref.Name,
			DefaultMode: ptr.To(workspaceCredentialFileMode),
			Items: []corev1.KeyToPath{
				{Key: ref.Key, Path: itemPath},
			},
		},
	})

	mount := corev1.VolumeMount{
		Name:      volumeName,
		MountPath: mountPath,
		SubPath:   itemPath,
		ReadOnly:  true,
	}
	credentials.Mounts = append(credentials.Mounts, mount)
}

func DataPlaneTokenSecretName(workspaceName string) string {
	return workspaceName + "-data-plane-token"
}
