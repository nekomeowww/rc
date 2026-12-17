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
	"slices"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/podresize"
)

func workspaceRuntimePodKey(workspace *workspacesv1alpha1.Workspace) types.NamespacedName {
	name := workspace.Status.RuntimePodName
	if name == "" {
		name = workspace.Name
	}

	return types.NamespacedName{Namespace: workspace.Namespace, Name: name}
}

func workspaceWarmPoolName(workspace *workspacesv1alpha1.Workspace, defaultWarmPool string) string {
	if workspace.Spec.WarmPoolRef != nil && workspace.Spec.WarmPoolRef.Name != "" {
		return workspace.Spec.WarmPoolRef.Name
	}

	return defaultWarmPool
}

// workspaceEligibleForWarmPool reports whether workspace uses only fields
// compatible with pre-warmed Pods; Workspaces needing custom init, DataPlane,
// Environments, Credentials, Services, persistent Docker volumes, or custom
// scheduling fall back to cold start.
func workspaceEligibleForWarmPool(workspace *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace, defaultWarmPool string) bool {
	if workspaceWarmPoolName(workspace, defaultWarmPool) == "" {
		return false
	}

	if workspace.Status.RuntimePodName != "" || workspace.Status.HomeVolumeClaimName != "" {
		return false
	}

	if planDesiredState(workspace.Spec) != workspacesv1alpha1.WorkspaceDesiredStateRunning {
		return false
	}

	if resolved.runtime.OS() != corev1.Linux {
		return false
	}

	if workspace.Spec.DataPlane != nil && workspace.Spec.DataPlane.Enabled {
		return false
	}

	if workspace.Spec.Docker != nil && workspace.Spec.Docker.Volume != nil {
		return false
	}

	if len(workspace.Spec.Environments) > 0 || len(workspace.Spec.Services) > 0 ||
		len(workspace.Spec.ConfigMapRefs) > 0 || len(workspace.Spec.SecretRefs) > 0 ||
		len(workspace.Spec.CredentialRefs) > 0 || len(workspace.Spec.AgentCredentialRefs) > 0 ||
		len(workspace.Spec.Mounts) > 0 || workspace.Spec.Needy != nil {
		return false
	}

	if workspace.Spec.GPU != nil || len(workspace.Spec.ResourceClaims) > 0 ||
		workspace.Spec.ServiceAccountName != "" ||
		workspace.Spec.PriorityClassName != "" || len(workspace.Spec.NodeSelector) > 0 ||
		len(workspace.Spec.Tolerations) > 0 || workspace.Spec.Affinity != nil {
		return false
	}

	return true
}

func warmPodMatchesWorkspace(
	candidate *corev1.Pod,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	desiredResources corev1.ResourceRequirements,
	mgrCfg reconciledManagerConfig,
) bool {
	if len(candidate.Spec.Containers) == 0 {
		return false
	}

	if resolved.image != "" && candidate.Spec.Containers[0].Image != resolved.image {
		return false
	}

	wantDocker := workspaceDockerEnabled(workspace, mgrCfg.docker)
	dockerIdx := slices.IndexFunc(candidate.Spec.InitContainers, func(c corev1.Container) bool {
		return c.Name == rcplatform.DockerContainerName
	})
	hasDocker := dockerIdx >= 0

	if wantDocker != hasDocker {
		return false
	}

	if wantDocker {
		gotPrivileged := candidate.Spec.InitContainers[dockerIdx].SecurityContext != nil &&
			ptr.Deref(candidate.Spec.InitContainers[dockerIdx].SecurityContext.Privileged, false)
		wantPrivileged := !resolved.runtimeDef.DockerUnprivileged

		if wantPrivileged != gotPrivileged {
			return false
		}
	}

	wantRC := resolved.runtimeDef.RuntimeClassName
	if !resolved.runtimeDefPlanned {
		wantRC = effectiveRuntimeClassName(
			workspace.Spec.RuntimeClassName,
			mgrCfg.defaultRuntimeClassName,
			mgrCfg.docker.RuntimeClass,
			wantDocker,
		)
	}

	if wantRC != ptr.Deref(candidate.Spec.RuntimeClassName, "") {
		return false
	}

	if ptr.Deref(resolved.runtimeDef.HostUsers, true) != ptr.Deref(candidate.Spec.HostUsers, true) {
		return false
	}

	wantVolumeMode := resolveHomeVolumeMode(&resolved.storage, mgrCfg.homeVolumeMode)
	if (wantVolumeMode == corev1.PersistentVolumeBlock) != rcplatform.PodUsesBlockHomeVolume(candidate) {
		return false
	}

	// QoS class is immutable in Kubernetes; never adopt a Pod whose QoS class
	// would cause in-place pods/resize to fail permanently.
	wantQoS := podresize.ComputeContainerQoS(desiredResources)
	podQoS := candidate.Status.QOSClass

	if podQoS == "" && candidate.Spec.Resources != nil {
		podQoS = podresize.ComputeContainerQoS(*candidate.Spec.Resources)
	}

	if podQoS == "" {
		podQoS = podresize.ComputeContainerQoS(candidate.Spec.Containers[0].Resources)
	}

	if wantQoS != podQoS {
		return false
	}

	// Runtimes whose RuntimeDefinition does not support in-place vCPU/memory
	// resize (such as Kata or Sysbox) would immediately destroy and rebuild a
	// mismatched Pod.
	requiresRebuildForResize := rcplatform.RuntimeClassRequiresPodRebuildForResize(candidate.Spec.RuntimeClassName)
	if resolved.runtimeDefPlanned {
		requiresRebuildForResize = !resolved.runtimeDef.Definition.SupportsInPlaceResize()
	}

	if requiresRebuildForResize {
		if plan, ok := planPodResourceResize(candidate, desiredResources); ok && plan.needsResize {
			return false
		}
	}

	return true
}

