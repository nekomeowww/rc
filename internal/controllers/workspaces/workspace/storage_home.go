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

package workspacectrl

import (
	"errors"
	"fmt"

	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/homeclaims"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	reasonHomeArchived           = "Archived"
	reasonNodeLocalHome          = "NodeLocal"
	reasonWaitingForConsumer     = "WaitingForFirstConsumer"
	reasonVolumeSnapshotFallback = "VolumeSnapshotFallback"

	homeProvisioningMessage = "Workspace home volume is provisioning"
)

// homeState is what StoragePhase.Observe found about the Home PVC. Act
// acts on it.
type homeState int

const (
	homeNotUsed homeState = iota
	homeToCreate
	homeArchived
	homeMissing
	homeRestoreCancelled
	homeFailed
	homeWaitingForConsumer
	homeProvisioning
	homeBound
)

// StoragePhase owns StorageReady: the Home PVC, its provisioning,
// archive restore, fallback, and resize.
type StoragePhase struct {
	archiver         *workspace.Archiver
	admissionRetries *reconcilex.AdmissionRetries
}

// NewStoragePhaseParams are the dependencies of StoragePhase.
type NewStoragePhaseParams struct {
	// Archiver restores, archives, and cleans up the Home.
	Archiver *workspace.Archiver

	// AdmissionRetries backs off a create the API server rejected.
	AdmissionRetries *reconcilex.AdmissionRetries
}

// NewStoragePhase returns the constructor of StoragePhase.
func NewStoragePhase() func(params NewStoragePhaseParams) (*StoragePhase, error) {
	return func(params NewStoragePhaseParams) (*StoragePhase, error) {
		if params.Archiver == nil {
			return nil, errors.New("the StorageReady phase needs Archiver")
		}

		if params.AdmissionRetries == nil {
			return nil, errors.New("the StorageReady phase needs AdmissionRetries")
		}

		return &StoragePhase{
			archiver:         params.Archiver,
			admissionRetries: params.AdmissionRetries,
		}, nil
	}
}

// Observe reports the Home PVC from the cache.
func (p *StoragePhase) Observe(state *workspaceState) (reconcilex.Observation, error) {
	if state.homeErr != nil {
		return p.homeConflict(state), nil
	}

	// ADR 0016 Hold: a RuntimeResolved failure after the Home was loaded
	// still reports the Home this pass observed.
	if !state.homeObserved {
		return reconcilex.Unknown(reconcilex.ReasonBlocked, "Waiting for the Workspace plan"), nil
	}

	ws, raw := state.ws, state.raw()

	if state.warmClaim != nil {
		raw.Status.HomeVolumeClaimName = state.warmClaim.HomeClaimName
		return reconcilex.Unhealthy(workspaceobj.ReasonProvisioning, "Adopted warm pool Home PVC %s", state.warmClaim.HomeClaimName), nil
	}

	defer state.publishStorage()

	if !ws.UsesHomePVC() {
		state.home = homeNotUsed
		return reconcilex.Healthy(reasonNodeLocalHome, "Workspace home uses node-local VM storage"), nil
	}

	switch {
	case ws.Home == nil && homeclaims.NeedsProvisioning(raw):
		state.home = homeToCreate
		return reconcilex.Unhealthy(workspaceobj.ReasonProvisioning, homeProvisioningMessage), nil

	case ws.Home == nil && homeclaims.RecoverableFromArchive(raw):
		state.home = homeArchived
		ws.Plan.HomeClaimMissing = true

		return reconcilex.Healthy(reasonHomeArchived, "%s", ws.ArchivedHomeStatusMessage()), nil

	case ws.Home == nil:
		state.home = homeMissing

		return reconcilex.Unhealthy(workspacesv1alpha1.ReasonVolumeClaimLost,
			"Workspace home PVC %s is missing; restore it or recreate the Workspace", ws.Plan.HomeClaimName), nil

	case !ws.HomeBound():
		return state.observeUnboundHome()

	default:
		state.home = homeBound
		return reconcilex.Healthy(workspacesv1alpha1.ReasonVolumeClaimBound, "Workspace home PVC %s is bound", ws.Home.Name), nil
	}
}

