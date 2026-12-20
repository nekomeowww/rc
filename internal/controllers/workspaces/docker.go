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
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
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

	useBlockVolume := rtPlan.UseBlockDocker
	podCfg := &rcplatform.WorkspaceDockerPodConfig{
		Image:          dockerCfg.DinDImage,
		RegistryMirror: dockerCfg.RegistryMirror,
		Lazy:           dockerCfg.Lazy,
		Unprivileged:   rtPlan.DockerUnprivileged,
	}

	switch {
	case workspace.Spec.Docker != nil && workspace.Spec.Docker.Volume != nil:
		claimName, err := r.reconcileDockerPVC(ctx, workspace, *workspace.Spec.Docker.Volume, dockerCfg)
		if err != nil {
			return err
		}

		podCfg.DataClaimName = claimName
		resolved.DockerClaimName = claimName
	case dockerCfg.StorageClass != "":
		if adoptedClaim, actualBlock := r.adoptedWarmDockerClaimName(ctx, workspace); adoptedClaim != "" {
			podCfg.DataClaimName = adoptedClaim
			podCfg.BlockVolume = actualBlock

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
		claimName, actualBlock, err := r.reconcileEphemeralDockerPVC(ctx, workspace, useBlockVolume, dockerCfg)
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
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	spec workspacesv1alpha1.PersistentStorageSpec,
	dockerCfg workspaceobj.DockerConfig,
) (string, error) {
	claimName := workspace.Status.DockerVolumeClaimName
	if claimName == "" {
		claimName = workspaceobj.WorkspaceDockerClaimName(workspace.Name)
	}

	if spec.StorageClassName == "" && dockerCfg.StorageClass != "" {
		spec.StorageClassName = dockerCfg.StorageClass
	}

	if spec.Size.IsZero() {
		spec.Size = dockerCfg.DefaultStorage.DeepCopy()
	}

	claim := new(corev1.PersistentVolumeClaim)

	err := r.APIReader.Get(ctx, types.NamespacedName{Namespace: workspace.Namespace, Name: claimName}, claim)
	if err != nil {
		if !errors.IsNotFound(err) {
			return "", fmt.Errorf("get Workspace Docker PVC %s: %w", claimName, err)
		}

		accessModes := spec.AccessModes
		if len(accessModes) == 0 {
			accessModes = []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}
		}

		pvcSpec := corev1.PersistentVolumeClaimSpec{
			AccessModes: accessModes,
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: spec.Size.DeepCopy(),
				},
			},
		}

		if spec.StorageClassName != "" {
			sc := spec.StorageClassName
			pvcSpec.StorageClassName = &sc
		}

		claim = &corev1.PersistentVolumeClaim{
			Name:      claimName,
			Namespace: workspace.Namespace,
			Labels: map[string]string{
				workspaceobj.WorkspaceManagedByLabel: workspace.Name,
			},
			Spec: pvcSpec,
		}

		err := controllerutil.SetControllerReference(workspace, claim, r.Scheme)
		if err != nil {
			return "", fmt.Errorf("set Workspace owner on Docker PVC: %w", err)
		}

		err = r.Create(ctx, claim)
		if err != nil {
			return "", fmt.Errorf("create Workspace Docker PVC %s: %w", claimName, err)
		}

		logf.FromContext(ctx).Info("Created Workspace Docker PVC", "name", claimName)

		return "", reconcilex.RetryableRejection(reasonDockerVolumeProvisioning, fmt.Sprintf("Workspace Docker PVC %s is provisioning", claimName), workspaceDependencyRequeue)
	}

	if !metav1.IsControlledBy(claim, workspace) {
		return "", reconcilex.PermanentRejection(reasonDockerVolumeConflict, fmt.Sprintf("PersistentVolumeClaim %s exists but is not owned by this Workspace", claim.Name))
	}

	if claim.Status.Phase != corev1.ClaimBound {
		failureReason, failureMessage, failureErr := volumeclaim.FailureReason(ctx, r.Client, claim)
		if failureErr != nil {
			return "", failureErr
		} else if failureReason != "" {
			return "", reconcilex.PermanentRejection(failureReason, failureMessage)
		}

		waitForConsumer, err := volumeclaim.BindsOnFirstConsumer(ctx, r.Client, claim)
		if err != nil {
			return "", err
		} else if waitForConsumer {
			// WaitForFirstConsumer claims bind once the Workspace Pod is scheduled.
			return claimName, nil
		}

		return "", reconcilex.RetryableRejection(reasonDockerVolumeProvisioning, fmt.Sprintf("Workspace Docker PVC %s is provisioning", claimName), workspaceDependencyRequeue)
	}

	_, _, resizeErr := reconcilePersistentVolumeClaimSize(ctx, r.Client, claim, spec.Size)
	if resizeErr != nil {
		return "", resizeErr
	}

	return claimName, nil
}

