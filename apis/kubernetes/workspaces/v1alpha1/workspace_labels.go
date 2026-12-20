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

// Shared labels and annotations placed on Workspace-owned sub-resources.
const (
	// WorkspaceManagedByLabel identifies the owning Workspace on Pods, PVCs,
	// Secrets, ConfigMaps, and Jobs.
	WorkspaceManagedByLabel = "workspaces.rc.ayaka.io/workspace"

	// WorkspaceTopologyAnnotation records the desired runtime topology hash on a
	// Workspace runtime Pod.
	WorkspaceTopologyAnnotation = "workspaces.rc.ayaka.io/topology"

	// WorkspaceImageAnnotation records the pinned runtime image on a Workspace
	// home PVC.
	WorkspaceImageAnnotation = "workspaces.rc.ayaka.io/runtime-image"

	// WorkspaceRevisionAnnotation records the source WorkspaceEnvironment
	// revision on a Workspace home or prefix PVC.
	WorkspaceRevisionAnnotation = "workspaces.rc.ayaka.io/source-revision"

	// WorkspaceEnvironmentAnnotation records the source Home
	// WorkspaceEnvironment name on a Workspace home PVC.
	WorkspaceEnvironmentAnnotation = "workspaces.rc.ayaka.io/source-environment"

	// WorkspaceVolumeRoleLabel classifies auxiliary PVCs owned by a Workspace
	// (such as ephemeral Docker storage).
	WorkspaceVolumeRoleLabel = "workspaces.rc.ayaka.io/volume-role"

	// WorkspaceVolumeRoleEphemeralDocker marks an ephemeral /var/lib/docker PVC
	// owned by a Workspace or WarmPool Pod.
	WorkspaceVolumeRoleEphemeralDocker = "ephemeral-docker"

	// DefaultWorkspaceServiceAccount is the default ServiceAccount created in a
	// Workspace's namespace when ServiceAccount token automount is enabled.
	DefaultWorkspaceServiceAccount = "rc-workspace"
)
