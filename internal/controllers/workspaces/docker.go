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

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
)

const (
	reasonDockerVolumeConflict     = "DockerVolumeConflict"
	reasonDockerVolumeProvisioning = "DockerVolumeProvisioning"
)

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
