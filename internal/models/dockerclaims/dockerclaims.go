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

// Package dockerclaims provides stateless Kubernetes data access, pure getters,
// and PVC builders for Workspace persistent and ephemeral /var/lib/docker PVCs.
package dockerclaims

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

// PersistentName returns the persistent Docker PVC name for ws, preserving any
// previously recorded Status.DockerVolumeClaimName.
func PersistentName(ws *workspacesv1alpha1.Workspace) string {
	if ws.Status.DockerVolumeClaimName != "" {
		return ws.Status.DockerVolumeClaimName
	}

	return ws.Name + "-docker"
}

// EphemeralName returns the pre-created ephemeral Docker PVC name for a
// Workspace.
func EphemeralName(workspaceName string) string {
	return workspaceName + "-docker-ephemeral"
}

// FindOneLive reads a Docker PVC directly from the live APIReader. It returns
// (nil, nil) when the claim does not exist.
func FindOneLive(ctx context.Context, live client.Reader, namespace, name string) (*corev1.PersistentVolumeClaim, error) {
	claim := new(corev1.PersistentVolumeClaim)
	err := live.Get(ctx, client.ObjectKey{
		Namespace: namespace,
		Name:      name,
	}, claim)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("get Docker PersistentVolumeClaim %s: %w", name, err)
	}

	return claim, nil
}

// FindAdoptedWarmLiveOf locates a non-terminating ephemeral Docker PVC adopted
// from a WarmPool Pod (either via label or the legacy "<runtimePodName>-docker"
// naming convention) through the live APIReader. It returns (nil, nil) when
// none exists.
func FindAdoptedWarmLiveOf(ctx context.Context, live client.Reader, ws *workspacesv1alpha1.Workspace) (*corev1.PersistentVolumeClaim, error) {
	return findAdoptedWarm(ctx, live, ws)
}

// FindAdoptedWarmOf is FindAdoptedWarmLiveOf reading the informer cache.
func FindAdoptedWarmOf(ctx context.Context, kube client.Client, ws *workspacesv1alpha1.Workspace) (*corev1.PersistentVolumeClaim, error) {
	return findAdoptedWarm(ctx, kube, ws)
}

func findAdoptedWarm(ctx context.Context, reader client.Reader, ws *workspacesv1alpha1.Workspace) (*corev1.PersistentVolumeClaim, error) {
	claims := new(corev1.PersistentVolumeClaimList)

	err := reader.List(ctx, claims, client.InNamespace(ws.Namespace), client.MatchingLabels{
		workspacesv1alpha1.WorkspaceManagedByLabel:  ws.Name,
		workspacesv1alpha1.WorkspaceVolumeRoleLabel: workspacesv1alpha1.WorkspaceVolumeRoleEphemeralDocker,
	})
	if err == nil {
		ephemeralName := EphemeralName(ws.Name)
		for i := range claims.Items {
			claim := &claims.Items[i]
			if claim.Name == ephemeralName || IsTerminating(claim) || !IsOwnedBy(claim, ws) {
				continue
			}

			return claim, nil
		}
	}

	if ws.Status.PodName == "" || ws.Status.PodName == ws.Name {
		return nil, nil
	}

	claim := new(corev1.PersistentVolumeClaim)

	err = reader.Get(ctx, client.ObjectKey{Namespace: ws.Namespace, Name: ws.Status.PodName + "-docker"}, claim)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("get adopted warm Docker PVC %s-docker: %w", ws.Status.PodName, err)
	}

	if IsTerminating(claim) || !IsOwnedBy(claim, ws) {
		return nil, nil
	}

	return claim, nil
}

// Create sets ws as the controller owner of claim and creates it.
func Create(ctx context.Context, kube client.Client, ws *workspacesv1alpha1.Workspace, claim *corev1.PersistentVolumeClaim) error {
	err := controllerutil.SetControllerReference(ws, claim, kube.Scheme())
	if err != nil {
		return fmt.Errorf("set Workspace owner on Docker PVC %s: %w", claim.Name, err)
	}

	err = kube.Create(ctx, claim)
	if err != nil {
		return fmt.Errorf("create Workspace Docker PVC %s: %w", claim.Name, err)
	}

	return nil
}

