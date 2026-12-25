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
	"errors"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/warmpods"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
)

// warmPoolKind is the Kind of the warm pool that controls unclaimed warm PVCs.
const warmPoolKind = "WorkspaceWarmPool"

// WarmClaim names the warm pool Pod and Home PVC a Workspace adopted.
type WarmClaim struct {
	PodName       string
	HomeClaimName string
}

// WarmPoolAccess is the Kubernetes access a warm pool claim needs. Reads
// must show the claimer's own adoptions before the informer cache does, so a
// claim never adopts a second Pod while the cache lags; the Workspace
// controller's reconcilex.Pass does.
type WarmPoolAccess interface {
	// ListPods lists Pods, including the Pods this claimer adopted.
	ListPods(opts ...client.ListOption) ([]corev1.Pod, error)
	// GetClaimLive reads a PVC from the API server, or returns nil when it
	// does not exist.
	GetClaimLive(key client.ObjectKey) (*corev1.PersistentVolumeClaim, error)
	// AdoptPod makes the Workspace the controller of pod with one update
	// locked on its resourceVersion, after mutate.
	AdoptPod(pod *corev1.Pod, mutate func(*corev1.Pod)) error
	// AdoptClaim makes the Workspace the controller of claim like AdoptPod.
	AdoptClaim(claim *corev1.PersistentVolumeClaim, mutate func(*corev1.PersistentVolumeClaim)) error
}

// TryClaimWarmPoolPod adopts a Ready, compatible Pod (and its Home and
// optional Docker PVCs) from ws.Raw.Spec.WarmPoolRef and returns what it
// adopted, or nil when no Pod was claimed. Call it only while the Workspace
// has no runtime Pod and no Home PVC.
//
// It needs no status write before the adoption: an adopted Pod carries the
// Workspace as its controller and the claimed state label, so a pass that
// crashed after adopting the Pod but before adopting its PVCs finds the Pod
// again and finishes.
func (ws *Workspace) TryClaimWarmPoolPod(ctx context.Context, access WarmPoolAccess) (*WarmClaim, error) {
	raw, resolved := ws.Raw, ws.Plan
	mgrCfg := resolved.ManagerConfig

	poolName := workspaceobj.WorkspaceWarmPoolName(raw, mgrCfg.DefaultWarmPool())
	if !workspaceobj.WorkspaceEligibleForWarmPool(raw, resolved, poolName) {
		return nil, nil
	}

	// Idempotency: finish binding an already-adopted warm Pod rather than
	// claiming a second one. access lists the Pods this controller adopted
	// even before the cache shows them.
	claimed, err := access.ListPods(warmpods.ClaimedBy(raw)...)
	if err != nil {
		return nil, fmt.Errorf("list claimed warm Pods for Workspace %s: %w", raw.Name, err)
	}

	for index := range claimed {
		if claimed[index].DeletionTimestamp.IsZero() && metav1.IsControlledBy(&claimed[index], raw) {
			return ws.finalizeWarmPodClaim(ctx, access, &claimed[index], nil)
		}
	}

	if resolved.RuntimeDef == nil {
		return nil, nil
	}

	runtimeHash, err := mgrCfg.WarmRuntimeHash(resolved.RuntimeDef)
	if err != nil {
		return nil, err
	}

	desiredResources := workspaceobj.ResolveResources(raw.Spec, resolved.GPUResources)

	// A Pod the cache still shows as available may already be claimed;
	// adopting it then fails its compare-and-swap.
	candidates, err := access.ListPods(warmpods.AvailableIn(raw.Namespace, poolName)...)
	if err != nil {
		return nil, fmt.Errorf("list warm pool Pods for claim: %w", err)
	}

	for index := range candidates {
		candidate := candidates[index]
		if !candidate.DeletionTimestamp.IsZero() || !conditions.IsPodReady(&candidate) {
			continue
		}

		// The versioned prefix must match even when the pool has not yet
		// recycled stale Pods after a policy change.
		template, ok := strings.CutPrefix(candidate.Annotations[workspaceobj.WarmPoolTemplateHashAnnotation], runtimeHash+":")
		if !ok || len(template) != workspaceobj.WarmTemplateDigestLength {
			continue
		}
		if !workspaceobj.WarmPodMatchesWorkspace(&candidate, resolved, desiredResources) || workspaceobj.PodHomeClaimName(&candidate) == "" {
			continue
		}

		home, err := ws.findMatchingWarmHome(access, &candidate)
		if err != nil {
			return nil, err
		}
		if home == nil {
			continue
		}

		err = access.AdoptPod(&candidate, func(pod *corev1.Pod) {
			if pod.Labels == nil {
				pod.Labels = make(map[string]string)
			}
			if pod.Annotations == nil {
				pod.Annotations = make(map[string]string)
			}

			pod.Labels[archiveobj.WorkspaceManagedByLabel] = raw.Name
			pod.Labels[workspaceobj.WarmPoolStateLabel] = warmpods.StateClaimed
			// The claimed Pod adopts this Workspace's plan fingerprint on
			// its first pass (AdoptPlanFingerprint).
			delete(pod.Annotations, workspaceobj.WorkspacePlanFingerprintAnnotation)
		})
		if err != nil {
			if apierrors.IsConflict(err) || apierrors.IsNotFound(err) {
				continue
			}

			return nil, fmt.Errorf("adopt warm Pod %s: %w", candidate.Name, err)
		}

		return ws.finalizeWarmPodClaim(ctx, access, &candidate, home)
	}

	return nil, nil
}

