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
	"fmt"
	"maps"
	"slices"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

const (
	reasonDockerUnavailable            = "DockerUnavailable"
	reasonInvalidDockerRuntimeClass    = "InvalidDockerRuntimeClass"
	reasonDockerVolumeConflict         = "DockerVolumeConflict"
	reasonDockerVolumeProvisioning     = "DockerVolumeProvisioning"
	workspaceVolumeRoleLabel           = "workspaces.rc.ayaka.io/volume-role"
	workspaceVolumeRoleEphemeralDocker = "ephemeral-docker"
)

func workspaceDockerEnabled(workspace *workspacesv1alpha1.Workspace, dockerCfg DockerConfig) bool {
	if workspace.Spec.Docker != nil {
		return workspace.Spec.Docker.Enabled
	}

	return dockerCfg.DefaultEnabled
}

func workspaceDockerClaimName(workspaceName string) string {
	return workspaceName + "-docker"
}

func workspaceDockerEphemeralClaimName(workspaceName string) string {
	return workspaceName + "-docker-ephemeral"
}

// reconcileWorkspaceDocker validates spec.docker against the resolved
// RuntimeDefinition (privileged or unprivileged DinD, placement, LXCFS, and
// volume mode) and provisions an optional persistent or ephemeral
// /var/lib/docker PVC.
func (r *WorkspaceReconciler) reconcileWorkspaceDocker(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
) (string, string, error) {
	mgrCfg := r.effectiveManagerConfig(ctx, workspace, resolved)

	dockerCfg := mgrCfg.docker
	if !workspaceDockerEnabled(workspace, dockerCfg) {
		return "", "", nil
	}

	// Non-Linux Workspaces silently ignore the cluster-wide DefaultEnabled
	// flag unless the user explicitly requested spec.docker.enabled=true.
	if workspace.Spec.Docker == nil && resolved.runtime.OS() != corev1.Linux {
		return "", "", nil
	}

	rtPlan, reason, message, err := resolveDockerRuntimeDefinition(workspace, resolved, mgrCfg)
	if err != nil {
		return "", "", err
	}

	if reason != "" {
		return reason, message, nil
	}

	if reason := dockerCfg.UnavailableReason(); reason != "" && !rtPlan.allowsDockerWithoutFlag() {
		return reasonDockerUnavailable, "Docker is disabled on this controller: " + reason, nil
	}

	if resolved.runtime.OS() != corev1.Linux {
		return reasonDockerUnavailable, "Docker is supported only on Linux Workspaces", nil
	}

	useBlockVolume := rtPlan.UseBlockDocker
	podCfg := &rcplatform.WorkspaceDockerPodConfig{
		Image:          dockerCfg.EffectiveDinDImage(),
		RegistryMirror: dockerCfg.RegistryMirror,
		Lazy:           dockerCfg.Lazy,
		Unprivileged:   rtPlan.DockerUnprivileged,
	}

	switch {
	case workspace.Spec.Docker != nil && workspace.Spec.Docker.Volume != nil:
		claimName, reason, message, err := r.reconcileDockerPVC(ctx, workspace, *workspace.Spec.Docker.Volume, dockerCfg)
		if err != nil {
			return "", "", err
		}

		if reason != "" {
			return reason, message, nil
		}

		podCfg.DataClaimName = claimName
		resolved.dockerClaimName = claimName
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
		claimName, actualBlock, reason, message, err := r.reconcileEphemeralDockerPVC(ctx, workspace, useBlockVolume, dockerCfg)
		if err != nil {
			return "", "", err
		}

		if reason != "" {
			return reason, message, nil
		}

		podCfg.DataClaimName = claimName
		podCfg.BlockVolume = actualBlock
	default:
		defaultSize := dockerCfg.EffectiveDefaultStorage()
		podCfg.EphemeralStorage = &defaultSize
	}

	resolved.docker = podCfg

	return "", "", nil
}

