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

package workspace

import (
	"context"
	stderrors "errors"
	"fmt"
	"strings"

	"github.com/nekomeowww/rc/pkg/k8s/conditions"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/dataplane"
	"github.com/nekomeowww/rc/internal/models/dataplanesecrets"
	"github.com/nekomeowww/rc/internal/models/dockerpvcs"
	"github.com/nekomeowww/rc/internal/models/gpuresourceclaims"
	"github.com/nekomeowww/rc/internal/models/runtimepods"
	configobj "github.com/nekomeowww/rc/internal/objects/configs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
)

const reasonDockerVolumeConflict = "DockerVolumeConflict"

// SyncInfra performs same-pass idempotent infrastructure alignment (ServiceAccount
// RBAC, DataPlane Secret/SPIFFE config, Docker PVC, and GPU ResourceClaimTemplates).
func (ws *Workspace) SyncInfra(ctx context.Context, kube client.Client, live client.Reader) error {
	err := ws.SyncAccess(ctx, kube)
	if err != nil {
		return err
	}

	err = ws.SyncDataPlane(ctx, kube, live)
	if err != nil {
		return err
	}

	err = ws.SyncDocker(ctx, kube)
	if err != nil {
		return err
	}

	return ws.SyncGPUClaims(ctx, kube, live)
}

// SyncDataPlane prepares the access token Secret and SPIFFE/SPIRE Pod wiring
// for a Workspace with spec.dataPlane.enabled == true, attaching the resolved
// Pod config and status onto ws.Plan.
func (ws *Workspace) SyncDataPlane(ctx context.Context, kube client.Client, live client.Reader) error {
	raw, resolved := ws.Raw, ws.Plan
	if raw.Spec.DataPlane == nil || !raw.Spec.DataPlane.Enabled {
		resolved.DataPlane = nil
		resolved.DataPlaneStatus = nil

		return nil
	}

	dpCfg := resolved.ManagerConfig.Effective.DataPlane

	gatewayID := strings.TrimSpace(dpCfg.GatewaySPIFFEID)
	if gatewayID == "" {
		return stderrors.New("data plane gateway SPIFFE ID is not configured (set --data-plane-gateway-spiffe-id)")
	}

	var tokenSecretName string

	if ref := raw.Spec.DataPlane.AccessTokenSecretRef; ref != nil {
		secret, err := dataplanesecrets.FindOne(ctx, kube, raw.Namespace, ref.Name)
		if err != nil {
			return fmt.Errorf("get Data Plane token Secret %s: %w", ref.Name, err)
		}

		err = dataplanesecrets.ValidateExternal(secret, ref.Name, ref.Key)
		if err != nil {
			return err
		}

		tokenSecretName = ref.Name
	} else {
		var err error

		// NOTICE: raw create and update of the Data Plane token Secret. The create
		// has a deterministic name and treats AlreadyExists as success; the update is
		// locked on the resourceVersion it read, so a stale copy fails with 409.
		tokenSecretName, err = dataplanesecrets.UpsertGenerated(ctx, kube, live, raw, configobj.SecretConsumerWorkspaces)
		if err != nil {
			return err
		}
	}

	socketDir := strings.TrimSpace(dpCfg.SPIFFESocketDir)
	if socketDir == "" {
		socketDir = providerspiffe.DefaultSocketDir
	}

	resolved.DataPlane = &dataplane.Intent{
		SPIFFESocketDir:      socketDir,
		SPIFFESocketFile:     providerspiffe.DefaultSocketFile,
		GatewaySPIFFEID:      gatewayID,
		PodCertificateSigner: strings.TrimSpace(dpCfg.PodCertificateSigner),
		EnableSSH:            raw.Spec.DataPlane.SSH != nil && raw.Spec.DataPlane.SSH.Enabled,
	}
	resolved.DataPlaneStatus = &workspacesv1alpha1.WorkspaceDataPlaneStatus{
		AccessTokenSecretName: tokenSecretName,
	}

	return nil
}

