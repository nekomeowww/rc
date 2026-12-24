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

// Package homeclaims provides stateless Kubernetes data access, pure getters,
// and PVC builders for Workspace home PersistentVolumeClaims.
package homeclaims

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	persistentVolumeClaimKind = "PersistentVolumeClaim"

	// CSI VolumeSnapshot Group/Kind constants (pinned to external-snapshotter v8.2.0):
	// https://github.com/kubernetes-csi/external-snapshotter/blob/v8.2.0/client/apis/volumesnapshot/v1/types.go
	volumeSnapshotAPIGroup = "snapshot.storage.k8s.io"
	volumeSnapshotKind     = "VolumeSnapshot"
)

// Inputs holds the resolved fields required to build a Workspace home PVC.
type Inputs struct {
	Name               string
	Storage            workspacesv1alpha1.PersistentStorageSpec
	Image              string
	Revision           int64
	Environment        string
	SourceClaimName    string
	SourceSnapshotName string
}

// FindOneOf resolves ws's home PVC name and reads the claim from the informer
// cache. Callers must verify a nil result with FindOneLiveOf before creating a
// new home PVC or reporting VolumeClaimLost.
func FindOneOf(ctx context.Context, kube client.Client, ws *workspacesv1alpha1.Workspace) (string, *corev1.PersistentVolumeClaim, error) {
	return volumeclaim.Resolve(
		ctx,
		kube,
		ws,
		volumeclaim.WorkspaceHome,
		0,
		ws.Status.HomeVolumeClaimName,
	)
}

// FindOneLiveOf resolves ws's home PVC name and reads the claim directly from
// the live APIReader so creation-evidence and lost-PVC checks never act on
// stale cache entries. A missing claim returns (resolvedName, nil, nil).
func FindOneLiveOf(ctx context.Context, live client.Reader, ws *workspacesv1alpha1.Workspace) (string, *corev1.PersistentVolumeClaim, error) {
	return volumeclaim.Resolve(
		ctx,
		live,
		ws,
		volumeclaim.WorkspaceHome,
		0,
		ws.Status.HomeVolumeClaimName,
	)
}

// Create sets ws as the controller owner of claim and creates it. The raw
// Create error is returned verbatim so callers can classify API admission
// rejections without wrapping noise.
func Create(ctx context.Context, kube client.Client, ws *workspacesv1alpha1.Workspace, claim *corev1.PersistentVolumeClaim) error {
	err := controllerutil.SetControllerReference(ws, claim, kube.Scheme())
	if err != nil {
		return fmt.Errorf("set Workspace owner on home PersistentVolumeClaim: %w", err)
	}

	err = kube.Create(ctx, claim)
	if err != nil {
		return err //nolint:wrapcheck // Callers classify and report API admission rejections verbatim.
	}

	return nil
}

// DeleteWithUID deletes the home PVC matching namespace, name, and uid so a
// newly created claim occupying the same name is never deleted by mistake.
// NotFound errors are ignored and return (false, nil).
func DeleteWithUID(ctx context.Context, kube client.Client, namespace, name string, uid types.UID) (bool, error) {
	if name == "" {
		return false, nil
	}

	if uid == "" {
		return false, errors.New("delete Workspace home PersistentVolumeClaim " + name + ": missing observed UID")
	}

	claim := &corev1.PersistentVolumeClaim{
		Namespace: namespace,
		Name:      name,
	}

	err := kube.Delete(ctx, claim, client.Preconditions{UID: &uid})
	if apierrors.IsNotFound(err) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("delete Workspace home PersistentVolumeClaim %s: %w", name, err)
	}

	return true, nil
}

