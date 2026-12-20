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
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/warmpods"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// tryClaimWarmPoolPod atomically adopts a Ready, compatible Pod (and its Home
// and optional Docker PVCs) from workspace.Spec.WarmPoolRef. It is idempotent
// across partial failures (for example, if Pod adoption succeeded but status
// persistence failed on the previous attempt).
func (r *WorkspaceReconciler) tryClaimWarmPoolPod(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
) (bool, error) {
	mgrCfg := resolved.ManagerConfig

	poolName := workspaceobj.WorkspaceWarmPoolName(workspace, mgrCfg.DefaultWarmPool())
	if !workspaceobj.WorkspaceEligibleForWarmPool(workspace, resolved, poolName) {
		return false, nil
	}

	session := reconcilex.NewSession(ctx, r.kube())

	// Idempotency: if a previous attempt already adopted a warm Pod for this
	// Workspace before Status().Update succeeded, finish binding that Pod
	// rather than claiming a second one.
	existing, err := warmpods.FindOneClaimedLiveOf(session, workspace)
	if err != nil {
		return false, err
	}

	if existing != nil {
		return r.finalizeWarmPodClaim(ctx, workspace, existing, nil)
	}

	if resolved.RuntimeDef == nil {
		return false, nil
	}

	runtimeHash, err := mgrCfg.WarmRuntimeHash(resolved.RuntimeDef)
	if err != nil {
		return false, err
	}

	desiredResources := workspaceobj.ResolveResources(workspace.Spec, resolved.GPUResources)

	candidates, err := warmpods.FindManyAvailableLiveByName(session, workspace.Namespace, poolName)
	if err != nil {
		return false, fmt.Errorf("list warm pool Pods for claim: %w", err)
	}

	for i := range candidates {
		candidate := candidates[i]
		if !candidate.DeletionTimestamp.IsZero() || !conditions.IsPodReady(&candidate) {
			continue
		}

		// The versioned prefix must match even when the pool has not yet
		// recycled stale Pods after a policy change.
		template, ok := strings.CutPrefix(candidate.Annotations[warmPoolTemplateHashAnnotation], runtimeHash+":")
		if !ok || len(template) != workspaceobj.WarmTemplateDigestLength {
			continue
		}

		if !workspaceobj.WarmPodMatchesWorkspace(&candidate, resolved, desiredResources) {
			continue
		}

		if workspaceobj.PodHomeClaimName(&candidate) == "" {
			continue
		}

		home, err := r.findMatchingWarmHome(ctx, &candidate, resolved)
		if err != nil {
			return false, err
		}
		if home == nil {
			continue
		}

		candidate.OwnerReferences = nil

		err = controllerutil.SetControllerReference(workspace, &candidate, r.Scheme)
		if err != nil {
			return false, fmt.Errorf("set Workspace owner on warm Pod %s: %w", candidate.Name, err)
		}

		if candidate.Labels == nil {
			candidate.Labels = map[string]string{}
		}

		candidate.Labels[workspaceobj.WorkspaceManagedByLabel] = workspace.Name
		candidate.Labels[workspaceobj.WarmPoolStateLabel] = warmPoolStateClaimed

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
func (r *WorkspaceReconciler) findMatchingWarmHome(ctx context.Context, pod *corev1.Pod, resolved *workspaceobj.ResolvedWorkspace) (*corev1.PersistentVolumeClaim, error) {
	key := client.ObjectKey{Namespace: pod.Namespace, Name: workspaceobj.PodHomeClaimName(pod)}
	home := new(corev1.PersistentVolumeClaim)

	err := r.APIReader.Get(ctx, key, home)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("check storage class of warm Home PVC %s: %w", key.Name, err)
	}

	owner := metav1.GetControllerOf(pod)
	homeOwner := metav1.GetControllerOf(home)
	if owner == nil || homeOwner == nil || homeOwner.UID != owner.UID || !home.DeletionTimestamp.IsZero() || home.Status.Phase == corev1.ClaimLost {
		return nil, nil
	}
	if ptr.Deref(home.Spec.VolumeMode, corev1.PersistentVolumeFilesystem) != resolved.RuntimeDef.HomeVolume.Effective {
		return nil, nil
	}
	if want := resolved.Storage.StorageClassName; want != "" && ptr.Deref(home.Spec.StorageClassName, "") != want {
		return nil, nil
	}

	return home, nil
}

func (r *WorkspaceReconciler) finalizeWarmPodClaim(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	candidate *corev1.Pod,
	home *corev1.PersistentVolumeClaim,
) (bool, error) {
	homePVCName := workspaceobj.PodHomeClaimName(candidate)
	if homePVCName == "" {
		return false, fmt.Errorf("adopted warm Pod %s has no home PVC", candidate.Name)
	}

	dockerPVCName := workspaceobj.PodDockerClaimName(candidate)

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

			pvc.Labels[workspaceobj.WorkspaceManagedByLabel] = workspace.Name
			pvc.Labels[workspaceobj.WarmPoolStateLabel] = warmPoolStateClaimed
			if pvcName == dockerPVCName {
				pvc.Labels[workspaceobj.WorkspaceVolumeRoleLabel] = workspaceobj.WorkspaceVolumeRoleEphemeralDocker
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
		"pool", candidate.Labels[workspaceobj.WarmPoolNameLabel],
		"pod", candidate.Name,
		"homePVC", homePVCName)

	return true, nil
}
