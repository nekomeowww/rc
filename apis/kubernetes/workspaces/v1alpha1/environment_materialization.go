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

// EnvironmentMaterialization records how a Workspace received an environment
// revision.
// +kubebuilder:validation:Enum=Clone;Image;Replay
type EnvironmentMaterialization string

const (
	// EnvironmentMaterializationClone cloned the revision's PersistentVolumeClaim.
	EnvironmentMaterializationClone EnvironmentMaterialization = "Clone"
	// EnvironmentMaterializationImage used the revision's captured image, as
	// the runtime base image or as an image volume.
	EnvironmentMaterializationImage EnvironmentMaterialization = "Image"
	// EnvironmentMaterializationReplay replayed the revision's EnvSpec in the
	// Workspace. It works on every operating system.
	EnvironmentMaterializationReplay EnvironmentMaterialization = "Replay"
)