func resolveDockerRuntimeDefinition(
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	mgrCfg reconciledManagerConfig,
) (*plannedRuntimeDefinition, string, string, error) {
	if resolved.runtimeDefPlanned {
		return &resolved.runtimeDef, "", "", nil
	}

	dockerCfg := mgrCfg.docker

	planned, rej := planRuntimeDefinition(workspaceRuntimeDefinitionInput(workspace, resolved, dockerCfg, nil), mgrCfg)
	if rej != nil {
		if reason := dockerCfg.UnavailableReason(); reason != "" {
			return nil, reasonDockerUnavailable, "Docker is disabled on this controller: " + reason, nil
		}

		if requestedRC := lo.FromPtr(workspace.Spec.RuntimeClassName); dockerCfg.RuntimeClass != "" && requestedRC != "" && requestedRC != dockerCfg.RuntimeClass {
			return nil, reasonInvalidDockerRuntimeClass, fmt.Sprintf(
				"Workspace spec.runtimeClassName %q conflicts with controller --docker-runtime-class %q",
				requestedRC,
				dockerCfg.RuntimeClass,
			), nil
		}

		return nil, rej.Reason, rej.Message, nil
	}

	resolved.runtimeDef = *planned
	resolved.runtimeDefPlanned = true

	if !planned.UseLXCFS {
		resolved.lxcfsDir = ""
	}

	if resolved.runtime.OS() == corev1.Linux {
		mergedRuntime, resolveErr := rcplatform.Resolve(rcplatform.Target{
			OS:        resolved.runtime.OS(),
			Placement: planned.Placement,
		})
		if resolveErr != nil {
			return nil, "", "", fmt.Errorf("build Docker runtime placement: %w", resolveErr)
		}

		resolved.runtime = mergedRuntime
	}

	return planned, "", "", nil
}

func mergeDockerPlacement(workspace *workspacesv1alpha1.Workspace, cfg DockerConfig) rcplatform.Placement {
	// Controller-configured --docker-node-selector wins over conflicting keys on
	// workspace.Spec.NodeSelector (for example, overriding a default node-pool
	// label with the cluster's VM/KVM node pool).
	nodeSelector := make(map[string]string, len(workspace.Spec.NodeSelector)+len(cfg.NodeSelector))
	maps.Copy(nodeSelector, workspace.Spec.NodeSelector)
	maps.Copy(nodeSelector, cfg.NodeSelector)

	tolerations := make([]corev1.Toleration, 0, len(cfg.Tolerations)+len(workspace.Spec.Tolerations))

	tolerations = append(tolerations, cfg.Tolerations...)

	for _, tol := range workspace.Spec.Tolerations {
		if !slices.Contains(tolerations, tol) {
			tolerations = append(tolerations, tol)
		}
	}

	var runtimeClassName *string

	switch {
	case cfg.RuntimeClass != "":
		rc := cfg.RuntimeClass
		runtimeClassName = &rc
	case workspace.Spec.RuntimeClassName != nil:
		runtimeClassName = lo.ToPtr(lo.FromPtr(workspace.Spec.RuntimeClassName))
	}

	return rcplatform.Placement{
		NodeSelector:     nodeSelector,
		Tolerations:      tolerations,
		Affinity:         workspace.Spec.Affinity,
		RuntimeClassName: runtimeClassName,
	}
}

