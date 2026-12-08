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

package execution

import (
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/fsproposal"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

// EnvironmentProposal is the wire form that `rc-kube env propose` prints in
// an environment's editor Pod and `rcctl env commit` reviews: the EnvSpec
// that the files of the edit session propose, one entry per changed file,
// the declarations the changed manifests made, and the activation derived
// from the overlays installed in the Draft.
type EnvironmentProposal struct {
	Spec         *envspec.EnvSpec                         `json:"spec"`
	Entries      []fsproposal.Entry                       `json:"entries,omitempty"`
	Declarations []fsproposal.Declaration                 `json:"declarations,omitempty"`
	Activation   workspacesv1alpha1.EnvironmentActivation `json:"activation"`
	// Warnings describe what the proposal could not declare or derive, such
	// as an overlay outside a Prefix environment or the activation of a
	// toolchain whose tool is not on PATH.
	Warnings []string `json:"warnings,omitempty"`
	// EmptyPrefix is the directory of a Prefix environment that the session
	// left empty, so a commit would give Workspaces nothing.
	EmptyPrefix string `json:"emptyPrefix,omitempty"`
}
