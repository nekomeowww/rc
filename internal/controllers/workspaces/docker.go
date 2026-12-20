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

package workspaces

import (
	"context"
	stderrors "errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/dockerclaims"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	reasonDockerVolumeConflict     = "DockerVolumeConflict"
	reasonDockerVolumeProvisioning = "DockerVolumeProvisioning"
)

// reconcileWorkspaceDocker validates spec.docker against the resolved
// RuntimeDefinition (privileged or unprivileged DinD, placement, LXCFS, and
// volume mode) and provisions an optional persistent or ephemeral
// /var/lib/docker PVC.
func (r *WorkspaceReconciler) reconcileWorkspaceDocker(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
) error {
	mgrCfg := resolved.ManagerConfig
	dockerCfg := mgrCfg.Docker

	if !mgrCfg.DockerEnabled().ToValue() {
		return nil
	}

	// Non-Linux Workspaces silently ignore the cluster-wide DefaultEnabled
	// flag unless the user explicitly requested spec.docker.enabled=true.
	if workspace.Spec.Docker == nil && resolved.Runtime.OS() != corev1.Linux {
		return nil
	}

	rtPlan := resolved.RuntimeDef
	if rtPlan == nil {
		return stderrors.New("workspace runtime definition is not resolved")
	}

	if reason := dockerCfg.UnavailableReason(); reason != "" && !rtPlan.AllowsDockerWithoutFlag() {
		return reconcilex.PermanentRejection(workspaceobj.ReasonDockerUnavailable, "Docker is disabled on this controller: "+reason)
	}

	if resolved.Runtime.OS() != corev1.Linux {
		return reconcilex.PermanentRejection(workspaceobj.ReasonDockerUnavailable, "Docker is supported only on Linux Workspaces")
	}

	session := reconcilex.NewSession(ctx, r.kube())
	podCfg := &rcplatform.WorkspaceDockerPodConfig{
		Image:          dockerCfg.DinDImage,
		RegistryMirror: dockerCfg.RegistryMirror,
		Lazy:           dockerCfg.Lazy,
		Unprivileged:   rtPlan.DockerUnprivileged,
	}

	switch {
	case workspace.Spec.Docker != nil && workspace.Spec.Docker.Volume != nil:
		claimName, err := r.reconcileDockerPVC(session, workspace, *workspace.Spec.Docker.Volume, dockerCfg)
		if err != nil {
			return err
		}

		podCfg.DataClaimName = claimName
		resolved.DockerClaimName = claimName

	case dockerCfg.StorageClass != "":
		adopted, err := dockerclaims.FindAdoptedWarmLiveOf(session, workspace)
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
		claimName, actualBlock, err := r.reconcileEphemeralDockerPVC(session, workspace, rtPlan.UseBlockDocker, dockerCfg)
		if err != nil {
			return err
		}

		podCfg.DataClaimName = claimName
		podCfg.BlockVolume = actualBlock

	default:
		defaultSize := dockerCfg.DefaultStorage.DeepCopy()
		podCfg.EphemeralStorage = &defaultSize
	}

	resolved.Docker = podCfg

	return nil
}

