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
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

const (
	reasonDockerUnavailable         = "DockerUnavailable"
	reasonInvalidDockerRuntimeClass = "InvalidDockerRuntimeClass"
	reasonDockerVolumeConflict      = "DockerVolumeConflict"
	reasonDockerVolumeProvisioning  = "DockerVolumeProvisioning"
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

// reconcileWorkspaceDocker validates spec.docker, merges the manager's VM
// placement onto resolved.runtime, skips LXCFS (KVM/Kata nodes do not run
// LXCFS and the guest VM provides its own /proc), and provisions an optional
// persistent /var/lib/docker PVC when spec.docker.volume is set.
func (r *WorkspaceReconciler) reconcileWorkspaceDocker(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
) (string, string, error) {
	dockerCfg := r.managerConfig(ctx).docker
	if !workspaceDockerEnabled(workspace, dockerCfg) {
		return "", "", nil
	}

	// Non-Linux Workspaces silently ignore the cluster-wide DefaultEnabled
	// flag unless the user explicitly requested spec.docker.enabled=true.
	if workspace.Spec.Docker == nil && resolved.runtime.OS() != corev1.Linux {
		return "", "", nil
	}

	mgrCfg := r.managerConfig(ctx)
	rcName, profile := resolveWorkspaceRuntimeProfile(workspace, mgrCfg)

	if reason := dockerCfg.UnavailableReason(); reason != "" && profile.DinD != managerconfig.RuntimeDinDModeUnprivileged {
		return reasonDockerUnavailable, "Docker is disabled on this controller: " + reason, nil
	}

	if resolved.runtime.OS() != corev1.Linux {
		return reasonDockerUnavailable, "Docker is supported only on Linux Workspaces", nil
	}

	// Only reject a mismatched runtimeClassName when the requested RuntimeClass
	// itself does not support DinD (e.g. allow sysbox-runc alongside kata-*).
	if requestedRuntimeClass := lo.FromPtr(workspace.Spec.RuntimeClassName); dockerCfg.RuntimeClass != "" && requestedRuntimeClass != "" && requestedRuntimeClass != dockerCfg.RuntimeClass && profile.DinD != managerconfig.RuntimeDinDModeUnprivileged && profile.DinD != managerconfig.RuntimeDinDModePrivileged {
		return reasonInvalidDockerRuntimeClass, fmt.Sprintf(
			"Workspace spec.runtimeClassName %q conflicts with controller --docker-runtime-class %q",
			requestedRuntimeClass,
			dockerCfg.RuntimeClass,
		), nil
	}

	mergedPlacement := mergeDockerPlacementWithProfile(workspace, dockerCfg, rcName, profile)

	mergedRuntime, err := rcplatform.Resolve(rcplatform.Target{
		OS:        resolved.runtime.OS(),
		Placement: mergedPlacement,
	})
	if err != nil {
		return "", "", fmt.Errorf("build Docker runtime placement: %w", err)
	}

	resolved.runtime = mergedRuntime
	// NOTICE: VM-isolated KVM/Kata nodes boot stock OS images without LXCFS,
	// and the guest microVM already virtualizes /proc and /sys.
	resolved.lxcfsDir = ""

	useBlockVolume := dockerCfg.UseBlockVolume() && profile.BlockVolumes
	podCfg := &rcplatform.WorkspaceDockerPodConfig{
		Image:          dockerCfg.EffectiveDinDImage(),
		RegistryMirror: dockerCfg.RegistryMirror,
		Lazy:           dockerCfg.Lazy,
		Unprivileged:   profile.DinD == managerconfig.RuntimeDinDModeUnprivileged,
	}

	switch {
	case workspace.Spec.Docker != nil && workspace.Spec.Docker.Volume != nil:
		claimName, reason, message, err := r.reconcileDockerPVC(ctx, workspace, *workspace.Spec.Docker.Volume)
		if err != nil {
			return "", "", err
		}

		if reason != "" {
			return reason, message, nil
		}

		podCfg.DataClaimName = claimName
		resolved.dockerClaimName = claimName
	case dockerCfg.StorageClass != "":
		if adoptedClaim := r.adoptedWarmDockerClaimName(ctx, workspace); adoptedClaim != "" {
			podCfg.DataClaimName = adoptedClaim
			podCfg.BlockVolume = useBlockVolume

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
		claimName, reason, message, err := r.reconcileEphemeralDockerPVC(ctx, workspace)
		if err != nil {
			return "", "", err
		}

		if reason != "" {
			return reason, message, nil
		}

		podCfg.DataClaimName = claimName
		podCfg.BlockVolume = useBlockVolume
	default:
		defaultSize := dockerCfg.EffectiveDefaultStorage()
		podCfg.EphemeralStorage = &defaultSize
	}

	resolved.docker = podCfg

	return "", "", nil
}

func mergeDockerPlacement(workspace *workspacesv1alpha1.Workspace, cfg DockerConfig) rcplatform.Placement {
	return mergeDockerPlacementWithProfile(workspace, cfg, "", managerconfig.RuntimeProfile{})
}

func mergeDockerPlacementWithProfile(
	workspace *workspacesv1alpha1.Workspace,
	cfg DockerConfig,
	effectiveRC string,
	profile managerconfig.RuntimeProfile,
) rcplatform.Placement {
	// Controller-configured --docker-node-selector wins over conflicting keys on
	// workspace.Spec.NodeSelector (for example, overriding a default node-pool
	// label with the cluster's VM/KVM node pool). When a non-default profile
	// (such as sysbox-runc) supplies its own placement, prefer the profile's
	// placement instead of the legacy docker.nodeSelector.
	overlaySelector := cfg.NodeSelector
	overlayTolerations := cfg.Tolerations

	if effectiveRC != "" && effectiveRC != cfg.RuntimeClass {
		overlaySelector = profile.NodeSelector
		overlayTolerations = profile.Tolerations
	} else if len(profile.NodeSelector) > 0 || len(profile.Tolerations) > 0 {
		overlaySelector = profile.NodeSelector
		overlayTolerations = profile.Tolerations
	}

	nodeSelector := make(map[string]string, len(workspace.Spec.NodeSelector)+len(overlaySelector))
	maps.Copy(nodeSelector, workspace.Spec.NodeSelector)
	maps.Copy(nodeSelector, overlaySelector)

	tolerations := make([]corev1.Toleration, 0, len(overlayTolerations)+len(workspace.Spec.Tolerations))

	tolerations = append(tolerations, overlayTolerations...)

	for _, tol := range workspace.Spec.Tolerations {
		if !slices.Contains(tolerations, tol) {
			tolerations = append(tolerations, tol)
		}
	}

	var runtimeClassName *string

	switch {
	case effectiveRC != "":
		rc := effectiveRC
		runtimeClassName = &rc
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
) (string, string, string, error) {
	claimName := workspace.Status.DockerVolumeClaimName
	if claimName == "" {
		claimName = workspaceDockerClaimName(workspace.Name)
	}

	dockerCfg := r.managerConfig(ctx).docker

	if spec.StorageClassName == "" && dockerCfg.StorageClass != "" {
		spec.StorageClassName = dockerCfg.StorageClass
	}

	if spec.Size.IsZero() {
		spec.Size = dockerCfg.EffectiveDefaultStorage()
	}

	claim := new(corev1.PersistentVolumeClaim)

	err := r.APIReader.Get(ctx, types.NamespacedName{Namespace: workspace.Namespace, Name: claimName}, claim)
	if errors.IsNotFound(err) {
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
				workspaceManagedByLabel: workspace.Name,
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
	} else if err != nil {
		return "", "", "", fmt.Errorf("get Workspace Docker PVC %s: %w", claimName, err)
	}

	if !metav1.IsControlledBy(claim, workspace) {
		return "", reasonDockerVolumeConflict, fmt.Sprintf("PersistentVolumeClaim %s exists but is not owned by this Workspace", claim.Name), nil
	}

	if claim.Status.Phase != corev1.ClaimBound {
		failureReason, failureMessage, failureErr := r.persistentVolumeClaimFailure(ctx, claim)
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

func (r *WorkspaceReconciler) reconcileEphemeralDockerPVC(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
) (string, string, string, error) {
	claimName := workspaceDockerEphemeralClaimName(workspace.Name)
	claim := new(corev1.PersistentVolumeClaim)

	err := r.APIReader.Get(ctx, types.NamespacedName{Namespace: workspace.Namespace, Name: claimName}, claim)
	if errors.IsNotFound(err) {
		dockerCfg := r.managerConfig(ctx).docker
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

		if dockerCfg.UseBlockVolume() {
			blockMode := corev1.PersistentVolumeBlock
			pvcSpec.VolumeMode = &blockMode
		}

		claim = &corev1.PersistentVolumeClaim{
			Name:      claimName,
			Namespace: workspace.Namespace,
			Labels: map[string]string{
				workspaceManagedByLabel: workspace.Name,
			},
			Spec: pvcSpec,
		}

		err := controllerutil.SetControllerReference(workspace, claim, r.Scheme)
		if err != nil {
			return "", "", "", fmt.Errorf("set Workspace owner on ephemeral Docker PVC: %w", err)
		}

		err = r.Create(ctx, claim)
		if err != nil {
			return "", "", "", fmt.Errorf("create ephemeral Docker PVC %s: %w", claimName, err)
		}

		logf.FromContext(ctx).Info("Created ephemeral Workspace Docker PVC", "name", claimName)

		waitForConsumer, bindErr := bindsOnFirstConsumer(ctx, r.Client, claim)
		if bindErr != nil {
			return "", "", "", bindErr
		} else if waitForConsumer {
			return claimName, "", "", nil
		}

		return claimName, reasonDockerVolumeProvisioning, fmt.Sprintf("Ephemeral Docker PVC %s is provisioning", claimName), nil
	} else if err != nil {
		return "", "", "", fmt.Errorf("get ephemeral Docker PVC %s: %w", claimName, err)
	}

	if !metav1.IsControlledBy(claim, workspace) {
		return "", reasonDockerVolumeConflict, fmt.Sprintf("PersistentVolumeClaim %s exists but is not owned by this Workspace", claim.Name), nil
	}

	if !claim.DeletionTimestamp.IsZero() {
		return "", reasonDockerVolumeProvisioning, fmt.Sprintf("Previous ephemeral Docker PVC %s is terminating", claimName), nil
	}

	if claim.Status.Phase != corev1.ClaimBound {
		failureReason, failureMessage, failureErr := r.persistentVolumeClaimFailure(ctx, claim)
		if failureErr != nil {
			return "", "", "", failureErr
		} else if failureReason != "" {
			return "", failureReason, failureMessage, nil
		}

		waitForConsumer, bindErr := bindsOnFirstConsumer(ctx, r.Client, claim)
		if bindErr != nil {
			return "", "", "", bindErr
		} else if waitForConsumer {
			return claimName, "", "", nil
		}

		return "", reasonDockerVolumeProvisioning, fmt.Sprintf("Ephemeral Docker PVC %s is waiting to bind", claimName), nil
	}

	return claimName, "", "", nil
}

func (r *WorkspaceReconciler) adoptedWarmDockerClaimName(ctx context.Context, workspace *workspacesv1alpha1.Workspace) string {
	if workspace.Status.RuntimePodName == "" || workspace.Status.RuntimePodName == workspace.Name {
		return ""
	}

	claimName := workspace.Status.RuntimePodName + "-docker"
	claim := new(corev1.PersistentVolumeClaim)

	err := r.APIReader.Get(ctx, types.NamespacedName{Namespace: workspace.Namespace, Name: claimName}, claim)
	if err != nil || !metav1.IsControlledBy(claim, workspace) {
		return ""
	}

	return claimName
}

func (r *WorkspaceReconciler) deleteEphemeralDockerPVC(ctx context.Context, workspace *workspacesv1alpha1.Workspace) error {
	candidates := []string{workspaceDockerEphemeralClaimName(workspace.Name)}
	if workspace.Status.RuntimePodName != "" && workspace.Status.RuntimePodName != workspace.Name {
		candidates = append(candidates, workspace.Status.RuntimePodName+"-docker")
	}

	for _, claimName := range candidates {
		claim := new(corev1.PersistentVolumeClaim)

		err := r.APIReader.Get(ctx, types.NamespacedName{Namespace: workspace.Namespace, Name: claimName}, claim)
		if errors.IsNotFound(err) {
			continue
		} else if err != nil {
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
