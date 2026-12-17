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

import rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"

const (
	// ExecutionTargetIndex is the field index and CRD selectable field for
	// WorkspaceExec.Spec.TargetRef.Name.
	ExecutionTargetIndex = "spec.targetRef.name"

	// WorkspaceManagedByLabel identifies the owning Workspace on Pods, PVCs,
	// Secrets, ConfigMaps, and Jobs.
	WorkspaceManagedByLabel = "workspaces.rc.ayaka.io/workspace"

	// HotMountHelperLabel marks hot-mount helper Pods owned by a Workspace.
	HotMountHelperLabel = "workspaces.rc.ayaka.io/hot-mount-helper"
	// HotMountCleanupLabel marks hot-mount cleanup Pods owned by a Workspace.
	HotMountCleanupLabel = "workspaces.rc.ayaka.io/hot-mount-cleanup"
	// HotMountLabelValue is the label value set on hot-mount helper and cleanup Pods.
	HotMountLabelValue = "true"

	// WarmPoolNameLabel identifies the WorkspaceWarmPool that provisioned a Pod or PVC.
	WarmPoolNameLabel = "workspaces.rc.ayaka.io/warm-pool"
	// WarmPoolStateLabel tracks whether a warm Pod or PVC is available or claimed.
	WarmPoolStateLabel = "workspaces.rc.ayaka.io/warm-pool-state"
	// WarmPoolStateAvailable marks an unclaimed warm Pod or PVC.
	WarmPoolStateAvailable = "available"
	// WarmPoolStateClaimed marks a warm Pod or PVC adopted by a Workspace.
	WarmPoolStateClaimed = "claimed"

	homeVolumeName       = rcplatform.HomeVolumeName
	dockerDataVolumeName = rcplatform.DockerDataVolumeName
)
