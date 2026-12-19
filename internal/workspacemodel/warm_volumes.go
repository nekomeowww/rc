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

package workspacemodel

import (
	"context"
	"fmt"
	"strings"

	"github.com/samber/lo"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
)

// ListMatchingPods filters live idle Pods by readiness and runtime compatibility.
// Check the volume identities only when the controller attempts each candidate.
func (s *WarmPoolStore) ListMatchingPods(ctx context.Context, workspace *workspacesv1alpha1.Workspace, poolName, templateKey string, inputs *workspaceobj.RuntimePlan) ([]corev1.Pod, error) {
	runtimeHash, err := inputs.ManagerConfig.WarmRuntimeHash(inputs.RuntimeDef)
	if err != nil {
		return nil, err
	}

	pods, err := s.ListManyAvailableByName(ctx, workspace.Namespace, poolName)
	if err != nil {
		return nil, fmt.Errorf("list warm pool Pods for claim: %w", err)
	}

	desired := workspaceobj.ResolveResources(workspace.Spec, inputs.GPUResources)

	return lo.Filter(pods, func(pod corev1.Pod, _ int) bool {
		if !pod.DeletionTimestamp.IsZero() || !conditions.IsPodReady(&pod) || workspaceobj.PodHomeClaimName(&pod) == "" {
			return false
		}
		// The versioned prefix must match even when the pool has not yet
		// recycled stale Pods after a policy change.
		template, ok := strings.CutPrefix(pod.Annotations[templateKey], runtimeHash+":")

		return ok && len(template) == workspaceobj.WarmTemplateDigestLength && workspaceobj.WarmPodMatchesWorkspace(&pod, inputs, desired)
	}), nil
}

// FindWarmVolumes checks a candidate against its live pool-owned volumes.
// A nil Home means the candidate no longer matches. The pool template may
// have changed or left class selection to Kubernetes.
func (s *WarmPoolStore) FindWarmVolumes(ctx context.Context, pod *corev1.Pod, poolName string, inputs *workspaceobj.RuntimePlan) (*corev1.PersistentVolumeClaim, types.UID, error) {
	owner := metav1.GetControllerOf(pod)
	if owner == nil || owner.Kind != "WorkspaceWarmPool" || owner.Name != poolName {
		return nil, "", nil
	}

	var (
		home      *corev1.PersistentVolumeClaim
		dockerUID types.UID
	)

	homeName := workspaceobj.PodHomeClaimName(pod)
	class := inputs.Storage.StorageClassName

	mode := inputs.RuntimeDef.HomeVolume.Effective
	for _, name := range []string{homeName, workspaceobj.PodDockerClaimName(pod)} {
		if name == "" {
			continue
		}

		pvc := new(corev1.PersistentVolumeClaim)
		err := s.kube.GetLive(ctx, client.ObjectKey{Namespace: pod.Namespace, Name: name}, pvc)
		if apierrors.IsNotFound(err) {
			return nil, "", nil
		}
		if err != nil {
			return nil, "", fmt.Errorf("check warm PVC %s: %w", name, err)
		}

		holder := metav1.GetControllerOf(pvc)
		if holder == nil || holder.UID != owner.UID || !pvc.DeletionTimestamp.IsZero() || pvc.Status.Phase == corev1.ClaimLost {
			return nil, "", nil
		}
		if name == homeName {
			if ptr.Deref(pvc.Spec.VolumeMode, corev1.PersistentVolumeFilesystem) != mode || (class != "" && ptr.Deref(pvc.Spec.StorageClassName, "") != class) {
				return nil, "", nil
			}

			home = pvc
		} else {
			dockerUID = pvc.UID
		}
	}

	return home, dockerUID, nil
}

// WarmVolumeRef pairs a Pod volume with its identity checkpoint. Observed
// retains the Home's resource version from selection for the ownership update.
type WarmVolumeRef struct {
	Name          string
	UIDAnnotation string
	Observed      *corev1.PersistentVolumeClaim
}

// GetAdoptedVolume returns a claim only if the adopted Pod still refers to
// the observed identity and the Workspace or its source pool controls it.
func (s *WarmPoolStore) GetAdoptedVolume(ctx context.Context, workspace *workspacesv1alpha1.Workspace, pod *corev1.Pod, ref WarmVolumeRef) (*corev1.PersistentVolumeClaim, error) {
	pvc := ref.Observed
	if pvc == nil || pvc.Name != ref.Name {
		pvc = new(corev1.PersistentVolumeClaim)
		err := s.kube.GetLive(ctx, client.ObjectKey{Namespace: workspace.Namespace, Name: ref.Name}, pvc)
		if err != nil {
			return nil, fmt.Errorf("get warm PVC %s during claim: %w", ref.Name, err)
		}
	}

	expected, recorded := pod.Annotations[ref.UIDAnnotation]
	if (recorded && expected != string(pvc.UID)) || !pvc.DeletionTimestamp.IsZero() || pvc.Status.Phase == corev1.ClaimLost {
		return nil, fmt.Errorf("adopted PVC %s changed identity or became unavailable", ref.Name)
	}
	if metav1.IsControlledBy(pvc, workspace) {
		return pvc, nil
	}

	owner := metav1.GetControllerOf(pvc)
	if owner == nil || owner.Kind != "WorkspaceWarmPool" || owner.Name != pod.Labels[WarmPoolNameLabel] {
		return nil, fmt.Errorf("adopted PVC %s changed owner", pvc.Name)
	}
	if recorded {
		return pvc, nil
	}

	// Legacy adoptions predate the per-PVC identity checkpoint. Confirm
	// the referenced pool still has its original identity before transfer.
	pool := new(workspacesv1alpha1.WorkspaceWarmPool)
	err := s.kube.GetLive(ctx, client.ObjectKey{Namespace: pvc.Namespace, Name: owner.Name}, pool)
	if err != nil {
		return nil, fmt.Errorf("verify pool for adopted PVC %s: %w", pvc.Name, err)
	}
	if owner.UID != pool.UID {
		return nil, fmt.Errorf("pool for adopted PVC %s changed identity", pvc.Name)
	}

	return pvc, nil
}

// FindAdoptedDockerClaim looks for a live, owned warm PVC by label or legacy Pod name.
// Discovery is best effort. A miss falls back to the ordinary ephemeral PVC.
func (s *WarmPoolStore) FindAdoptedDockerClaim(ctx context.Context, workspace *workspacesv1alpha1.Workspace) *corev1.PersistentVolumeClaim {
	claims := new(corev1.PersistentVolumeClaimList)

	err := s.kube.LiveReader().List(ctx, claims, client.InNamespace(workspace.Namespace), client.MatchingLabels{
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

			return claim
		}
	}

	if workspace.Status.RuntimePodName == "" || workspace.Status.RuntimePodName == workspace.Name {
		return nil
	}

	claimName := workspace.Status.RuntimePodName + "-docker"
	claim := new(corev1.PersistentVolumeClaim)

	err = s.kube.LiveReader().Get(ctx, types.NamespacedName{Namespace: workspace.Namespace, Name: claimName}, claim)
	if err != nil || !claim.DeletionTimestamp.IsZero() || !metav1.IsControlledBy(claim, workspace) {
		return nil
	}

	return claim
}
