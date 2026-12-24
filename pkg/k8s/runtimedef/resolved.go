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

package runtimedef

import "k8s.io/apimachinery/pkg/types"

// Feature names an optional behavior a workload turns on, such as nested
// Docker or a GPU. A Feature needs the matching Capability of its runtime.
// +kubebuilder:validation:Enum=docker;gpu;dataPlane
type Feature string

const (
	// FeatureDocker runs a Docker daemon next to the workload. Its modes are
	// the DockerMode values.
	FeatureDocker Feature = "docker"
	// FeatureGPU attaches GPUs. Its modes are the GPUMode values.
	FeatureGPU Feature = "gpu"
	// FeatureDataPlane mounts the SPIFFE identity of the Workspace Data Plane.
	// Its modes are the SPIFFEMode values.
	FeatureDataPlane Feature = "dataPlane"
)

// ResolvedRuntime summarizes the Resolved Runtime of one workload: which
// Runtime Definition applied, the fingerprint of the plan it produced, and
// what the resolver turned on or skipped.
type ResolvedRuntime struct {
	// definition is the applied Runtime Definition. It is absent when no
	// accepted definition selects the workload and only the built-in preset of
	// its runtime build applies.
	// +optional
	Definition *AppliedDefinition `json:"definition,omitempty"`

	// fingerprint identifies the plan the current Pod was created from.
	// Equal fingerprints mean equal plans.
	// +optional
	Fingerprint string `json:"fingerprint,omitempty"`

	// features lists each enabled Feature and its mode.
	// +listType=map
	// +listMapKey=name
	// +optional
	Features []EnabledFeature `json:"features,omitempty"`

	// featureGates lists the Feature Gates the plan consulted.
	// +listType=set
	// +optional
	FeatureGates []string `json:"featureGates,omitempty"`

	// skipped lists the Runtime Definitions that would select the workload but
	// were not candidates, with the reason.
	// +listType=map
	// +listMapKey=name
	// +optional
	Skipped []SkippedDefinition `json:"skipped,omitempty"`
}

// AppliedDefinition identifies one generation of a RuntimeDefinition.
type AppliedDefinition struct {
	// name is the RuntimeDefinition metadata.name.
	// +required
	Name string `json:"name"`

	// uid is the RuntimeDefinition metadata.uid. A definition deleted and
	// created again under the same name has another uid, so it is not the
	// applied definition.
	// +optional
	UID types.UID `json:"uid,omitempty"`

	// generation is the RuntimeDefinition metadata.generation that applied.
	// +optional
	Generation int64 `json:"generation,omitempty"`
}

// EnabledFeature is a Feature the resolver turned on, with its mode.
type EnabledFeature struct {
	// name is the Feature.
	// +required
	Name Feature `json:"name"`

	// mode is the Capability mode the Feature runs in, for example
	// "Unprivileged" for docker.
	// +optional
	Mode string `json:"mode,omitempty"`
}

// SkippedDefinition is a RuntimeDefinition that would select the workload but
// is not a candidate.
type SkippedDefinition struct {
	// name is the RuntimeDefinition metadata.name.
	// +required
	Name string `json:"name"`

	// reason explains why the definition is not a candidate.
	// +optional
	Reason string `json:"reason,omitempty"`
}

// Identifies reports whether the applied definition is the RuntimeDefinition
// object with this name and uid. The same name with another uid is a
// different object. A nil AppliedDefinition identifies no object.
func (a *AppliedDefinition) Identifies(name string, uid types.UID) bool {
	return a != nil && a.Name == name && a.UID == uid
}