func (s *workspaceState) observeUnboundHome() (reconcilex.Observation, error) {
	ws, raw := s.ws, s.raw()

	// Cancel the restore through the normal suspend path, which stops
	// consumers before dropping the unbound PVC. Never initiate fallback.
	if ws.DesiredSuspended() && homeclaims.RecoverableFromArchive(raw) &&
		archiveobj.IsVolumeSnapshot(raw.Status.StorageArchive.SnapshotID) {
		s.home = homeRestoreCancelled
		return reconcilex.Unhealthy(workspaceobj.ReasonProvisioning, "Workspace home volume restore waits for the Workspace to run"), nil
	}

	reason, message, err := volumeclaim.FailureReason(s, s.Kube().Client(), ws.Home)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if reason != "" {
		s.home = homeFailed
		return reconcilex.Unhealthy(reason, "%s", message), nil
	}

	waitForConsumer, err := volumeclaim.BindsOnFirstConsumer(s, s.Kube().Client(), ws.Home)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if waitForConsumer {
		// A WaitForFirstConsumer volume binds when the runtime Pod schedules,
		// so it is healthy for the Pod to start.
		s.home = homeWaitingForConsumer
		return reconcilex.Healthy(reasonWaitingForConsumer, "Workspace home PVC %s is waiting for a consumer Pod to bind", ws.Home.Name), nil
	}

	s.home = homeProvisioning

	return reconcilex.Unhealthy(workspaceobj.ReasonProvisioning, homeProvisioningMessage), nil
}

// Blocked reports a Home PVC conflict before the need that blocks the
// phase, since a conflict needs no plan.
func (p *StoragePhase) Blocked(state *workspaceState, need metav1.Condition) reconcilex.Observation {
	if state.homeErr != nil {
		return p.homeConflict(state)
	}

	return blockedByNeed(state, need)
}

// Act creates the Home PVC, recovers an archived or failed one, and
// expands a bound one.
func (p *StoragePhase) Act(state *workspaceState) (reconcilex.Observation, error) {
	if state.warmClaim != nil {
		return reconcilex.Observation{}, nil
	}

	ws, raw := state.ws, state.raw()
	defer state.publishStorage()

	switch state.home {
	case homeToCreate:
		return p.createHome(state)

	case homeMissing:
		if !archiveobj.IsArchiving(raw) {
			return reconcilex.Observation{}, nil
		}

		finalized, err := p.archiver.FinalizeSucceededPushWithMissingHome(state, state.Kube().Client(), state.Kube().LiveReader(), ws)
		state.publishArchive()
		if err != nil || !finalized {
			return state.blockedOrKeep(err)
		}

		return reconcilex.Healthy(reasonHomeArchived, "%s", ws.ArchivedHomeStatusMessage()), nil

	case homeFailed:
		handled, err := p.archiver.TryVolumeSnapshotFallback(state, state.Kube().Client(), state.Kube().LiveReader(), ws)
		if !handled {
			return reconcilex.Observation{}, err
		}

		return state.blockedOrKeep(err)

	case homeProvisioning:
		if p.archiver.NeedsVolumeSnapshotFallback(ws) {
			// NOTICE: a ProvisioningFailed Event on this PVC starts the
			// fallback; the Event watch in watches.go wakes the Workspace.
			logf.FromContext(state).V(1).Info("Waiting for VolumeSnapshot home PVC to bind or fail", "name", ws.Home.Name)
		}

		err := ws.CreateEnvironmentClaims(state, state.Kube().Client())

		return state.blockedOrKeep(err)

	case homeBound:
		p.archiver.ClearSnapshotFallback(raw.UID)

		err := ws.SyncHomeSize(state, state.Kube().Client())

		return state.blockedOrKeep(err)

	case homeNotUsed, homeArchived, homeRestoreCancelled, homeWaitingForConsumer:
		// Nothing to change: the observation is the whole report.
	}

	return reconcilex.Observation{}, nil
}

// homeConflict reports a Home PVC that this Workspace cannot use. It needs no
// plan, so it reports the conflict even while RuntimeResolved waits for it.
func (p *StoragePhase) homeConflict(state *workspaceState) reconcilex.Observation {
	// An archived home is safe in the archive while its old claim goes away.
	if volumeclaim.IsTerminating(state.homeErr) && archiveobj.IsArchived(state.raw()) {
		return reconcilex.Healthy(reasonHomeArchived, "%s", state.ws.ArchivedHomeStatusMessage())
	}

	if volumeclaim.IsTerminating(state.homeErr) && !state.ws.DesiredSuspended() && p.archiver.HasActiveSnapshotFallback(state.raw().UID) {
		return reconcilex.Unhealthy(reasonVolumeSnapshotFallback, "Waiting for failed VolumeSnapshot home PVC to finish terminating before fallback retry")
	}

	return reconcilex.Unhealthy(workspacesv1alpha1.ReasonVolumeClaimConflict, "%s", state.homeErr.Error())
}