func (r *WorkspaceReconciler) reconcileDockerPVC(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	spec workspacesv1alpha1.PersistentStorageSpec,
	dockerCfg DockerConfig,
) (string, string, string, error) {
	claimName := workspace.Status.DockerVolumeClaimName
	if claimName == "" {
		claimName = workspaceDockerClaimName(workspace.Name)
	}

	if spec.StorageClassName == "" && dockerCfg.StorageClass != "" {
		spec.StorageClassName = dockerCfg.StorageClass
	}

	if spec.Size.IsZero() {
		spec.Size = dockerCfg.EffectiveDefaultStorage()
	}

	claim := new(corev1.PersistentVolumeClaim)

	err := r.APIReader.Get(ctx, types.NamespacedName{Namespace: workspace.Namespace, Name: claimName}, claim)
	if err != nil {
		if !errors.IsNotFound(err) {
			return "", "", "", fmt.Errorf("get Workspace Docker PVC %s: %w", claimName, err)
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
				workspaceManagedByLabel:  workspace.Name,
				workspaceVolumeRoleLabel: workspaceVolumeRoleEphemeralDocker,
			},
			Spec: pvcSpec,
		}

		err := controllerutil.SetControllerReference(workspace, claim, r.Scheme)
		if err != nil {
			return "", "", "", fmt.Errorf("set Workspace owner on Docker PVC: %w", err)
		}

		err = r.Create(ctx, claim)
		if err != nil {
			return "", "", "", fmt.Errorf("create Workspace Docker PVC %s: %w", claimName, err)
		}

		logf.FromContext(ctx).Info("Created Workspace Docker PVC", "name", claimName)

		return claimName, reasonDockerVolumeProvisioning, fmt.Sprintf("Workspace Docker PVC %s is provisioning", claimName), nil
	}

	if !metav1.IsControlledBy(claim, workspace) {
		return "", reasonDockerVolumeConflict, fmt.Sprintf("PersistentVolumeClaim %s exists but is not owned by this Workspace", claim.Name), nil
	}

	if claim.Status.Phase != corev1.ClaimBound {
		failureReason, failureMessage, failureErr := persistentVolumeClaimFailure(ctx, r.Client, claim)
		if failureErr != nil {
			return "", "", "", failureErr
		} else if failureReason != "" {
			return "", failureReason, failureMessage, nil
		}

		waitForConsumer, err := bindsOnFirstConsumer(ctx, r.Client, claim)
		if err != nil {
			return "", "", "", err
		} else if waitForConsumer {
			// WaitForFirstConsumer claims bind once the Workspace Pod is scheduled.
			return claimName, "", "", nil
		}

		return claimName, reasonDockerVolumeProvisioning, fmt.Sprintf("Workspace Docker PVC %s is provisioning", claimName), nil
	}

	_, _, resizeErr := reconcilePersistentVolumeClaimSize(ctx, r.Client, claim, spec.Size)
	if resizeErr != nil {
		return "", "", "", resizeErr
	}

	return claimName, "", "", nil
}

func claimIsBlockVolume(claim *corev1.PersistentVolumeClaim) bool {
	return claim != nil && claim.Spec.VolumeMode != nil && *claim.Spec.VolumeMode == corev1.PersistentVolumeBlock
}