// DeleteEphemeralOf deletes all Workspace-owned ephemeral Docker PVCs (both
// labeled claims and legacy adopted warm-pod claims). It reads the PVC cache:
// a claim the cache has not seen yet is deleted by the pass its arrival
// triggers. NotFound errors are ignored.
//
// REVIEW: the deletes have no UID precondition, so a claim replaced under the
// same name between the cache read and the delete is deleted in its place.
// Only the Workspace controller creates these claims, while the Workspace
// runs, and every caller wants none left, so the risk is low today. Pass the
// UID of the cached claim as a precondition before a caller needs to keep a
// replacement.
func DeleteEphemeralOf(ctx context.Context, kube client.Client, ws *workspacesv1alpha1.Workspace) error {
	claims := new(corev1.PersistentVolumeClaimList)

	err := kube.List(ctx, claims, client.InNamespace(ws.Namespace), client.MatchingLabels{
		workspacesv1alpha1.WorkspaceManagedByLabel:  ws.Name,
		workspacesv1alpha1.WorkspaceVolumeRoleLabel: workspacesv1alpha1.WorkspaceVolumeRoleEphemeralDocker,
	})
	if err != nil {
		return fmt.Errorf("list ephemeral Docker PVCs: %w", err)
	}

	candidates := make(map[string]*corev1.PersistentVolumeClaim, len(claims.Items))
	for i := range claims.Items {
		candidates[claims.Items[i].Name] = &claims.Items[i]
	}

	legacyNames := []string{EphemeralName(ws.Name)}
	if ws.Status.PodName != "" && ws.Status.PodName != ws.Name {
		legacyNames = append(legacyNames, ws.Status.PodName+"-docker")
	}

	for _, claimName := range legacyNames {
		if _, listed := candidates[claimName]; listed {
			continue
		}

		claim := new(corev1.PersistentVolumeClaim)

		err = kube.Get(ctx, client.ObjectKey{Namespace: ws.Namespace, Name: claimName}, claim)
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("get ephemeral Docker PVC %s: %w", claimName, err)
		}

		candidates[claimName] = claim
	}

	for name, claim := range candidates {
		if !IsOwnedBy(claim, ws) || IsTerminating(claim) {
			continue
		}

		err = kube.Delete(ctx, claim)
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete ephemeral Docker PVC %s: %w", name, err)
		}
	}

	return nil
}

// NewPersistent builds a persistent /var/lib/docker PVC for ws.
func NewPersistent(
	ws *workspacesv1alpha1.Workspace,
	name string,
	spec workspacesv1alpha1.PersistentStorageSpec,
) *corev1.PersistentVolumeClaim {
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

	return &corev1.PersistentVolumeClaim{
		Name:      name,
		Namespace: ws.Namespace,
		Labels: map[string]string{
			workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name,
		},
		Spec: pvcSpec,
	}
}

// NewEphemeral builds a pre-created ephemeral /var/lib/docker PVC for ws.
func NewEphemeral(
	ws *workspacesv1alpha1.Workspace,
	storageClass string,
	size resource.Quantity,
	blockVolume bool,
) *corev1.PersistentVolumeClaim {
	sc := storageClass
	pvcSpec := corev1.PersistentVolumeClaimSpec{
		AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
		StorageClassName: &sc,
		Resources: corev1.VolumeResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceStorage: size.DeepCopy(),
			},
		},
	}

	if blockVolume {
		blockMode := corev1.PersistentVolumeBlock
		pvcSpec.VolumeMode = &blockMode
	}

	return &corev1.PersistentVolumeClaim{
		Name:      EphemeralName(ws.Name),
		Namespace: ws.Namespace,
		Labels: map[string]string{
			workspacesv1alpha1.WorkspaceManagedByLabel:  ws.Name,
			workspacesv1alpha1.WorkspaceVolumeRoleLabel: workspacesv1alpha1.WorkspaceVolumeRoleEphemeralDocker,
		},
		Spec: pvcSpec,
	}
}

// IsOwnedBy reports whether claim is controlled by ws.
func IsOwnedBy(claim *corev1.PersistentVolumeClaim, ws *workspacesv1alpha1.Workspace) bool {
	return claim != nil && ws != nil && metav1.IsControlledBy(claim, ws)
}

// IsBound reports whether claim is in the Bound phase.
func IsBound(claim *corev1.PersistentVolumeClaim) bool {
	return claim != nil && claim.Status.Phase == corev1.ClaimBound
}

// IsTerminating reports whether claim has a non-zero DeletionTimestamp.
func IsTerminating(claim *corev1.PersistentVolumeClaim) bool {
	return claim != nil && !claim.DeletionTimestamp.IsZero()
}

// IsBlockVolume reports whether claim explicitly uses Block volumeMode.
func IsBlockVolume(claim *corev1.PersistentVolumeClaim) bool {
	return claim != nil && claim.Spec.VolumeMode != nil && *claim.Spec.VolumeMode == corev1.PersistentVolumeBlock
}
