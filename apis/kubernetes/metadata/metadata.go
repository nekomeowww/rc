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

// Package metadata is the canonical registry of Kubernetes labels and
// annotations owned by rc.
package metadata

import "slices"

//go:generate go run generate.go

// Stage describes the API maturity of a label or annotation key.
type Stage string

const (
	// StageAlpha marks a key whose semantics or format may still change.
	StageAlpha Stage = "Alpha"
	// StageBeta marks a key that is well-tested and unlikely to break.
	StageBeta Stage = "Beta"
	// StageStable marks a key with long-term compatibility guarantees.
	StageStable Stage = "Stable"
)

// Kind distinguishes Kubernetes labels from annotations.
type Kind string

const (
	// KindLabel identifies a Kubernetes metadata.labels key.
	KindLabel Kind = "Label"
	// KindAnnotation identifies a Kubernetes metadata.annotations key.
	KindAnnotation Kind = "Annotation"
)

// Instance describes one registered Kubernetes label or annotation key.
type Instance struct {
	Name         string
	Kind         Kind
	Group        string
	Resources    []string
	Values       []string
	InternalOnly bool
	Stage        Stage
	Deprecated   bool
	Prefix       bool
	Description  string
}

func cloneInstances(src []Instance) []Instance {
	out := make([]Instance, len(src))
	for idx, item := range src {
		item.Resources = slices.Clone(item.Resources)
		item.Values = slices.Clone(item.Values)
		out[idx] = item
	}

	return out
}
