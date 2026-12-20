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
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/nekomeowww/rc/internal/models/warmpods"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// TryClaimWarmPoolPod atomically adopts a Ready, compatible Pod (and its Home
// and optional Docker PVCs) from ws.Raw.Spec.WarmPoolRef. It is idempotent
// across partial failures (such as Pod adoption succeeding before status checkpoint).
func (ws *Workspace) TryClaimWarmPoolPod(
	session reconcilex.Session,
	commitClaimedStatus func(podName, homeClaimName string, observedGeneration int64) error,
) (bool, error) {
	raw, resolved := ws.Raw, ws.Plan
	mgrCfg := resolved.ManagerConfig

	poolName := workspaceobj.WorkspaceWarmPoolName(raw, mgrCfg.DefaultWarmPool())
	if !workspaceobj.WorkspaceEligibleForWarmPool(raw, resolved, poolName) {
		return false, nil
	}

	// Idempotency: finish binding an already-adopted warm Pod rather than claiming a second one.
	existing, err := warmpods.FindOneClaimedLiveOf(session, raw)
	if err != nil {
		return false, err
	}
	if existing != nil {
		return ws.finalizeWarmPodClaim(session, existing, nil, commitClaimedStatus)
	}
	if resolved.RuntimeDef == nil {
		return false, nil
	}

	runtimeHash, err := mgrCfg.WarmRuntimeHash(resolved.RuntimeDef)
	if err != nil {
		return false, err
	}

	desiredResources := workspaceobj.ResolveResources(raw.Spec, resolved.GPUResources)

	candidates, err := warmpods.FindManyAvailableLiveByName(session, raw.Namespace, poolName)
	if err != nil {
		return false, fmt.Errorf("list warm pool Pods for claim: %w", err)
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

		home, err := ws.findMatchingWarmHome(session, &candidate)
		if err != nil {
			return false, err
		}
		if home == nil {
			continue
		}

		err = session.Kube().AdoptInto(session, raw, &candidate, func(pod *corev1.Pod) error {
			if pod.Labels == nil {
				pod.Labels = map[string]string{}
			}
			if pod.Annotations == nil {
				pod.Annotations = map[string]string{}
			}

			pod.Labels[workspaceobj.WorkspaceManagedByLabel] = raw.Name
			pod.Labels[workspaceobj.WarmPoolStateLabel] = warmpods.StateClaimed
			pod.Annotations[WarmPoolAdoptedTopologyPendingAnnotation] = WarmPoolTopologyPendingValue

			return nil
		})
		if err != nil {
			if apierrors.IsConflict(err) || apierrors.IsNotFound(err) {
				continue
			}

			return false, fmt.Errorf("adopt warm Pod %s: %w", candidate.Name, err)
		}

		return ws.finalizeWarmPodClaim(session, &candidate, home, commitClaimedStatus)
	}

	return false, nil
}

// findMatchingWarmHome checks the provisioned Home PVC before transferring Pod ownership.
func (ws *Workspace) findMatchingWarmHome(session reconcilex.Session, pod *corev1.Pod) (*corev1.PersistentVolumeClaim, error) {
	key := client.ObjectKey{Namespace: pod.Namespace, Name: workspaceobj.PodHomeClaimName(pod)}

	home, err := session.Kube().GetOne[*corev1.PersistentVolumeClaim](session, key)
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
	if ptr.Deref(home.Spec.VolumeMode, corev1.PersistentVolumeFilesystem) != ws.Plan.RuntimeDef.HomeVolume.Effective {
		return nil, nil
	}
	if want := ws.Plan.Storage.StorageClassName; want != "" && ptr.Deref(home.Spec.StorageClassName, "") != want {
		return nil, nil
	}

	return home, nil
}

func (ws *Workspace) finalizeWarmPodClaim(
	session reconcilex.Session,
	candidate *corev1.Pod,
	home *corev1.PersistentVolumeClaim,
	commitClaimedStatus func(podName, homeClaimName string, observedGeneration int64) error,
) (bool, error) {
	raw := ws.Raw

	homePVCName := workspaceobj.PodHomeClaimName(candidate)
	if homePVCName == "" {
		return false, fmt.Errorf("adopted warm Pod %s has no home PVC", candidate.Name)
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

			pvc, err = session.Kube().GetOne[*corev1.PersistentVolumeClaim](session, types.NamespacedName{Namespace: raw.Namespace, Name: pvcName})
			if err != nil {
				return false, fmt.Errorf("get warm PVC %s during claim: %w", pvcName, err)
			}
		}

		if !metav1.IsControlledBy(pvc, raw) {
			err := session.Kube().AdoptInto(session, raw, pvc, func(claim *corev1.PersistentVolumeClaim) error {
				if claim.Labels == nil {
					claim.Labels = map[string]string{}
				}

				claim.Labels[workspaceobj.WorkspaceManagedByLabel] = raw.Name
				claim.Labels[workspaceobj.WarmPoolStateLabel] = warmpods.StateClaimed
				if pvcName == dockerPVCName {
					claim.Labels[workspaceobj.WorkspaceVolumeRoleLabel] = workspaceobj.WorkspaceVolumeRoleEphemeralDocker
				}

				return nil
			})
			if err != nil {
				return false, fmt.Errorf("transfer ownership of warm PVC %s: %w", pvcName, err)
			}
		}
	}

	if commitClaimedStatus != nil {
		err := commitClaimedStatus(candidate.Name, homePVCName, raw.Generation)
		if err != nil {
			return false, fmt.Errorf("record claimed warm Pod on Workspace status: %w", err)
		}
	}

	logf.FromContext(session).Info(
		"Claimed warm pool Pod for Workspace",
		"workspace", raw.Name,
		"pool", candidate.Labels[workspaceobj.WarmPoolNameLabel],
		"pod", candidate.Name,
		"homePVC", homePVCName,
	)

	return true, nil
}
