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
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/models/dataplanesecrets"
	"github.com/nekomeowww/rc/internal/models/dockerclaims"
	"github.com/nekomeowww/rc/internal/models/gpuclaimtemplates"
	"github.com/nekomeowww/rc/internal/models/runtimepods"
	configobj "github.com/nekomeowww/rc/internal/objects/configs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
)

const (
	reasonDockerVolumeConflict     = "DockerVolumeConflict"
	reasonDockerVolumeProvisioning = "DockerVolumeProvisioning"
)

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

		tokenSecretName, err = dataplanesecrets.UpsertGenerated(ctx, kube, live, raw, configobj.SecretConsumerWorkspaces)
		if err != nil {
			return err
		}
	}

	socketDir := strings.TrimSpace(dpCfg.SPIFFESocketDir)
	if socketDir == "" {
		socketDir = providerspiffe.DefaultSocketDir
	}

	resolved.DataPlane = &podspec.WorkspaceDataPlanePodConfig{
		SPIFFESocketDir:      socketDir,
		SPIFFESocketFile:     providerspiffe.DefaultSocketFile,
		GatewaySPIFFEID:      gatewayID,
		PodCertificateSigner: strings.TrimSpace(dpCfg.PodCertificateSigner),
		SPIFFEMode:           resolved.RuntimeDef.DecidedSPIFFEMode(),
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

	podCfg := &podspec.WorkspaceDockerPodConfig{
		Image:          dockerCfg.DinDImage,
		RegistryMirror: dockerCfg.RegistryMirror,
		Lazy:           dockerCfg.Lazy,
		Unprivileged:   rtPlan.DockerUnprivileged,
	}

	switch {
	case raw.Spec.Docker != nil && raw.Spec.Docker.Volume != nil:
		claimName, err := syncPersistentDockerPVC(ctx, kube, raw, *raw.Spec.Docker.Volume, dockerCfg)
		if err != nil {
			return err
		}

		podCfg.DataClaimName = claimName
		resolved.DockerClaimName = claimName

	case dockerCfg.StorageClass != "":
		adopted, err := dockerclaims.FindAdoptedWarmOf(ctx, kube, raw)
		if err != nil {
			return err
		}

		if adopted != nil {
			podCfg.DataClaimName = adopted.Name
			podCfg.BlockVolume = dockerclaims.IsBlockVolume(adopted)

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

	resolved.Docker = podCfg

	return nil
}

// SyncGPUClaims ensures the immutable ResourceClaimTemplate for ws.Plan.GPUPlan
// and garbage-collects superseded templates once no runtime Pod exists.
func (ws *Workspace) SyncGPUClaims(ctx context.Context, kube client.Client, live client.Reader) error {
	raw := ws.Raw
	activeTemplateName := ""

	if tmpl := ws.Plan.GPUPlan.DesiredTemplate; tmpl != nil {
		err := gpuclaimtemplates.Upsert(ctx, kube, raw, tmpl)
		if err != nil {
			return err
		}

		activeTemplateName = tmpl.Name
	}

	// Without a superseded template there is nothing to collect, so the
	// runtime Pod is not read live.
	superseded, err := gpuclaimtemplates.FindSupersededOf(ctx, kube, raw, activeTemplateName)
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
		return gpuclaimtemplates.DeleteSupersededOf(ctx, kube, raw, activeTemplateName)
	}

	return nil
}

func syncPersistentDockerPVC(
	ctx context.Context, kube client.Client,
	ws *workspacesv1alpha1.Workspace,
	spec workspacesv1alpha1.PersistentStorageSpec,
	dockerCfg workspaceobj.DockerConfig,
) (string, error) {
	claimName := dockerclaims.PersistentName(ws)
	if spec.StorageClassName == "" && dockerCfg.StorageClass != "" {
		spec.StorageClassName = dockerCfg.StorageClass
	}
	if spec.Size.IsZero() {
		spec.Size = dockerCfg.DefaultStorage.DeepCopy()
	}

	claim, err := getCachedClaim(ctx, kube, ws.Namespace, claimName)
	if err != nil {
		return "", fmt.Errorf("get Workspace Docker PVC %s: %w", claimName, err)
	}

	if claim == nil {
		err = dockerclaims.Create(ctx, kube, ws, dockerclaims.NewPersistent(ws, claimName, spec))
		if err != nil && !apierrors.IsAlreadyExists(err) {
			return "", err
		}

		logf.FromContext(ctx).Info("Created Workspace Docker PVC", "name", claimName)

		// Owns(&corev1.PersistentVolumeClaim{}) wakes the Workspace when the PVC binds.
		return "", conditions.Block(reasonDockerVolumeProvisioning, fmt.Sprintf("Workspace Docker PVC %s is provisioning", claimName))
	}

	err = ensureDockerPVCReady(ctx, kube, ws, claim, false, fmt.Sprintf("Workspace Docker PVC %s is provisioning", claimName))
	if err != nil {
		return "", err
	}
	if dockerclaims.IsBound(claim) {
		_, _, err = workspaceobj.SyncPVCSize(ctx, kube, claim, spec.Size)
		if err != nil {
			return "", err
		}
	}

	return claimName, nil
}

func syncEphemeralDockerPVC(
	ctx context.Context, kube client.Client,
	ws *workspacesv1alpha1.Workspace,
	useBlockVolume bool,
	dockerCfg workspaceobj.DockerConfig,
	podCfg *podspec.WorkspaceDockerPodConfig,
) error {
	claimName := dockerclaims.EphemeralName(ws.Name)

	claim, err := getCachedClaim(ctx, kube, ws.Namespace, claimName)
	if err != nil {
		return fmt.Errorf("get ephemeral Docker PVC %s: %w", claimName, err)
	}

	if claim == nil {
		claim = dockerclaims.NewEphemeral(ws, dockerCfg.StorageClass, dockerCfg.DefaultStorage, useBlockVolume)

		// A claim created by the last pass may not be in the cache yet.
		err = dockerclaims.Create(ctx, kube, ws, claim)
		if err != nil && !apierrors.IsAlreadyExists(err) {
			return err
		}

		logf.FromContext(ctx).Info("Created ephemeral Workspace Docker PVC", "name", claimName)

		waitForConsumer, err := volumeclaim.BindsOnFirstConsumer(ctx, kube, claim)
		if err != nil {
			return err
		}
		if !waitForConsumer {
			return conditions.Block(reasonDockerVolumeProvisioning, fmt.Sprintf("Ephemeral Docker PVC %s is provisioning", claimName))
		}
	} else {
		err = ensureDockerPVCReady(ctx, kube, ws, claim, true, fmt.Sprintf("Ephemeral Docker PVC %s is waiting to bind", claimName))
		if err != nil {
			return err
		}
	}

	podCfg.DataClaimName = claimName
	podCfg.BlockVolume = dockerclaims.IsBlockVolume(claim)

	return nil
}

func ensureDockerPVCReady(
	ctx context.Context, kube client.Client,
	ws *workspacesv1alpha1.Workspace,
	claim *corev1.PersistentVolumeClaim,
	rejectTerminating bool,
	waitMsg string,
) error {
	if !dockerclaims.IsOwnedBy(claim, ws) {
		return conditions.Block(reasonDockerVolumeConflict, fmt.Sprintf("PersistentVolumeClaim %s exists but is not owned by this Workspace", claim.Name))
	}
	if rejectTerminating && dockerclaims.IsTerminating(claim) {
		return conditions.Block(reasonDockerVolumeProvisioning, fmt.Sprintf("Previous ephemeral Docker PVC %s is terminating", claim.Name))
	}
	if dockerclaims.IsBound(claim) {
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

	return conditions.Block(reasonDockerVolumeProvisioning, waitMsg)
}
