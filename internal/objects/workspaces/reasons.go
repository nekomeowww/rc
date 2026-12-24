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

// Condition reasons shared across Workspace, WorkspaceEnvironment,
// WorkspaceExec, and WorkspaceWarmPool reconcilers and domain helpers.
const (
	// Workspace lifecycle and runtime condition reasons.
	ReasonWorkspaceReady        = "WorkspaceReady"
	ReasonProvisioning          = "Provisioning"
	ReasonStopping              = "Stopping"
	ReasonReplacing             = "Replacing"
	ReasonNotReady              = "NotReady"
	ReasonTopologyChangeBlocked = "TopologyChangeBlocked"
	ReasonRuntimePodConflict    = "RuntimePodConflict"
	ReasonManagerConfigChanged  = "ManagerConfigChanged"

	// Hot mount condition reasons.
	ReasonMounting          = "Mounting"
	ReasonUnmounting        = "Unmounting"
	ReasonHotMountFailed    = "HotMountFailed"
	ReasonHotMountCleanup   = "HotMountCleanup"
	ReasonHotMountConflict  = "HotMountConflict"
	ReasonHotUnmountBlocked = "HotUnmountBlocked"
	ReasonDuplicateHotMount = "DuplicateHotMount"

	// Dependency and mount condition reasons.
	ReasonConfigMapNotFound            = "ConfigMapNotFound"
	ReasonSecretNotFound               = "SecretNotFound"
	ReasonSecretKeyNotFound            = "SecretKeyNotFound"
	ReasonSecretLabeled                = "SecretLabeled"
	ReasonSecretNotLabeled             = "SecretNotLabeled"
	ReasonWorktreeNotFound             = "WorktreeNotFound"
	ReasonWorktreeNotReady             = "WorktreeNotReady"
	ReasonWorktreeDeleting             = "WorktreeDeleting"
	ReasonRepositoryNotFound           = "RepositoryNotFound"
	ReasonRepositoryNotReady           = "RepositoryNotReady"
	ReasonEnvironmentNotFound          = "EnvironmentNotFound"
	ReasonEnvironmentRevisionMissing   = "EnvironmentRevisionMissing"
	ReasonInvalidEnvironmentSpec       = "InvalidEnvironmentSpec"
	ReasonInvalidEnvironmentActivation = "InvalidEnvironmentActivation"
	ReasonEnvironmentMountPathConflict = "EnvironmentMountPathConflict"
	ReasonEnvironmentVolumePending     = "EnvironmentVolumePending"
	ReasonSystemReplayUnavailable      = "SystemReplayUnavailable"
	ReasonInvalidMount                 = "InvalidMount"

	// Credential condition reasons.
	ReasonAgentCredentialNotFound = "AgentCredentialNotFound"
	ReasonCredentialNotFound      = "CredentialNotFound"
	ReasonInvalidCredential       = "InvalidCredential"
	ReasonCredentialConflict      = "CredentialConflict"

	// Execution target condition reasons.
	ReasonTargetNotReady = "TargetNotReady"
)