// SyncDocker validates spec.docker against the resolved RuntimeDefinition and
// provisions an optional persistent or ephemeral /var/lib/docker PVC, storing
// the resulting Pod config onto ws.Plan.
func (ws *Workspace) SyncDocker(ctx context.Context, kube client.Client) error {
	raw, resolved := ws.Raw, ws.Plan
	mgrCfg := resolved.ManagerConfig
	dockerCfg := mgrCfg.Docker

	if !mgrCfg.DockerEnabled().ToValue() {
		return nil
	}
	// Non-Linux Workspaces silently ignore the cluster-wide DefaultEnabled
	// flag unless the user explicitly requested spec.docker.enabled=true.
	if raw.Spec.Docker == nil && resolved.Runtime.OS() != corev1.Linux {
		return nil
	}

	rtPlan := resolved.RuntimeDef
	if rtPlan == nil {
		return stderrors.New("workspace runtime definition is not resolved")
	}
	if resolved.Runtime.OS() != corev1.Linux {
		return conditions.Block(workspaceobj.ReasonDockerUnavailable, "Docker is supported only on Linux Workspaces")
	}

	podCfg := workspaceobj.NewDockerPodConfig(dockerCfg)

	switch {
	case raw.Spec.Docker != nil && raw.Spec.Docker.Volume != nil && raw.Spec.Docker.Tmpfs != nil:
		return conditions.Block(workspaceobj.ReasonIncompatibleRuntimeCapabilities, "spec.docker.volume and spec.docker.tmpfs are mutually exclusive")

	case raw.Spec.Docker != nil && raw.Spec.Docker.Volume != nil:
		claim, err := syncPersistentDockerPVC(ctx, kube, raw, *raw.Spec.Docker.Volume, rtPlan, dockerCfg)
		if err != nil {
			return err
		}

		podCfg.DataClaimName = claim.Name
		podCfg.BlockVolume = dockerpvcs.IsBlockVolume(claim)
		resolved.DockerClaimName = claim.Name

	case raw.Spec.Docker != nil && raw.Spec.Docker.Tmpfs != nil:
		size := dockerCfg.DefaultStorage.DeepCopy()
		if raw.Spec.Docker.Tmpfs.SizeLimit != nil && !raw.Spec.Docker.Tmpfs.SizeLimit.IsZero() {
			size = raw.Spec.Docker.Tmpfs.SizeLimit.DeepCopy()
		}

		podCfg.EphemeralStorage = &size

	case dockerCfg.StorageClass != "":
		adopted, err := dockerpvcs.FindAdoptedWarmOf(ctx, kube, raw)
		if err != nil {
			return err
		}

		if adopted != nil {
			podCfg.DataClaimName = adopted.Name
			podCfg.BlockVolume = dockerpvcs.IsBlockVolume(adopted)

			break
		}

		// WORKAROUND: Pre-create an ephemeral PVC synchronously before the Pod
		// instead of using Kubernetes Generic Ephemeral Volumes. Because K8s's
		// ephemeral-volume-controller creates the PVC asynchronously after Pod
		// creation, kube-scheduler fails the initial scheduling attempt and
		// enters a 1s->2s->4s backoff (~5s lost on every create and warm wake).
		// When storageArchive is enabled, this PVC is retained during
		// WarmSuspended so warm wakes reuse it without reprovisioning, and is
		// deleted once archiving completes (or immediately on suspend when
		// archiving is disabled).
		err = syncEphemeralDockerPVC(ctx, kube, raw, rtPlan.UseBlockDocker, dockerCfg, podCfg)
		if err != nil {
			return err
		}

	default:
		defaultSize := dockerCfg.DefaultStorage.DeepCopy()
		podCfg.EphemeralStorage = &defaultSize
	}

	// Retained and adopted claims can predate the current runtime selection.
	if podCfg.BlockVolume {
		err := validateDockerVolumeMode(rtPlan, corev1.PersistentVolumeBlock)
		if err != nil {
			return err
		}
	}

	resolved.Docker = podCfg

	return nil
}