// New constructs a Workspace home PersistentVolumeClaim from explicit inputs.
func New(ws *workspacesv1alpha1.Workspace, in Inputs) *corev1.PersistentVolumeClaim {
	volumeMode := in.Storage.VolumeModeOrDefault()

	var storageClass *string
	if in.Storage.StorageClassName != "" {
		sc := in.Storage.StorageClassName
		storageClass = &sc
	}

	annotations := map[string]string{
		workspacesv1alpha1.WorkspaceImageAnnotation:    in.Image,
		workspacesv1alpha1.WorkspaceRevisionAnnotation: strconv.FormatInt(in.Revision, 10),
	}
	if in.Environment != "" {
		annotations[workspacesv1alpha1.WorkspaceEnvironmentAnnotation] = in.Environment
	}

	claim := &corev1.PersistentVolumeClaim{
		Name:        in.Name,
		Namespace:   ws.Namespace,
		Labels:      map[string]string{workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name},
		Annotations: annotations,
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes:      in.Storage.AccessModesOrDefault(),
			StorageClassName: storageClass,
			VolumeMode:       &volumeMode,
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: in.Storage.Size,
				},
			},
		},
	}
	switch {
	case in.SourceSnapshotName != "":
		apiGroup := volumeSnapshotAPIGroup
		claim.Spec.DataSource = &corev1.TypedLocalObjectReference{
			APIGroup: &apiGroup,
			Kind:     volumeSnapshotKind,
			Name:     in.SourceSnapshotName,
		}
	case in.SourceClaimName != "":
		claim.Spec.DataSource = &corev1.TypedLocalObjectReference{
			Kind: persistentVolumeClaimKind,
			Name: in.SourceClaimName,
		}
	}

	return claim
}

// SourceSnapshot returns the VolumeSnapshot name referenced by claim.Spec.DataSource,
// if any.
func SourceSnapshot(claim *corev1.PersistentVolumeClaim) (string, bool) {
	if claim == nil || claim.Spec.DataSource == nil {
		return "", false
	}

	ds := claim.Spec.DataSource
	if ds.Kind != volumeSnapshotKind || ptr.Deref(ds.APIGroup, "") != volumeSnapshotAPIGroup || ds.Name == "" {
		return "", false
	}

	return ds.Name, true
}

// IsBound reports whether claim is in the Bound phase.
func IsBound(claim *corev1.PersistentVolumeClaim) bool {
	return claim != nil && claim.Status.Phase == corev1.ClaimBound
}

// IsBlockVolume reports whether claim uses Block volumeMode.
func IsBlockVolume(claim *corev1.PersistentVolumeClaim) bool {
	return claim != nil && ptr.Deref(claim.Spec.VolumeMode, corev1.PersistentVolumeFilesystem) == corev1.PersistentVolumeBlock
}

// IsReadWriteOncePod reports whether claim requests ReadWriteOncePod access.
func IsReadWriteOncePod(claim *corev1.PersistentVolumeClaim) bool {
	return claim != nil && slices.Contains(claim.Spec.AccessModes, corev1.ReadWriteOncePod)
}

// Image returns the pinned runtime image recorded on claim's annotations.
func Image(claim *corev1.PersistentVolumeClaim) string {
	if claim == nil {
		return ""
	}

	return claim.Annotations[workspacesv1alpha1.WorkspaceImageAnnotation]
}

// Revision parses the source WorkspaceEnvironment revision annotation on claim.
func Revision(claim *corev1.PersistentVolumeClaim) (int64, bool) {
	if claim == nil {
		return 0, false
	}

	raw := claim.Annotations[workspacesv1alpha1.WorkspaceRevisionAnnotation]
	if raw == "" {
		return 0, false
	}

	rev, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, false
	}

	return rev, true
}

// SourceEnvironment returns the source Home WorkspaceEnvironment recorded on
// claim's annotations.
func SourceEnvironment(claim *corev1.PersistentVolumeClaim) string {
	if claim == nil {
		return ""
	}

	return claim.Annotations[workspacesv1alpha1.WorkspaceEnvironmentAnnotation]
}

// RecoverableFromArchive reports whether ws's missing home PVC is backed by a
// durable archive snapshot (S3 or CSI VolumeSnapshot).
func RecoverableFromArchive(ws *workspacesv1alpha1.Workspace) bool {
	if ws == nil || ws.Status.StorageArchive == nil {
		return false
	}

	archive := ws.Status.StorageArchive

	return archive.State == workspacesv1alpha1.WorkspaceStorageArchiveStateArchived ||
		(archive.State == workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring && archive.SnapshotID != "")
}

// NeedsProvisioning reports whether a missing home PVC should be freshly
// provisioned (true for brand-new Workspaces and non-suspended Workspaces
// waking from an archive).
func NeedsProvisioning(ws *workspacesv1alpha1.Workspace) bool {
	if ws == nil {
		return false
	}

	if RecoverableFromArchive(ws) {
		return ws.Spec.DesiredState != workspacesv1alpha1.WorkspaceDesiredStateSuspended
	}

	return ws.Status.HomeVolumeClaimName == ""
}