func (r *WorkspaceReconciler) reconcileDockerPVC(
	session reconcilex.Session,
	workspace *workspacesv1alpha1.Workspace,
	spec workspacesv1alpha1.PersistentStorageSpec,
	dockerCfg workspaceobj.DockerConfig,
) (string, error) {
	claimName := dockerclaims.PersistentName(workspace)
	if spec.StorageClassName == "" && dockerCfg.StorageClass != "" {
		spec.StorageClassName = dockerCfg.StorageClass
	}

	if spec.Size.IsZero() {
		spec.Size = dockerCfg.DefaultStorage.DeepCopy()
	}

	claim, err := dockerclaims.FindOneLive(session, workspace.Namespace, claimName)
	if err != nil {
		return "", fmt.Errorf("get Workspace Docker PVC %s: %w", claimName, err)
	}

	if claim == nil {
		claim = dockerclaims.NewPersistent(workspace, claimName, spec)

		err = dockerclaims.Create(session, workspace, claim)
		if err != nil {
			return "", err
		}

		logf.FromContext(session).Info("Created Workspace Docker PVC", "name", claimName)

		// Owns(&corev1.PersistentVolumeClaim{}) wakes the Workspace when the PVC binds.
		return "", reconcilex.PermanentRejection(reasonDockerVolumeProvisioning, fmt.Sprintf("Workspace Docker PVC %s is provisioning", claimName))
	}

	if !dockerclaims.IsOwnedBy(claim, workspace) {
		return "", reconcilex.PermanentRejection(reasonDockerVolumeConflict, fmt.Sprintf("PersistentVolumeClaim %s exists but is not owned by this Workspace", claim.Name))
	}

	if !dockerclaims.IsBound(claim) {
		failureReason, failureMessage, failureErr := volumeclaim.FailureReason(session, r.Client, claim)
		if failureErr != nil {
			return "", failureErr
		} else if failureReason != "" {
			return "", reconcilex.PermanentRejection(failureReason, failureMessage)
		}

		waitForConsumer, err := volumeclaim.BindsOnFirstConsumer(session, r.Client, claim)
		if err != nil {
			return "", err
		} else if waitForConsumer {
			// WaitForFirstConsumer claims bind once the Workspace Pod is scheduled.
			return claimName, nil
		}

		return "", reconcilex.PermanentRejection(reasonDockerVolumeProvisioning, fmt.Sprintf("Workspace Docker PVC %s is provisioning", claimName))
	}

	_, _, resizeErr := reconcilePersistentVolumeClaimSize(session, r.Client, claim, spec.Size)
	if resizeErr != nil {
		return "", resizeErr
	}

	return claimName, nil
}

func (r *WorkspaceReconciler) reconcileEphemeralDockerPVC(
	session reconcilex.Session,
	workspace *workspacesv1alpha1.Workspace,
	useBlockVolume bool,
	dockerCfg workspaceobj.DockerConfig,
) (string, bool, error) {
	claimName := dockerclaims.EphemeralName(workspace.Name)

	claim, err := dockerclaims.FindOneLive(session, workspace.Namespace, claimName)
	if err != nil {
		return "", false, fmt.Errorf("get ephemeral Docker PVC %s: %w", claimName, err)
	}

	if claim == nil {
		claim = dockerclaims.NewEphemeral(workspace, dockerCfg.StorageClass, dockerCfg.DefaultStorage, useBlockVolume)

		err = dockerclaims.Create(session, workspace, claim)
		if err != nil {
			return "", false, err
		}

		logf.FromContext(session).Info("Created ephemeral Workspace Docker PVC", "name", claimName)

		waitForConsumer, bindErr := volumeclaim.BindsOnFirstConsumer(session, r.Client, claim)
		if bindErr != nil {
			return "", false, bindErr
		} else if waitForConsumer {
			return claimName, dockerclaims.IsBlockVolume(claim), nil
		}

		return "", false, reconcilex.PermanentRejection(reasonDockerVolumeProvisioning, fmt.Sprintf("Ephemeral Docker PVC %s is provisioning", claimName))
	}

	if !dockerclaims.IsOwnedBy(claim, workspace) {
		return "", false, reconcilex.PermanentRejection(reasonDockerVolumeConflict, fmt.Sprintf("PersistentVolumeClaim %s exists but is not owned by this Workspace", claim.Name))
	}

	if dockerclaims.IsTerminating(claim) {
		return "", false, reconcilex.PermanentRejection(reasonDockerVolumeProvisioning, fmt.Sprintf("Previous ephemeral Docker PVC %s is terminating", claimName))
	}

	if !dockerclaims.IsBound(claim) {
		failureReason, failureMessage, failureErr := volumeclaim.FailureReason(session, r.Client, claim)
		if failureErr != nil {
			return "", false, failureErr
		} else if failureReason != "" {
			return "", false, reconcilex.PermanentRejection(failureReason, failureMessage)
		}

		waitForConsumer, bindErr := volumeclaim.BindsOnFirstConsumer(session, r.Client, claim)
		if bindErr != nil {
			return "", false, bindErr
		} else if waitForConsumer {
			return claimName, dockerclaims.IsBlockVolume(claim), nil
		}

		return "", false, reconcilex.PermanentRejection(reasonDockerVolumeProvisioning, fmt.Sprintf("Ephemeral Docker PVC %s is waiting to bind", claimName))
	}

	return claimName, dockerclaims.IsBlockVolume(claim), nil
}