func (r *WorkspaceReconciler) reconcileEphemeralDockerPVC(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	useBlockVolume bool,
	dockerCfg workspaceobj.DockerConfig,
) (string, bool, error) {
	claimName := workspaceobj.WorkspaceDockerEphemeralClaimName(workspace.Name)
	claim := new(corev1.PersistentVolumeClaim)

	err := r.APIReader.Get(ctx, types.NamespacedName{Namespace: workspace.Namespace, Name: claimName}, claim)
	if err != nil {
		if !errors.IsNotFound(err) {
			return "", false, fmt.Errorf("get ephemeral Docker PVC %s: %w", claimName, err)
		}

		sc := dockerCfg.StorageClass
		defaultSize := dockerCfg.DefaultStorage.DeepCopy()
		pvcSpec := corev1.PersistentVolumeClaimSpec{
			AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			StorageClassName: &sc,
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: defaultSize,
				},
			},
		}

		if useBlockVolume {
			blockMode := corev1.PersistentVolumeBlock
			pvcSpec.VolumeMode = &blockMode
		}

		claim = &corev1.PersistentVolumeClaim{
			Name:      claimName,
			Namespace: workspace.Namespace,
			Labels: map[string]string{
				workspaceobj.WorkspaceManagedByLabel:  workspace.Name,
				workspaceobj.WorkspaceVolumeRoleLabel: workspaceobj.WorkspaceVolumeRoleEphemeralDocker,
			},
			Spec: pvcSpec,
		}

		err := controllerutil.SetControllerReference(workspace, claim, r.Scheme)
		if err != nil {
			return "", false, fmt.Errorf("set Workspace owner on ephemeral Docker PVC: %w", err)
		}

		err = r.Create(ctx, claim)
		if err != nil {
			return "", false, fmt.Errorf("create ephemeral Docker PVC %s: %w", claimName, err)
		}

		logf.FromContext(ctx).Info("Created ephemeral Workspace Docker PVC", "name", claimName)

		waitForConsumer, bindErr := volumeclaim.BindsOnFirstConsumer(ctx, r.Client, claim)
		if bindErr != nil {
			return "", false, bindErr
		} else if waitForConsumer {
			return claimName, workspaceobj.ClaimIsBlockVolume(claim), nil
		}

		return "", false, reconcilex.RetryableRejection(reasonDockerVolumeProvisioning, fmt.Sprintf("Ephemeral Docker PVC %s is provisioning", claimName), workspaceDependencyRequeue)
	}

	if !metav1.IsControlledBy(claim, workspace) {
		return "", false, reconcilex.PermanentRejection(reasonDockerVolumeConflict, fmt.Sprintf("PersistentVolumeClaim %s exists but is not owned by this Workspace", claim.Name))
	}

	if !claim.DeletionTimestamp.IsZero() {
		return "", false, reconcilex.RetryableRejection(reasonDockerVolumeProvisioning, fmt.Sprintf("Previous ephemeral Docker PVC %s is terminating", claimName), workspaceDependencyRequeue)
	}

	if claim.Status.Phase != corev1.ClaimBound {
		failureReason, failureMessage, failureErr := volumeclaim.FailureReason(ctx, r.Client, claim)
		if failureErr != nil {
			return "", false, failureErr
		} else if failureReason != "" {
			return "", false, reconcilex.PermanentRejection(failureReason, failureMessage)
		}

		waitForConsumer, bindErr := volumeclaim.BindsOnFirstConsumer(ctx, r.Client, claim)
		if bindErr != nil {
			return "", false, bindErr
		} else if waitForConsumer {
			return claimName, workspaceobj.ClaimIsBlockVolume(claim), nil
		}

		return "", false, reconcilex.RetryableRejection(reasonDockerVolumeProvisioning, fmt.Sprintf("Ephemeral Docker PVC %s is waiting to bind", claimName), workspaceDependencyRequeue)
	}

	return claimName, workspaceobj.ClaimIsBlockVolume(claim), nil
}

