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

// EnvironmentBuildPhase is the lifecycle phase of the latest replay or capture
// of a WorkspaceEnvironment's EnvSpec.
// +kubebuilder:validation:Enum=Pending;Running;Succeeded;Failed
type EnvironmentBuildPhase string

const (
	// EnvironmentBuildPhasePending means the build Pod has not started yet.
	EnvironmentBuildPhasePending EnvironmentBuildPhase = "Pending"
	// EnvironmentBuildPhaseRunning means the build Pod is running steps.
	EnvironmentBuildPhaseRunning EnvironmentBuildPhase = "Running"
	// EnvironmentBuildPhaseSucceeded means every step finished and the
	// revision was recorded.
	EnvironmentBuildPhaseSucceeded EnvironmentBuildPhase = "Succeeded"
	// EnvironmentBuildPhaseFailed means a step or stage failed. failedStep
	// names the step, when one is known.
	EnvironmentBuildPhaseFailed EnvironmentBuildPhase = "Failed"
)
