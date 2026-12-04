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

// EnvironmentBuildStepStatus is the outcome of one EnvSpec step in a build.
//
// NOTICE: the values mirror enva's report.StepStatus, which the Environment
// controller maps onto them; a new report.StepStatus needs a value here.
// +kubebuilder:validation:Enum=Started;Cached;Completed;Failed;Skipped
type EnvironmentBuildStepStatus string

const (
	// EnvironmentBuildStepStatusStarted means the step is running.
	EnvironmentBuildStepStatusStarted EnvironmentBuildStepStatus = "Started"
	// EnvironmentBuildStepStatusCached means the step's result was reused
	// without running it.
	EnvironmentBuildStepStatusCached EnvironmentBuildStepStatus = "Cached"
	// EnvironmentBuildStepStatusCompleted means the step ran and exited zero.
	EnvironmentBuildStepStatusCompleted EnvironmentBuildStepStatus = "Completed"
	// EnvironmentBuildStepStatusFailed means the step ran and failed.
	EnvironmentBuildStepStatusFailed EnvironmentBuildStepStatus = "Failed"
	// EnvironmentBuildStepStatusSkipped means the step did not run because
	// it is gated to another OS.
	EnvironmentBuildStepStatusSkipped EnvironmentBuildStepStatus = "Skipped"
)