// tryClaimWarmPoolPod atomically adopts a Ready, compatible Pod (and its Home
// and optional Docker PVCs) from workspace.Spec.WarmPoolRef. It is idempotent
// across partial failures (for example, if Pod adoption succeeded but status
// persistence failed on the previous attempt).
func (r *WorkspaceReconciler) tryClaimWarmPoolPod(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
) (bool, error) {
	mgrCfg := r.managerConfig(ctx)

	poolName := workspaceWarmPoolName(workspace, mgrCfg.defaultWarmPool)
	if !workspaceEligibleForWarmPool(workspace, resolved, mgrCfg.defaultWarmPool) {
		return false, nil
	}

	// Idempotency: if a previous attempt already adopted a warm Pod for this
	// Workspace before Status().Update succeeded, finish binding that Pod
	// rather than claiming a second one.
	existing, err := r.findAlreadyClaimedWarmPod(ctx, workspace)
	if err != nil {
		return false, err
	}

	if existing != nil {
		return r.finalizeWarmPodClaim(ctx, workspace, existing, nil)
	}

	desiredResources := workspaceResources(workspace.Spec, resolved.gpuResources)

	candidates := new(corev1.PodList)

	err = r.APIReader.List(ctx, candidates,
		client.InNamespace(workspace.Namespace),
		client.MatchingLabels{
			warmPoolNameLabel:  poolName,
			warmPoolStateLabel: warmPoolStateAvailable,
		},
	)
	if err != nil {
		return false, fmt.Errorf("list warm pool Pods for claim: %w", err)
	}

	for i := range candidates.Items {
		candidate := candidates.Items[i]
		if !candidate.DeletionTimestamp.IsZero() || !conditions.IsPodReady(&candidate) {
			continue
		}

		if !warmPodMatchesWorkspace(&candidate, workspace, resolved, desiredResources, mgrCfg) {
			continue
		}

		homeName := podHomeClaimName(&candidate)
		if homeName == "" {
			continue
		}

		var home *corev1.PersistentVolumeClaim

		if want := resolved.storage.StorageClassName; want != "" {
			key := client.ObjectKey{Namespace: candidate.Namespace, Name: homeName}

			home, err = r.findMatchingWarmHome(ctx, key, want)
			if err != nil {
				return false, err
			}

			if home == nil {
				continue
			}
		}

		candidate.OwnerReferences = nil

		err = controllerutil.SetControllerReference(workspace, &candidate, r.Scheme)
		if err != nil {
			return false, fmt.Errorf("set Workspace owner on warm Pod %s: %w", candidate.Name, err)
		}

		if candidate.Labels == nil {
			candidate.Labels = map[string]string{}
		}

		candidate.Labels[workspaceManagedByLabel] = workspace.Name
		candidate.Labels[warmPoolStateLabel] = warmPoolStateClaimed

		if candidate.Annotations == nil {
			candidate.Annotations = map[string]string{}
		}

		candidate.Annotations[warmPoolAdoptedTopologyPendingAnnotation] = warmPoolTopologyPendingValue

		err = r.Update(ctx, &candidate)
		if err != nil {
			if apierrors.IsConflict(err) || apierrors.IsNotFound(err) {
				continue
			}

			return false, fmt.Errorf("adopt warm Pod %s: %w", candidate.Name, err)
		}

		return r.finalizeWarmPodClaim(ctx, workspace, &candidate, home)
	}

	return false, nil
}

