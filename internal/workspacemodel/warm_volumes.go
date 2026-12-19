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

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
)

// FindWarmVolumes checks a candidate against its live pool-owned volumes.
// A nil Home means the candidate no longer matches. The pool template may
// have changed or left class selection to Kubernetes.
func FindWarmVolumes(ctx context.Context, reader client.Reader, pod *corev1.Pod, poolName string, mode corev1.PersistentVolumeMode, class string) (*corev1.PersistentVolumeClaim, types.UID, error) {
	owner := metav1.GetControllerOf(pod)
	if owner == nil || owner.Kind != "WorkspaceWarmPool" || owner.Name != poolName {
		return nil, "", nil
	}
	var home *corev1.PersistentVolumeClaim
	var dockerUID types.UID
	for _, name := range []string{workspaceobj.PodHomeClaimName(pod), workspaceobj.PodDockerClaimName(pod)} {
		if name == "" {
			continue
		}
		pvc := new(corev1.PersistentVolumeClaim)
		err := reader.Get(ctx, client.ObjectKey{Namespace: pod.Namespace, Name: name}, pvc)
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
		if name == workspaceobj.PodHomeClaimName(pod) {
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

// CheckWarmVolumeOwner also verifies the live pool for legacy adoptions
// that predate the per-PVC identity checkpoint.
func CheckWarmVolumeOwner(ctx context.Context, reader client.Reader, pvc *corev1.PersistentVolumeClaim, poolName string, recorded bool) error {
	owner := metav1.GetControllerOf(pvc)
	if owner == nil || owner.Kind != "WorkspaceWarmPool" || owner.Name != poolName {
		return fmt.Errorf("adopted PVC %s changed owner", pvc.Name)
	}
	if recorded {
		return nil
	}
	pool := new(workspacesv1alpha1.WorkspaceWarmPool)
	if err := reader.Get(ctx, client.ObjectKey{Namespace: pvc.Namespace, Name: owner.Name}, pool); err != nil {
		return fmt.Errorf("verify pool for adopted PVC %s: %w", pvc.Name, err)
	}
	if owner.UID != pool.UID {
		return fmt.Errorf("pool for adopted PVC %s changed identity", pvc.Name)
	}
	return nil
}