// SyncGPUClaims ensures the immutable ResourceClaimTemplate for ws.Plan.GPUPlan
// and garbage-collects superseded templates once no runtime Pod exists.
func (ws *Workspace) SyncGPUClaims(ctx context.Context, kube client.Client, live client.Reader) error {
	raw := ws.Raw
	activeTemplateName := ""

	if tmpl := ws.Plan.GPUPlan.DesiredTemplate; tmpl != nil {
		// NOTICE: raw create, with no expectation. The template name is
		// deterministic, and AlreadyExists reads the template again and checks its
		// owner, so a stale cache cannot create it twice. Candidate to move to
		// Pass.Create.
		err := gpuresourceclaims.Upsert(ctx, kube, raw, tmpl)
		if err != nil {
			return err
		}

		activeTemplateName = tmpl.Name
	}

	// Without a superseded template there is nothing to collect, so the
	// runtime Pod is not read live.
	superseded, err := gpuresourceclaims.FindSupersededOf(ctx, kube, raw, activeTemplateName)
	if err != nil || len(superseded) == 0 {
		return err
	}

	// Skip live Pod check while the runtime Pod is present in the informer
	// cache; superseded templates are only GC'd once no Pod references them.
	cachedPod, err := runtimepods.FindOneOf(ctx, kube, raw)
	if err != nil {
		return fmt.Errorf("check cached runtime Pod before ResourceClaimTemplate GC: %w", err)
	}
	if cachedPod != nil {
		return nil
	}

	pod, err := runtimepods.FindOneLiveOf(ctx, live, raw)
	if err != nil {
		return fmt.Errorf("check runtime Pod absence before ResourceClaimTemplate GC: %w", err)
	}
	if pod == nil {
		// NOTICE: raw deletes with no UID precondition. Only templates this
		// Workspace controls whose name is not the active one are deleted, so any
		// template of such a name is superseded, even one recreated after the cache
		// read.
		return gpuresourceclaims.DeleteSupersededOf(ctx, kube, raw, activeTemplateName)
	}

	return nil
}

func syncPersistentDockerPVC(
	ctx context.Context, kube client.Client,
	ws *workspacesv1alpha1.Workspace,
	spec workspacesv1alpha1.PersistentStorageSpec,
	rtPlan *workspaceobj.PlannedRuntimeDefinition,
	dockerCfg workspaceobj.DockerConfig,
) (*corev1.PersistentVolumeClaim, error) {
	claimName := dockerpvcs.PersistentName(ws)
	if spec.StorageClassName == "" && dockerCfg.StorageClass != "" {
		spec.StorageClassName = dockerCfg.StorageClass
	}
	if spec.Size.IsZero() {
		spec.Size = dockerCfg.DefaultStorage.DeepCopy()
	}

	explicitVolumeMode := spec.VolumeMode != nil
	if explicitVolumeMode {
		err := validateDockerVolumeMode(rtPlan, *spec.VolumeMode)
		if err != nil {
			return nil, err
		}
	} else if rtPlan.UseBlockDocker {
		spec.VolumeMode = ptr.To(corev1.PersistentVolumeBlock)
	}

	claim, err := getCachedClaim(ctx, kube, ws.Namespace, claimName)
	if err != nil {
		return nil, fmt.Errorf("get Workspace Docker PVC %s: %w", claimName, err)
	}

	if claim == nil {
		claim = dockerpvcs.NewPersistent(ws, claimName, spec)

		// NOTICE: raw create, with no expectation. The name is deterministic and
		// AlreadyExists counts as success, so a stale cache cannot create it twice.
		// Candidate to move to Pass.Create.
		err = dockerpvcs.Create(ctx, kube, ws, claim)
		if err != nil && !apierrors.IsAlreadyExists(err) {
			return nil, err
		}

		logf.FromContext(ctx).Info("Created Workspace Docker PVC", "name", claimName)

		waitForConsumer, err := volumeclaim.BindsOnFirstConsumer(ctx, kube, claim)
		if err != nil {
			return nil, err
		}
		if !waitForConsumer {
			// Owns(&corev1.PersistentVolumeClaim{}) wakes the Workspace when the PVC binds.
			return nil, conditions.Block(workspacesv1alpha1.WorkspaceReasonDockerVolumeProvisioning, "Workspace Docker PVC "+claimName+" is provisioning")
		}

		return claim, nil
	}

	err = ensureDockerPVCReady(ctx, kube, ws, claim, false, "Workspace Docker PVC "+claimName+" is provisioning")
	if err != nil {
		return nil, err
	}

	actualMode := corev1.PersistentVolumeFilesystem
	if dockerpvcs.IsBlockVolume(claim) {
		actualMode = corev1.PersistentVolumeBlock
	}
	if explicitVolumeMode && *spec.VolumeMode != actualMode {
		return nil, conditions.Block(
			workspaceobj.ReasonIncompatibleRuntimeCapabilities,
			fmt.Sprintf("Requested volumeMode=%s conflicts with Docker PVC %s volumeMode=%s", *spec.VolumeMode, claimName, actualMode),
		)
	}

	err = validateDockerVolumeMode(rtPlan, actualMode)
	if err != nil {
		return nil, err
	}

	if dockerpvcs.IsBound(claim) {
		// NOTICE: raw resize patch of a spec field, which no Pass method writes. It
		// patches to the target value, so a patch from a stale copy is idempotent.
		_, _, err = workspaceobj.SyncPVCSize(ctx, kube, claim, spec.Size)
		if err != nil {
			return nil, err
		}
	}

	return claim, nil
}

