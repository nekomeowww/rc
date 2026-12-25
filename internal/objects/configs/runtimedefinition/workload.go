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

package runtimedefinition

import (
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// Workload is the view of a Workspace, Device, or warm pool that the resolver
// reads. Every workload kind can build it.
type Workload struct {
	// Kind names the workload in messages, for example "Workspace".
	Kind        string
	Namespace   string
	Name        string
	UID         string
	Labels      map[string]string
	Annotations map[string]string
	// RuntimeClassName is the explicit RuntimeClass of the workload: its own
	// or the manager default. Empty means the cluster default runtime.
	RuntimeClassName string
	// HasGPU and HasResourceClaims are inputs of match.when expressions.
	HasGPU            bool
	HasResourceClaims bool

	// Scheduling holds the workload's own Pod requirements.
	Scheduling runtimedef.PodRequirements
	// SchedulingPath is the field path of Scheduling in the workload, used in
	// conflict messages. Nil means "spec".
	SchedulingPath *field.Path

	// Features lists the Features the workload asks for.
	Features []FeatureRequest

	// SettingsDigest is a digest of the settings that reach the workload's
	// Pod Manifest but are not Feature modes, such as the x86sim settings of
	// a Device. It joins the plan fingerprint, so a change to these settings
	// follows the update policy (decision R1 of the Pod Modules design).
	// Empty leaves the fingerprint unchanged.
	SettingsDigest string
}

// FeatureRequest is one Feature a workload asks for.
type FeatureRequest struct {
	Feature runtimedef.Feature
	// Modes lists the acceptable modes in order of preference. Empty accepts
	// the mode the runtime provides. The resolver never picks a mode outside
	// this list.
	Modes []string
	// Path is the field path of the request in the workload, used in
	// rejections, for example "spec.docker".
	Path *field.Path
}

// Gate is a Feature Gate decision for one workload: whether the operator
// allows one mode of a Feature. A mode with no Gate is allowed.
type Gate struct {
	// Name identifies the gate, for example "docker.allowUnsafeDefaultRuntime".
	Name    string
	Feature runtimedef.Feature
	Mode    string
	Allowed bool
}