// Check the provisioned Home before transferring Pod ownership. The pool
// template may have changed since provisioning or left class selection to Kubernetes.
func (r *WorkspaceReconciler) findMatchingWarmHome(ctx context.Context, key client.ObjectKey, want string) (*corev1.PersistentVolumeClaim, error) {
	home := new(corev1.PersistentVolumeClaim)

	err := r.APIReader.Get(ctx, key, home)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("check storage class of warm Home PVC %s: %w", key.Name, err)
	}

	if !home.DeletionTimestamp.IsZero() || home.Spec.StorageClassName == nil || *home.Spec.StorageClassName != want {
		return nil, nil
	}

	return home, nil
}

func (r *WorkspaceReconciler) findAlreadyClaimedWarmPod(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (*corev1.Pod, error) {
	claimed := new(corev1.PodList)

	err := r.APIReader.List(ctx, claimed,
		client.InNamespace(workspace.Namespace),
		client.MatchingLabels{
			workspaceManagedByLabel: workspace.Name,
			warmPoolStateLabel:      warmPoolStateClaimed,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("list claimed warm Pods for Workspace %s: %w", workspace.Name, err)
	}

	for i := range claimed.Items {
		pod := &claimed.Items[i]
		if pod.DeletionTimestamp.IsZero() && metav1.IsControlledBy(pod, workspace) {
			return pod, nil
		}
	}

	return nil, nil
}

func (r *WorkspaceReconciler) finalizeWarmPodClaim(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	candidate *corev1.Pod,
	home *corev1.PersistentVolumeClaim,
) (bool, error) {
	homePVCName := podHomeClaimName(candidate)
	if homePVCName == "" {
		return false, fmt.Errorf("adopted warm Pod %s has no home PVC", candidate.Name)
	}

	dockerPVCName := podDockerClaimName(candidate)

	for _, pvcName := range []string{homePVCName, dockerPVCName} {
		if pvcName == "" {
			continue
		}

		// Keep the checked Home's resource version so a concurrent write
		// conflicts. Recovery always reads the adopted Pod's PVCs afresh.
		pvc := home
		if pvc == nil || pvc.Name != pvcName {
			pvc = new(corev1.PersistentVolumeClaim)

			err := r.APIReader.Get(ctx, types.NamespacedName{Namespace: workspace.Namespace, Name: pvcName}, pvc)
			if err != nil {
				return false, fmt.Errorf("get warm PVC %s during claim: %w", pvcName, err)
			}
		}

		if !metav1.IsControlledBy(pvc, workspace) {
			pvc.OwnerReferences = nil

			err := controllerutil.SetControllerReference(workspace, pvc, r.Scheme)
			if err != nil {
				return false, fmt.Errorf("set Workspace owner on warm PVC %s: %w", pvcName, err)
			}

			if pvc.Labels == nil {
				pvc.Labels = map[string]string{}
			}

			pvc.Labels[workspaceManagedByLabel] = workspace.Name
			pvc.Labels[warmPoolStateLabel] = warmPoolStateClaimed
			if pvcName == dockerPVCName {
				pvc.Labels[workspaceVolumeRoleLabel] = workspaceVolumeRoleEphemeralDocker
			}

			err = r.Update(ctx, pvc)
			if err != nil {
				return false, fmt.Errorf("transfer ownership of warm PVC %s: %w", pvcName, err)
			}
		}
	}

	current := new(workspacesv1alpha1.Workspace)

	err := r.Get(ctx, client.ObjectKeyFromObject(workspace), current)
	if err != nil {
		return false, fmt.Errorf("re-fetch Workspace after warm Pod claim: %w", err)
	}

	current.Status.RuntimePodName = candidate.Name
	current.Status.HomeVolumeClaimName = homePVCName

	if current.Status.RuntimeImage == "" && len(candidate.Spec.Containers) > 0 {
		current.Status.RuntimeImage = candidate.Spec.Containers[0].Image
	}

	err = r.Status().Update(ctx, current)
	if err != nil {
		return false, fmt.Errorf("record claimed warm Pod on Workspace status: %w", err)
	}

	logf.FromContext(ctx).Info("Claimed warm pool Pod for Workspace",
		"workspace", workspace.Name,
		"pool", candidate.Labels[warmPoolNameLabel],
		"pod", candidate.Name,
		"homePVC", homePVCName)

	return true, nil
}