func validateDockerVolumeMode(rtPlan *workspaceobj.PlannedRuntimeDefinition, mode corev1.PersistentVolumeMode) error {
	if mode == corev1.PersistentVolumeBlock && rtPlan.DockerMode == runtimedef.DockerModeUnprivileged {
		return conditions.Block(
			workspaceobj.ReasonIncompatibleRuntimeCapabilities,
			fmt.Sprintf("RuntimeClass %q does not support volumeMode=%s Docker PVCs", rtPlan.RuntimeClassName, mode),
		)
	}
	if rtPlan.Definition.Capabilities != nil && !rtPlan.Definition.SupportsVolumeMode(mode) {
		return conditions.Block(
			workspaceobj.ReasonIncompatibleRuntimeCapabilities,
			fmt.Sprintf("RuntimeClass %q does not support volumeMode=%s Docker PVCs", rtPlan.RuntimeClassName, mode),
		)
	}

	return nil
}

func syncEphemeralDockerPVC(
	ctx context.Context, kube client.Client,
	ws *workspacesv1alpha1.Workspace,
	useBlockVolume bool,
	dockerCfg workspaceobj.DockerConfig,
	podCfg *podspec.WorkspaceDockerPodConfig,
) error {
	claimName := dockerpvcs.EphemeralName(ws.Name)

	claim, err := getCachedClaim(ctx, kube, ws.Namespace, claimName)
	if err != nil {
		return fmt.Errorf("get ephemeral Docker PVC %s: %w", claimName, err)
	}

	if claim == nil {
		claim = dockerpvcs.NewEphemeral(ws, dockerCfg.StorageClass, dockerCfg.DefaultStorage, useBlockVolume)

		// NOTICE: raw create, with no expectation. The name is deterministic and
		// AlreadyExists counts as success, so a stale cache cannot create it twice.
		// Candidate to move to Pass.Create.
		//
		// A claim created by the last pass may not be in the cache yet.
		err = dockerpvcs.Create(ctx, kube, ws, claim)
		if err != nil && !apierrors.IsAlreadyExists(err) {
			return err
		}

		logf.FromContext(ctx).Info("Created ephemeral Workspace Docker PVC", "name", claimName)

		waitForConsumer, err := volumeclaim.BindsOnFirstConsumer(ctx, kube, claim)
		if err != nil {
			return err
		}
		if !waitForConsumer {
			return conditions.Block(workspacesv1alpha1.WorkspaceReasonDockerVolumeProvisioning, "Ephemeral Docker PVC "+claimName+" is provisioning")
		}
	} else {
		err = ensureDockerPVCReady(ctx, kube, ws, claim, true, "Ephemeral Docker PVC "+claimName+" is waiting to bind")
		if err != nil {
			return err
		}
	}

	podCfg.DataClaimName = claimName
	podCfg.BlockVolume = dockerpvcs.IsBlockVolume(claim)

	return nil
}

func ensureDockerPVCReady(
	ctx context.Context, kube client.Client,
	ws *workspacesv1alpha1.Workspace,
	claim *corev1.PersistentVolumeClaim,
	rejectTerminating bool,
	waitMsg string,
) error {
	if !dockerpvcs.IsOwnedBy(claim, ws) {
		return conditions.Block(reasonDockerVolumeConflict, "PersistentVolumeClaim "+claim.Name+" exists but is not owned by this Workspace")
	}
	if rejectTerminating && dockerpvcs.IsTerminating(claim) {
		return conditions.Block(workspacesv1alpha1.WorkspaceReasonDockerVolumeProvisioning, "Previous ephemeral Docker PVC "+claim.Name+" is terminating")
	}
	if dockerpvcs.IsBound(claim) {
		return nil
	}

	failureReason, failureMessage, err := volumeclaim.FailureReason(ctx, kube, claim)
	if err != nil {
		return err
	}
	if failureReason != "" {
		return conditions.Block(failureReason, failureMessage)
	}

	waitForConsumer, err := volumeclaim.BindsOnFirstConsumer(ctx, kube, claim)
	if err != nil {
		return err
	}
	if waitForConsumer {
		// WaitForFirstConsumer claims bind once the Workspace Pod is scheduled.
		return nil
	}

	return conditions.Block(workspacesv1alpha1.WorkspaceReasonDockerVolumeProvisioning, waitMsg)
}