// blockedOrKeep reports a reason from err, keeps the observed condition when
// err is nil, and fails the pass on any other error.
func (s *workspaceState) blockedOrKeep(err error) (reconcilex.Observation, error) {
	if err == nil {
		return reconcilex.Observation{}, nil
	}

	return s.blocked(err)
}

func (p *StoragePhase) createHome(state *workspaceState) (reconcilex.Observation, error) {
	ws, raw := state.ws, state.raw()
	log := logf.FromContext(state)

	retryKey := reconcilex.FormatAdmissionRetryKey(raw.UID, raw.Generation, admissionSubjectHomeClaim)
	if retryAfter, pending := p.admissionRetries.Pending(retryKey); pending {
		// NOTICE: an admission rejection leaves no object to watch, so the
		// backoff deadline is the only signal to try the claim create again.
		state.RequeueAt(state.Now().Add(retryAfter))

		return reconcilex.Observation{}, nil
	}

	claimName := ws.Plan.HomeClaimName
	if claimName == "" {
		claimName = volumeclaim.Name(volumeclaim.WorkspaceHome, raw.Name, 0)
	}

	storageSpec := ws.Plan.Storage
	sourceClaimName := ws.Plan.SourceClaimName
	sourceSnapshotName := ""

	if homeclaims.RecoverableFromArchive(raw) {
		sourceClaimName = ""

		snapName, restoreSC := p.archiver.ResolveVolumeSnapshotRestore(ws)
		if snapName != "" {
			sourceSnapshotName = snapName
			if restoreSC != "" {
				storageSpec.StorageClassName = restoreSC
			}
		}
	}

	claim := homeclaims.New(raw, homeclaims.Inputs{
		Name:               claimName,
		Storage:            storageSpec,
		Image:              ws.Plan.Image,
		Revision:           ws.Plan.Revision,
		Environment:        ws.Plan.Environment,
		SourceClaimName:    sourceClaimName,
		SourceSnapshotName: sourceSnapshotName,
	})

	err := state.Create(claim)

	switch {
	case apierrors.IsAlreadyExists(err):
		// The cache does not show a claim created before a restart yet; its
		// event starts the next pass.
		return reconcilex.Observation{}, nil

	case err != nil && reconcilex.IsAdmissionRejected(err):
		message := reconcilex.FormatAdmissionRejection("Workspace home PersistentVolumeClaim", apiStatusError(err))
		log.Info("API server rejected Workspace home PersistentVolumeClaim", "name", claimName, "message", err.Error())

		ws.Plan.HomeClaimName = ""

		// NOTICE: the rejected create produced no object to watch, so retry at
		// the admission backoff deadline.
		state.RequeueAt(state.Now().Add(p.admissionRetries.Record(retryKey)))

		return reconcilex.Unhealthy(workspacesv1alpha1.WorkspaceReasonAdmissionRejected, "%s", message), nil

	case err != nil:
		return reconcilex.Observation{}, fmt.Errorf("create Workspace home PersistentVolumeClaim: %w", err)
	}

	p.admissionRetries.Clear(retryKey)
	log.Info("Created Workspace home PersistentVolumeClaim", "name", claim.Name)

	ws.Plan.HomeClaimName = claim.Name
	ws.Home = claim

	err = ws.CreateEnvironmentClaims(state, state.Kube().Client())
	if err != nil {
		return state.blocked(err)
	}

	return reconcilex.Unhealthy(workspaceobj.ReasonProvisioning, homeProvisioningMessage), nil
}

// publishStorage records the Home PVC name and capacity in status.
func (s *workspaceState) publishStorage() {
	ws, raw := s.ws, s.raw()

	if !ws.UsesHomePVC() {
		raw.Status.HomeVolumeClaimName = ""
		raw.Status.HomeStorageCapacity = nil

		return
	}

	if ws.Plan.HomeClaimName == "" {
		return
	}

	raw.Status.HomeVolumeClaimName = ws.Plan.HomeClaimName
	if ws.Plan.HomeStorageCapacity != nil {
		raw.Status.HomeStorageCapacity = ws.Plan.HomeStorageCapacity
	}
}
