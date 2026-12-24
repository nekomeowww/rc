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

package v1alpha1

import "github.com/nekomeowww/rc/apis/kubernetes/metadata"

// Shared labels and annotations placed on Workspace-owned sub-resources.
const (
	// WorkspaceManagedByLabel identifies the owning Workspace on Pods, PVCs,
	// Secrets, ConfigMaps, and Jobs.
	WorkspaceManagedByLabel = metadata.LabelWorkspace

	// WorkspacePlanFingerprintAnnotation records, on a Workspace runtime Pod,
	// the fingerprint of the Workspace inputs of the Workspace Plan the Pod
	// was created from. A Pod without it adopts the current plan.
	WorkspacePlanFingerprintAnnotation = metadata.AnnotationWorkspacePlanFingerprint

	// WorkspaceImageAnnotation records the pinned runtime image on a Workspace
	// home PVC.
	WorkspaceImageAnnotation = metadata.AnnotationWorkspaceRuntimeImage

	// WorkspaceRevisionAnnotation records the source WorkspaceEnvironment
	// revision on a Workspace home or prefix PVC.
	WorkspaceRevisionAnnotation = metadata.AnnotationWorkspaceSourceRevision

	// WorkspaceEnvironmentAnnotation records the source Home
	// WorkspaceEnvironment name on a Workspace home PVC.
	WorkspaceEnvironmentAnnotation = metadata.AnnotationWorkspaceSourceEnvironment

	// WorkspaceVolumeRoleLabel classifies auxiliary PVCs owned by a Workspace
	// (such as ephemeral Docker storage).
	WorkspaceVolumeRoleLabel = metadata.LabelWorkspaceVolumeRole

	// WorkspaceVolumeRoleEphemeralDocker marks an ephemeral /var/lib/docker PVC
	// owned by a Workspace or WarmPool Pod.
	WorkspaceVolumeRoleEphemeralDocker = "ephemeral-docker"

	// DefaultWorkspaceServiceAccount is the default ServiceAccount created in a
	// Workspace's namespace when ServiceAccount token automount is enabled.
	DefaultWorkspaceServiceAccount = "rc-workspace"
)
