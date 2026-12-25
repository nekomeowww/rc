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
	"cmp"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/environmentclaims"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const reasonVolumeClaimSpecChanged = "VolumeClaimSpecChanged"

// StorageReadyPhase owns StorageReady: the current PVC, which Workspaces clone.
type StorageReadyPhase struct{}

// NewStorageReadyPhaseParams are the dependencies of StorageReadyPhase: it has none.
type NewStorageReadyPhaseParams struct{}

// NewStorageReadyPhase returns the constructor of StorageReadyPhase.
func NewStorageReadyPhase() func(NewStorageReadyPhaseParams) (*StorageReadyPhase, error) {
	return func(NewStorageReadyPhaseParams) (*StorageReadyPhase, error) {
		return &StorageReadyPhase{}, nil
	}
}

// Observe reports the current PVC, which Workspaces clone.
func (p *StorageReadyPhase) Observe(pass *environmentPass) (reconcilex.Observation, error) {
	env := pass.Object()

	name := env.Status.CurrentVolumeClaimName
	if name == "" {
		if env.Spec.EnvSpec != nil {
			return reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonAwaitingBuild, "The current volume comes from the first build of the EnvSpec"), nil
		}

		return reconcilex.Unhealthy(workspaceobj.ReasonProvisioning, "The current volume is not created yet"), nil
	}

	claim, err := pass.Get[corev1.PersistentVolumeClaim](pass.key(name))
	if err != nil {
		return reconcilex.Observation{}, err
	}

	return observeCurrentClaim(pass, name, claim)
}

func observeCurrentClaim(pass *environmentPass, name string, claim *corev1.PersistentVolumeClaim) (reconcilex.Observation, error) {
	if claim == nil {
		// A recorded current PVC holds the committed revision. Recreating it
		// would silently replace committed content with an empty volume.
		return reconcilex.Unhealthy(workspacesv1alpha1.ReasonVolumeClaimLost, "Environment current PVC %s is missing; restore it or recreate the Environment", name), nil
	}

	err := volumeclaim.CheckOwner(claim, pass.Object())
	if err != nil {
		return reconcilex.Unhealthy(workspacesv1alpha1.ReasonVolumeClaimConflict, "%s", err.Error()), nil
	}

	if !workspaceobj.EnvironmentStorageShapeMatches(claim, pass.Object().Spec.Storage) {
		return reconcilex.Unhealthy(reasonVolumeClaimSpecChanged, "Changing committed Environment storage is not supported"), nil
	}

	if !environmentclaims.IsBound(claim) {
		return observeUnboundClaim(pass, claim, "Current volume is provisioning")
	}

	return reconcilex.Healthy(workspacesv1alpha1.ReasonVolumeClaimBound, "Environment current PVC %s is bound", claim.Name), nil
}

// observeUnboundClaim reports a PVC that is not bound: the provisioning
// failure its latest Warning Event names, or provisioning.
func observeUnboundClaim(pass *environmentPass, claim *corev1.PersistentVolumeClaim, provisioning string) (reconcilex.Observation, error) {
	reason, message, err := volumeclaim.FailureReason(pass, pass.Kube().Client(), claim)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if reason != "" {
		return reconcilex.Unhealthy(reason, "%s", message), nil
	}

	return reconcilex.Unhealthy(workspaceobj.ReasonProvisioning, "%s", provisioning), nil
}

// Act creates the blank current PVC of revision 1 for an
// Environment without an EnvSpec, and pins the image the current revision
// runs.
func (p *StorageReadyPhase) Act(pass *environmentPass) (reconcilex.Observation, error) {
	env := pass.Object()
	revision := max(env.Status.CurrentRevision, 1)
	image := cmp.Or(env.Status.CurrentImage, pass.cfg.RunnerImage().ToValue())

	if env.Status.CurrentVolumeClaimName != "" {
		env.Status.CurrentRevision = revision
		env.Status.CurrentImage = image
		workspaceobj.EnsureCurrentEnvironmentRevision(env)

		return reconcilex.Observation{}, nil
	}

	if env.Spec.EnvSpec != nil {
		return reconcilex.Observation{}, nil
	}

	// Status records no current PVC yet. Resolve finds one that a pass
	// created before it crashed, under its typed or its legacy name.
	name, claim, err := volumeclaim.Resolve(pass, pass.Kube().Client(), env, volumeclaim.EnvironmentCurrent, revision, "")
	if volumeclaim.IsConflict(err) {
		return reconcilex.Unhealthy(workspacesv1alpha1.ReasonVolumeClaimConflict, "%s", err.Error()), nil
	}

	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("get WorkspaceEnvironment current PersistentVolumeClaim: %w", err)
	}

	if claim == nil {
		claim = environmentclaims.New(env, environmentclaims.Inputs{
			Name:             name,
			VolumeMode:       pass.cfg.VolumeMode().ToValue(),
			StorageClassName: pass.cfg.StorageClass().ToValue(),
		})

		err = pass.Create(claim)
		if err != nil {
			return reconcilex.Observation{}, fmt.Errorf("create WorkspaceEnvironment current PersistentVolumeClaim: %w", err)
		}

		logf.FromContext(pass).Info("Created WorkspaceEnvironment current PersistentVolumeClaim", "name", claim.Name)
	}

	env.Status.CurrentRevision = revision
	env.Status.CurrentImage = image
	env.Status.CurrentVolumeClaimName = name
	workspaceobj.EnsureCurrentEnvironmentRevision(env)

	return observeCurrentClaim(pass, name, claim)
}
