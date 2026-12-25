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

package process

import (
	"strings"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/fsproposal"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

// KubernetesEnvironmentPrefix starts the names of the variables that the
// kubelet sets in every container for the API server Service, such as
// KUBERNETES_SERVICE_HOST. In-cluster clients use them together with the
// mounted Service Account token.
const KubernetesEnvironmentPrefix = "KUBERNETES_"

// HideKubernetesEnvironmentFlag is the rc-kube flag that the controller sets
// when a Workspace runtime has no Service Account token. rc-kube then removes
// every KubernetesEnvironmentPrefix variable from its own environment before
// it starts any process.
const HideKubernetesEnvironmentFlag = "hide-kubernetes-environment"

// IsKubernetesEnvironment reports whether name is a variable that the kubelet
// sets for the API server Service. The match ignores case, like the Windows
// environment.
func IsKubernetesEnvironment(name string) bool {
	return strings.HasPrefix(strings.ToUpper(name), KubernetesEnvironmentPrefix)
}

// PrefixVariable names the directory of the Prefix environment a process
// works in. The editor and build Pods of a Prefix environment set it, and
// activating a Prefix environment in a shell exports it.
const PrefixVariable = "RC_ENV_PREFIX"

// EditSessionFlag is the rc-kube runtime container flag of the editor Pod of a
// WorkspaceEnvironment: rc-kube snapshots the files of the edit session
// when it starts, which `rc-kube env propose` compares with its end.
const EditSessionFlag = "edit-session"

// Flags of the rc-kube env commands, which the Pods that rc renders pass and
// rc-kube defines.
const (
	// EnvConfigFlag names the builder config JSON of an env command.
	EnvConfigFlag = "config"
	// EnvTerminationLogFlag names the termination log an env command writes
	// its result to.
	EnvTerminationLogFlag = "termination-log"
	// EnvResultFlag names the file `rc-kube env apply` writes its result to.
	EnvResultFlag = "result"
	// EnvPrefixFlag names the directory of a Prefix environment that
	// `rc-kube env apply` exports to the steps.
	EnvPrefixFlag = "prefix"
	// EnvMarkerFlag names the file that records a replay `rc-kube env apply`
	// does not repeat.
	EnvMarkerFlag = "marker"
	// EnvSeedSourceFlag and EnvSeedTargetFlag name the directories `rc-kube
	// env seed` copies from and into.
	EnvSeedSourceFlag = "from"
	EnvSeedTargetFlag = "to"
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