// findMatchingWarmHome checks the provisioned Home PVC before transferring Pod ownership.
func (ws *Workspace) findMatchingWarmHome(access WarmPoolAccess, pod *corev1.Pod) (*corev1.PersistentVolumeClaim, error) {
	key := client.ObjectKey{Namespace: pod.Namespace, Name: workspaceobj.PodHomeClaimName(pod)}

	// NOTICE: uncached read right before the irreversible Pod adoption; the
	// Home must still belong to the Pod's pool when the Workspace takes both.
	home, err := access.GetClaimLive(key)
	if err != nil {
		return nil, fmt.Errorf("check storage class of warm Home PVC %s: %w", key.Name, err)
	}

	if home == nil {
		return nil, nil
	}

	owner := metav1.GetControllerOf(pod)
	homeOwner := metav1.GetControllerOf(home)
	if owner == nil || homeOwner == nil || homeOwner.UID != owner.UID || !home.DeletionTimestamp.IsZero() || home.Status.Phase == corev1.ClaimLost {
		return nil, nil
	}
	if ptr.Deref(home.Spec.VolumeMode, corev1.PersistentVolumeFilesystem) != ws.Plan.RuntimeDef.HomeVolume.Effective {
		return nil, nil
	}
	if want := ws.Plan.Storage.StorageClassName; want != "" && ptr.Deref(home.Spec.StorageClassName, "") != want {
		return nil, nil
	}

	return home, nil
}

func (ws *Workspace) finalizeWarmPodClaim(
	ctx context.Context,
	access WarmPoolAccess,
	candidate *corev1.Pod,
	home *corev1.PersistentVolumeClaim,
) (*WarmClaim, error) {
	raw := ws.Raw

	homePVCName := workspaceobj.PodHomeClaimName(candidate)
	if homePVCName == "" {
		return nil, errors.New("adopted warm Pod " + candidate.Name + " has no home PVC")
	}

	dockerPVCName := workspaceobj.PodDockerClaimName(candidate)
	for _, pvcName := range []string{homePVCName, dockerPVCName} {
		if pvcName == "" {
			continue
		}

		// Keep the checked Home's resource version so a concurrent write conflicts.
		pvc := home
		if pvc == nil || pvc.Name != pvcName {
			var err error

			// NOTICE: uncached read right before the irreversible PVC adoption.
			pvc, err = access.GetClaimLive(types.NamespacedName{Namespace: raw.Namespace, Name: pvcName})
			if err != nil {
				return nil, fmt.Errorf("get warm PVC %s during claim: %w", pvcName, err)
			}

			if pvc == nil {
				return nil, fmt.Errorf("warm PVC %s of adopted Pod %s does not exist", pvcName, candidate.Name)
			}
		}

		if !metav1.IsControlledBy(pvc, raw) {
			// NOTICE: adoption replaces the owner references, so a PVC that
			// another workload controls would be garbage-collected with the
			// Workspace. Only the Pod's own pool may hand a PVC over.
			if !warmPoolControls(pvc, candidate.Labels[workspaceobj.WarmPoolNameLabel]) {
				return nil, fmt.Errorf("warm PVC %s of adopted Pod %s is not controlled by its warm pool", pvcName, candidate.Name)
			}

			err := access.AdoptClaim(pvc, func(claim *corev1.PersistentVolumeClaim) {
				if claim.Labels == nil {
					claim.Labels = make(map[string]string)
				}

				claim.Labels[archiveobj.WorkspaceManagedByLabel] = raw.Name
				claim.Labels[workspaceobj.WarmPoolStateLabel] = warmpods.StateClaimed
				if pvcName == dockerPVCName {
					claim.Labels[workspaceobj.WorkspaceVolumeRoleLabel] = workspaceobj.WorkspaceVolumeRoleEphemeralDocker
				}
			})
			if err != nil {
				return nil, fmt.Errorf("transfer ownership of warm PVC %s: %w", pvcName, err)
			}
		}
	}

	logf.FromContext(ctx).Info(
		"Claimed warm pool Pod for Workspace",
		"workspace", raw.Name,
		"pool", candidate.Labels[workspaceobj.WarmPoolNameLabel],
		"pod", candidate.Name,
		"homePVC", homePVCName,
	)

	return &WarmClaim{PodName: candidate.Name, HomeClaimName: homePVCName}, nil
}

// warmPoolControls reports whether the WorkspaceWarmPool named poolName is the
// controller of claim.
func warmPoolControls(claim *corev1.PersistentVolumeClaim, poolName string) bool {
	owner := metav1.GetControllerOf(claim)
	if owner == nil || poolName == "" || owner.Kind != warmPoolKind || owner.Name != poolName {
		return false
	}

	gv, err := schema.ParseGroupVersion(owner.APIVersion)

	return err == nil && gv.Group == workspacesv1alpha1.GroupVersion.Group
}
