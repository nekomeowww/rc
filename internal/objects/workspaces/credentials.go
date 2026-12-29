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
	"path"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	credwire "github.com/nekomeowww/rc/internal/common/credentials"
	k8spodspec "github.com/nekomeowww/rc/pkg/k8s/podspec"
)

const (
	workspaceCredentialFileMode int32  = k8spodspec.SecretFileMode
	workspaceStagedFileMode     uint32 = 0o600
	credentialSourcesVolumeName        = "workspace-credential-sources"
)

// StagedSecretProjection records one Secret key projected into the
// consolidated read-only staging volume for a Linux Workspace.
type StagedSecretProjection struct {
	SecretName string `json:"secretName"`
	Key        string `json:"key"`
	SourcePath string `json:"sourcePath"`
}

// PodCredentials contains the Secret volumes, mounts, staged projections, and
// environment for a runtime Pod.
type PodCredentials struct {
	Volumes       []corev1.Volume
	Mounts        []corev1.VolumeMount
	Environment   []corev1.EnvVar
	Staging       *credwire.StagingManifest
	StagedSources []StagedSecretProjection
	SourcesVolume *corev1.Volume
}

// ApplyCredentials appends validated credentials alongside existing Workspace mounts.
func (resolved *ResolvedWorkspace) ApplyCredentials(credentials PodCredentials) {
	resolved.Volumes = append(resolved.Volumes, credentials.Volumes...)
	resolved.VolumeMounts = append(resolved.VolumeMounts, credentials.Mounts...)
	resolved.CredentialMounts = append(resolved.CredentialMounts, credentials.Mounts...)
	resolved.CredentialEnvironment = append(resolved.CredentialEnvironment, credentials.Environment...)
	resolved.CredentialStaging = credentials.Staging
	resolved.CredentialSources = credentials.StagedSources
	resolved.CredentialSourcesVolume = credentials.SourcesVolume
}

// AppendSecretFile projects one Secret key as a direct read-only file mount.
// Used for non-Linux Workspaces and non-home Linux system paths where UID 1000
// cannot write parent directories.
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

// AppendStagedSecretFile records a Secret key to be projected into the
// consolidated read-only Projected volume and materialized by rc-kube into
// memory-backed tmpfs with UID-1000 0600 permissions.
func (credentials *PodCredentials) AppendStagedSecretFile(ref configsv1alpha1.SecretKeyReference, itemName string, mountPath string) {
	if credentials.Staging == nil {
		credentials.Staging = &credwire.StagingManifest{
			SourcesDir: credwire.SourcesMountPath,
		}
	}

	sourcePath := path.Join(strconv.Itoa(len(credentials.StagedSources)), itemName)
	credentials.StagedSources = append(credentials.StagedSources, StagedSecretProjection{
		SecretName: ref.Name,
		Key:        ref.Key,
		SourcePath: sourcePath,
	})
	credentials.Staging.Files = append(credentials.Staging.Files, credwire.StagedFile{
		Source: sourcePath,
		Target: path.Clean(mountPath),
		Mode:   workspaceStagedFileMode,
	})
}

// AppendSSHConfigFragment records a Workspace-level SSHPrivateKey.Config
// fragment for rc-kube to render under ~/.ssh/config.d/.
func (credentials *PodCredentials) AppendSSHConfigFragment(fragment credwire.SSHConfigFragment) {
	if credentials.Staging == nil {
		credentials.Staging = &credwire.StagingManifest{
			SourcesDir: credwire.SourcesMountPath,
		}
	}

	credentials.Staging.SSHFragments = append(credentials.Staging.SSHFragments, fragment)
}

// FinalizeStaging compiles the consolidated Projected volume for all staged
// Secret sources (no SubPath, DefaultMode 0440).
func (credentials *PodCredentials) FinalizeStaging() {
	if len(credentials.StagedSources) == 0 {
		return
	}

	projections := make([]corev1.VolumeProjection, 0, len(credentials.StagedSources))
	for _, src := range credentials.StagedSources {
		projections = append(projections, corev1.VolumeProjection{
			Secret: &corev1.SecretProjection{
				Name: src.SecretName,
				Items: []corev1.KeyToPath{
					{Key: src.Key, Path: src.SourcePath},
				},
			},
		})
	}

	vol := k8spodspec.ProjectedWithMode(credentialSourcesVolumeName, k8spodspec.SecretFileMode, projections...).Volume()
	credentials.SourcesVolume = &vol
}
