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

package environmentctrl

import (
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const reasonRevisionBuilt = "Built"

// RevisionReadyPhase owns RevisionReady: the current revision holds what the spec
// defines.
type RevisionReadyPhase struct{}

// NewRevisionReadyPhaseParams are the dependencies of RevisionReadyPhase: it has none.
type NewRevisionReadyPhaseParams struct{}

// NewRevisionReadyPhase returns the constructor of RevisionReadyPhase.
func NewRevisionReadyPhase() func(NewRevisionReadyPhaseParams) (*RevisionReadyPhase, error) {
	return func(NewRevisionReadyPhaseParams) (*RevisionReadyPhase, error) {
		return &RevisionReadyPhase{}, nil
	}
}

// Observe reports whether the current revision holds what the
// spec defines. An Environment defined by an EnvSpec starts from its first
// build rather than a blank volume, and the blank revision of an Environment
// created before spec.envSpec was added does not count until a build
// succeeds. While the build failed, the failure is the reason.
func (p *RevisionReadyPhase) Observe(pass *environmentPass) (reconcilex.Observation, error) {
	env := pass.Object()
	if env.Spec.EnvSpec == nil {
		return reconcilex.Healthy(reasonNoEnvSpec, "The Environment has no EnvSpec; commits make its revisions"), nil
	}

	unbuilt := env.Status.CurrentVolumeClaimName == ""
	blank := !unbuilt && workspaceobj.CurrentRevisionIsBlank(env.Status)

	if !unbuilt && !blank {
		return reconcilex.Healthy(reasonRevisionBuilt, "Revision %d was built from the EnvSpec or committed", env.Status.CurrentRevision), nil
	}

	// Built is set earlier in the pass.
	if built := meta.FindStatusCondition(env.Status.Conditions, condBuilt); built != nil &&
		built.Status == metav1.ConditionFalse && built.Reason != workspacesv1alpha1.EnvironmentReasonBuilding {
		return reconcilex.Unhealthy(built.Reason, "%s", built.Message), nil
	}

	if blank {
		return reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonAwaitingBuild, "The first revision of the EnvSpec is being built; the current revision is the blank one"), nil
	}

	return reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonAwaitingBuild, "The first revision is being built from the EnvSpec"), nil
}

// Act records an activation-only revision of the current
// volume when the activation the spec composes, from spec.pathPrepend and
// spec.shellHooks, differs from the current revision's. A Workspace pinned to
// a revision never reads a later spec.
func (p *RevisionReadyPhase) Act(pass *environmentPass) (reconcilex.Observation, error) {
	env := pass.Object()
	if pass.commitPending() {
		// The commit takes the next revision number.
		return reconcilex.Observation{}, nil
	}

	if env.Spec.EnvSpec != nil && workspaceobj.CurrentRevisionIsBlank(env.Status) {
		// The first build replaces the blank revision. A revision of the
		// blank volume would stop counting as blank and pass for a built one.
		return reconcilex.Observation{}, nil
	}

	current := workspaceobj.FindEnvironmentRevision(env.Status, env.Status.CurrentRevision)
	if current == nil || current.VolumeClaimName == "" {
		return reconcilex.Observation{}, nil
	}

	content, err := readRevisionContent(pass, current)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	composed := workspaceobj.ComposeEnvironmentActivation(content.Activation, content.Spec, env.Spec)
	if equality.Semantic.DeepEqual(composed, current.Activation) {
		return reconcilex.Observation{}, nil
	}

	image := current.Image
	revision := env.Status.CurrentRevision + 1

	entry, err := createRevision(pass, revision, current.VolumeClaimName, content)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	entry.Image = image
	env.Status.CurrentRevision = entry.Revision
	workspaceobj.RecordEnvironmentRevision(&env.Status, entry)
	env.Status.Activation = entry.Activation.DeepCopy()

	logf.FromContext(pass).Info("Recorded WorkspaceEnvironment activation revision", "revision", revision, "volumeClaim", entry.VolumeClaimName)

	return reconcilex.Observation{}, nil
}