func (r *WorkspaceReconciler) reconcileEphemeralDockerPVC(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	useBlockVolume bool,
	dockerCfg DockerConfig,
) (string, bool, string, string, error) {
	claimName := workspaceDockerEphemeralClaimName(workspace.Name)
	claim := new(corev1.PersistentVolumeClaim)

	err := r.APIReader.Get(ctx, types.NamespacedName{Namespace: workspace.Namespace, Name: claimName}, claim)
	if err != nil {
		if !errors.IsNotFound(err) {
			return "", false, "", "", fmt.Errorf("get ephemeral Docker PVC %s: %w", claimName, err)
		}

		sc := dockerCfg.StorageClass
		defaultSize := dockerCfg.EffectiveDefaultStorage()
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
				workspaceManagedByLabel:  workspace.Name,
				workspaceVolumeRoleLabel: workspaceVolumeRoleEphemeralDocker,
			},
			Spec: pvcSpec,
		}

		err := controllerutil.SetControllerReference(workspace, claim, r.Scheme)
		if err != nil {
			return "", false, "", "", fmt.Errorf("set Workspace owner on ephemeral Docker PVC: %w", err)
		}

		err = r.Create(ctx, claim)
		if err != nil {
			return "", false, "", "", fmt.Errorf("create ephemeral Docker PVC %s: %w", claimName, err)
		}

		logf.FromContext(ctx).Info("Created ephemeral Workspace Docker PVC", "name", claimName)

		waitForConsumer, bindErr := bindsOnFirstConsumer(ctx, r.Client, claim)
		if bindErr != nil {
			return "", false, "", "", bindErr
		} else if waitForConsumer {
			return claimName, claimIsBlockVolume(claim), "", "", nil
		}

		return claimName, claimIsBlockVolume(claim), reasonDockerVolumeProvisioning, fmt.Sprintf("Ephemeral Docker PVC %s is provisioning", claimName), nil
	}

	if !metav1.IsControlledBy(claim, workspace) {
		return "", false, reasonDockerVolumeConflict, fmt.Sprintf("PersistentVolumeClaim %s exists but is not owned by this Workspace", claim.Name), nil
	}

	if !claim.DeletionTimestamp.IsZero() {
		return "", false, reasonDockerVolumeProvisioning, fmt.Sprintf("Previous ephemeral Docker PVC %s is terminating", claimName), nil
	}

	if claim.Status.Phase != corev1.ClaimBound {
		failureReason, failureMessage, failureErr := persistentVolumeClaimFailure(ctx, r.Client, claim)
		if failureErr != nil {
			return "", false, "", "", failureErr
		} else if failureReason != "" {
			return "", false, failureReason, failureMessage, nil
		}

		waitForConsumer, bindErr := bindsOnFirstConsumer(ctx, r.Client, claim)
		if bindErr != nil {
			return "", false, "", "", bindErr
		} else if waitForConsumer {
			return claimName, claimIsBlockVolume(claim), "", "", nil
		}

		return "", false, reasonDockerVolumeProvisioning, fmt.Sprintf("Ephemeral Docker PVC %s is waiting to bind", claimName), nil
	}

	return claimName, claimIsBlockVolume(claim), "", "", nil
}

func (r *WorkspaceReconciler) adoptedWarmDockerClaimName(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (string, bool) {
	claims := new(corev1.PersistentVolumeClaimList)

	err := r.APIReader.List(ctx, claims, client.InNamespace(workspace.Namespace), client.MatchingLabels{
		workspaceManagedByLabel:  workspace.Name,
		workspaceVolumeRoleLabel: workspaceVolumeRoleEphemeralDocker,
	})
	if err == nil {
		ephemeralName := workspaceDockerEphemeralClaimName(workspace.Name)
		for i := range claims.Items {
			claim := &claims.Items[i]
			if claim.Name == ephemeralName || !claim.DeletionTimestamp.IsZero() || !metav1.IsControlledBy(claim, workspace) {
				continue
			}

			return claim.Name, claimIsBlockVolume(claim)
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

	return claimName, claimIsBlockVolume(claim)
}

func (r *WorkspaceReconciler) deleteEphemeralDockerPVC(ctx context.Context, workspace *workspacesv1alpha1.Workspace) error {
	deleted := map[string]struct{}{}
	claims := new(corev1.PersistentVolumeClaimList)

	err := r.APIReader.List(ctx, claims, client.InNamespace(workspace.Namespace), client.MatchingLabels{
		workspaceManagedByLabel:  workspace.Name,
		workspaceVolumeRoleLabel: workspaceVolumeRoleEphemeralDocker,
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

	candidates := []string{workspaceDockerEphemeralClaimName(workspace.Name)}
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

func applyDockerStatus(current *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace) {
	if resolved.dockerClaimName != "" {
		current.Status.DockerVolumeClaimName = resolved.dockerClaimName
		return
	}

	if current.Spec.Docker == nil || !current.Spec.Docker.Enabled || current.Spec.Docker.Volume == nil {
		current.Status.DockerVolumeClaimName = ""
	}
}
