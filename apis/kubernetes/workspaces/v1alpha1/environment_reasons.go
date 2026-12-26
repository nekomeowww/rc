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

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
)

// Reasons of the Built condition of a WorkspaceEnvironment, which reports
// the build of spec.envSpec.
const (
	// EnvironmentReasonBuilding means a build of the EnvSpec runs.
	EnvironmentReasonBuilding = "Building"
	// EnvironmentReasonBuildPodWaiting means the build Pod is waiting on a
	// scheduling or container startup issue such as ImagePullBackOff or
	// Unschedulable.
	EnvironmentReasonBuildPodWaiting = "BuildPodWaiting"
	// EnvironmentReasonBuildFailed means the latest build of the EnvSpec
	// failed.
	EnvironmentReasonBuildFailed = "BuildFailed"
	// EnvironmentReasonBuildSucceeded means the latest build became the
	// current revision.
	EnvironmentReasonBuildSucceeded = "BuildSucceeded"
	// EnvironmentReasonEnvSpecCurrent means the current revision already
	// has the EnvSpec, so nothing is built.
	EnvironmentReasonEnvSpecCurrent = "Current"
	// EnvironmentReasonEnvSpecNotFound means spec.envSpec selects no data.
	EnvironmentReasonEnvSpecNotFound = "EnvSpecNotFound"
	// EnvironmentReasonInvalidEnvSpec means the EnvSpec does not parse or
	// validate.
	EnvironmentReasonInvalidEnvSpec = "InvalidEnvSpec"
	// EnvironmentReasonOverlayOutsidePrefix means an overlay of a Prefix
	// environment is mounted outside the environment's directory.
	EnvironmentReasonOverlayOutsidePrefix = "OverlayOutsidePrefix"
	// EnvironmentReasonUnsupportedRuntime means the EnvSpec runtime sets
	// what activation cannot honor.
	EnvironmentReasonUnsupportedRuntime = "UnsupportedRuntime"
	// EnvironmentReasonUnsupportedEnvSpecFields means the EnvSpec sets
	// fields that nothing applies.
	EnvironmentReasonUnsupportedEnvSpecFields = "UnsupportedEnvSpecFields"
	// EnvironmentReasonOverlaysNeedPrefix means a Home environment's EnvSpec
	// has overlays, which install outside its home volume.
	EnvironmentReasonOverlaysNeedPrefix = "OverlaysNeedPrefix"
	// EnvironmentReasonEmptyPrefix means a build of a Prefix environment left
	// the environment's directory empty.
	EnvironmentReasonEmptyPrefix = "EmptyPrefix"
)

// EnvironmentReasonAwaitingBuild is the Ready reason of an Environment whose
// EnvSpec has not built a revision yet.
const EnvironmentReasonAwaitingBuild = "AwaitingBuild"

// Reasons of the Committed condition of a WorkspaceEnvironment while it
// commits its draft.
const (
	// EnvironmentReasonNoDraft means a commit found no draft.
	EnvironmentReasonNoDraft = "NoDraft"
	// EnvironmentReasonActiveProcesses means processes still run in the
	// draft.
	EnvironmentReasonActiveProcesses = "ActiveProcesses"
	// EnvironmentReasonDraftMissing means the draft volume does not exist.
	EnvironmentReasonDraftMissing = "DraftMissing"
	// EnvironmentReasonInvalidPendingCommit means the pending commit
	// ConfigMap cannot be read.
	EnvironmentReasonInvalidPendingCommit = "InvalidPendingCommit"
	// EnvironmentReasonCapturingSystem means the system part of a commit is
	// being captured into an image.
	EnvironmentReasonCapturingSystem = "CapturingSystem"
	// EnvironmentReasonCaptureFailed means that capture failed.
	EnvironmentReasonCaptureFailed = "CaptureFailed"
	// EnvironmentReasonEnvSpecConflict means the ConfigMap a commit writes
	// its EnvSpec to exists and belongs to something else.
	EnvironmentReasonEnvSpecConflict = "EnvSpecConflict"
)

// environmentCommitRejections are the Committed reasons with which a
// commit stops until the user acts.
var environmentCommitRejections = []string{
	EnvironmentReasonNoDraft,
	EnvironmentReasonActiveProcesses,
	EnvironmentReasonDraftMissing,
	EnvironmentReasonInvalidPendingCommit,
	EnvironmentReasonUnsupportedRuntime,
	EnvironmentReasonUnsupportedEnvSpecFields,
	EnvironmentReasonOverlaysNeedPrefix,
	EnvironmentReasonCaptureFailed,
	EnvironmentReasonEnvSpecConflict,
}

// IsEnvironmentCommitRejection reports whether reason, a Committed reason,
// rejects a commit, so a client waiting for the commit stops.
func IsEnvironmentCommitRejection(reason string) bool {
	return slices.Contains(environmentCommitRejections, reason)
}

// environmentEnvSpecSuffix ends the name of the ConfigMap that holds the
// EnvSpec of an environment without spec.envSpec.
const environmentEnvSpecSuffix = "-envspec"

// EnvironmentEnvSpecName returns the name of the ConfigMap that rc creates,
// and the environment owns, to hold the EnvSpec of the environment named
// environment when spec.envSpec names none.
func EnvironmentEnvSpecName(environment string) string {
	return environment + environmentEnvSpecSuffix
}

// ComputeEnvSpecDigest returns the envSpecDigest of an EnvSpec document as
// a revision and status.build record it: the sha256 of its bytes.
func ComputeEnvSpecDigest(envSpec []byte) string {
	sum := sha256.Sum256(envSpec)

	return "sha256:" + hex.EncodeToString(sum[:])
}