func (r *WorkspaceReconciler) adoptedWarmDockerClaimName(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (string, bool) {
	claims := new(corev1.PersistentVolumeClaimList)

	err := r.APIReader.List(ctx, claims, client.InNamespace(workspace.Namespace), client.MatchingLabels{
		workspaceobj.WorkspaceManagedByLabel:  workspace.Name,
		workspaceobj.WorkspaceVolumeRoleLabel: workspaceobj.WorkspaceVolumeRoleEphemeralDocker,
	})
	if err == nil {
		ephemeralName := workspaceobj.WorkspaceDockerEphemeralClaimName(workspace.Name)
		for i := range claims.Items {
			claim := &claims.Items[i]
			if claim.Name == ephemeralName || !claim.DeletionTimestamp.IsZero() || !metav1.IsControlledBy(claim, workspace) {
				continue
			}

			return claim.Name, workspaceobj.ClaimIsBlockVolume(claim)
		}
	}

	if workspace.Status.RuntimePodName == "" || workspace.Status.RuntimePodName == workspace.Name {
		return "", false
	}

	claimName := workspace.Status.RuntimePodName + "-docker"
	claim := new(corev1.PersistentVolumeClaim)

	err = r.APIReader.Get(ctx, types.NamespacedName{Namespace: workspace.Namespace, Name: claimName}, claim)
	if err != nil || !claim.DeletionTimestamp.IsZero() || !metav1.IsControlledBy(claim, workspace) {
		return "", false
	}

	return claimName, workspaceobj.ClaimIsBlockVolume(claim)
}

func (r *WorkspaceReconciler) deleteEphemeralDockerPVC(ctx context.Context, workspace *workspacesv1alpha1.Workspace) error {
	deleted := map[string]struct{}{}
	claims := new(corev1.PersistentVolumeClaimList)

	err := r.APIReader.List(ctx, claims, client.InNamespace(workspace.Namespace), client.MatchingLabels{
		workspaceobj.WorkspaceManagedByLabel:  workspace.Name,
		workspaceobj.WorkspaceVolumeRoleLabel: workspaceobj.WorkspaceVolumeRoleEphemeralDocker,
	})
	if err != nil {
		return fmt.Errorf("list ephemeral Docker PVCs: %w", err)
	}

	for i := range claims.Items {
		claim := &claims.Items[i]
		if !metav1.IsControlledBy(claim, workspace) {
			continue
		}

		err = r.Delete(ctx, claim)
		if err != nil && !errors.IsNotFound(err) {
			return fmt.Errorf("delete ephemeral Docker PVC %s: %w", claim.Name, err)
		}

		deleted[claim.Name] = struct{}{}
	}

	candidates := []string{workspaceobj.WorkspaceDockerEphemeralClaimName(workspace.Name)}
	if workspace.Status.RuntimePodName != "" && workspace.Status.RuntimePodName != workspace.Name {
		candidates = append(candidates, workspace.Status.RuntimePodName+"-docker")
	}

	for _, claimName := range candidates {
		if _, alreadyDeleted := deleted[claimName]; alreadyDeleted {
			continue
		}

		claim := new(corev1.PersistentVolumeClaim)

		err := r.APIReader.Get(ctx, types.NamespacedName{Namespace: workspace.Namespace, Name: claimName}, claim)
		if err != nil {
			if errors.IsNotFound(err) {
				continue
			}

			return fmt.Errorf("get ephemeral Docker PVC %s: %w", claimName, err)
		}

		if !metav1.IsControlledBy(claim, workspace) {
			continue
		}

		err = r.Delete(ctx, claim)
		if err != nil && !errors.IsNotFound(err) {
			return fmt.Errorf("delete ephemeral Docker PVC %s: %w", claimName, err)
		}
	}

	return nil
}
