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

// Package environmentclaims provides stateless Kubernetes data access, pure
// validation/getters, and PVC builders for WorkspaceEnvironment-owned claims
// (current, draft, build) and Workspace-owned Prefix environment claims.
package environmentclaims

import (
	"fmt"
	"maps"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	persistentVolumeClaimKind = "PersistentVolumeClaim"
	reasonEnvironmentNotReady = "EnvironmentNotReady"
)

// Inputs holds the resolved fields required to build a WorkspaceEnvironment-owned
// PVC (current, draft, or build).
type Inputs struct {
	Name             string
	SourceClaimName  string
	VolumeMode       corev1.PersistentVolumeMode
	StorageClassName string
	Annotations      map[string]string
}

// PrefixInputs holds the resolved fields required to build a Workspace-owned
// Prefix environment PVC (cloned or replayed).
type PrefixInputs struct {
	Name            string
	Revision        int64
	Materialization workspacesv1alpha1.EnvironmentMaterialization
	SourceClaimName string
	Storage         workspacesv1alpha1.PersistentStorageSpec
}

// FindOneLive reads a PVC by namespace and name directly from the live
// APIReader. It returns (nil, nil) when name is empty or the claim does not
// exist.
func FindOneLive(s reconcilex.Session, namespace, name string) (*corev1.PersistentVolumeClaim, error) {
	if name == "" {
		return nil, nil
	}

	claim, err := s.Kube().GetOne[*corev1.PersistentVolumeClaim](s, client.ObjectKey{
		Namespace: namespace,
		Name:      name,
	})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}

		return nil, err
	}

	return claim, nil
}

// FindOnePrefixLiveOf resolves the Prefix environment PVC owned by ws for
// envName and reads it directly from the live APIReader.
func FindOnePrefixLiveOf(
	s reconcilex.Session,
	ws *workspacesv1alpha1.Workspace,
	envName string,
	recordedName string,
) (string, *corev1.PersistentVolumeClaim, error) {
	return volumeclaim.ResolveWorkspaceEnvironment(
		s,
		s.Kube().LiveReader(),
		ws,
		ws.Name,
		envName,
		recordedName,
	)
}

// Create sets owner as the controller reference on claim and creates it.
// AlreadyExists and other API errors are returned wrapped to the caller.
func Create(s reconcilex.Session, owner client.Object, claim *corev1.PersistentVolumeClaim) error {
	err := controllerutil.SetControllerReference(owner, claim, s.Kube().Scheme())
	if err != nil {
		return fmt.Errorf("set owner on environment PersistentVolumeClaim %s: %w", claim.Name, err)
	}

	err = s.Kube().Client().Create(s, claim)
	if err != nil {
		return fmt.Errorf("create environment PersistentVolumeClaim %s: %w", claim.Name, err)
	}

	return nil
}

// New constructs a WorkspaceEnvironment-owned PersistentVolumeClaim.
func New(env *workspacesv1alpha1.WorkspaceEnvironment, in Inputs) *corev1.PersistentVolumeClaim {
	storage := env.Spec.Storage
	volumeMode := in.VolumeMode

	var storageClass *string
	if in.StorageClassName != "" {
		sc := in.StorageClassName
		storageClass = &sc
	}

	var annotations map[string]string
	if len(in.Annotations) > 0 {
		annotations = maps.Clone(in.Annotations)
	}

	claim := &corev1.PersistentVolumeClaim{
		Name:        in.Name,
		Namespace:   env.Namespace,
		Labels:      map[string]string{workspacesv1alpha1.EnvironmentLabel: env.Name},
		Annotations: annotations,
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes:      storage.AccessModesOrDefault(),
			StorageClassName: storageClass,
			VolumeMode:       &volumeMode,
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: storage.Size,
				},
			},
		},
	}
	if in.SourceClaimName != "" {
		claim.Spec.DataSource = &corev1.TypedLocalObjectReference{
			Kind: persistentVolumeClaimKind,
			Name: in.SourceClaimName,
		}
	}

	return claim
}

// NewPrefix constructs a Workspace-owned PersistentVolumeClaim for a cloned or
// replayed Prefix environment. A clone uses ReadWriteOnce because it belongs
// to one Workspace (which mounts it read-only) and block CSI drivers cannot
// provision ReadOnlyMany filesystems.
func NewPrefix(ws *workspacesv1alpha1.Workspace, in PrefixInputs) *corev1.PersistentVolumeClaim {
	volumeMode := in.Storage.VolumeModeOrDefault()

	var storageClass *string
	if in.Storage.StorageClassName != "" {
		sc := in.Storage.StorageClassName
		storageClass = &sc
	}

	claim := &corev1.PersistentVolumeClaim{
		Name:      in.Name,
		Namespace: ws.Namespace,
		Labels:    map[string]string{workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name},
		Annotations: map[string]string{
			workspacesv1alpha1.WorkspaceRevisionAnnotation: strconv.FormatInt(in.Revision, 10),
		},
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
	if in.Materialization == workspacesv1alpha1.EnvironmentMaterializationClone {
		claim.Spec.AccessModes = []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}
		claim.Spec.DataSource = &corev1.TypedLocalObjectReference{
			Kind: persistentVolumeClaimKind,
			Name: in.SourceClaimName,
		}
	}

	return claim
}

// ValidateCloneSource validates an already-fetched source PVC owned by env and
// returns its effective VolumeMode. A clone must use the actual mode of its
// owned source even if defaults changed since the revision was committed.
func ValidateCloneSource(
	env *workspacesv1alpha1.WorkspaceEnvironment,
	name string,
	claim *corev1.PersistentVolumeClaim,
	retryAfter time.Duration,
) (corev1.PersistentVolumeMode, error) {
	if name == "" {
		return "", reconcilex.PermanentRejection(
			workspacesv1alpha1.ReasonVolumeClaimLost,
			"Environment revision has no source PVC",
		)
	}

	if claim == nil {
		return "", reconcilex.RetryableRejection(
			reasonEnvironmentNotReady,
			fmt.Sprintf("Waiting for source PVC %s of WorkspaceEnvironment %s", name, env.Name),
			retryAfter,
		)
	}

	err := volumeclaim.CheckOwner(claim, env)
	if err != nil {
		return "", reconcilex.PermanentRejection(workspacesv1alpha1.ReasonVolumeClaimConflict, err.Error())
	}

	if IsLost(claim) {
		return "", reconcilex.PermanentRejection(
			workspacesv1alpha1.ReasonVolumeClaimLost,
			fmt.Sprintf("Source PVC %s is lost or terminating", name),
		)
	}

	mode := VolumeMode(claim)
	if expected := env.Spec.Storage.VolumeMode; expected != nil && *expected != mode {
		return "", reconcilex.PermanentRejection(
			workspacesv1alpha1.ReasonVolumeClaimConflict,
			fmt.Sprintf("Source PVC %s volumeMode=%s conflicts with requested volumeMode=%s", name, mode, *expected),
		)
	}

	return mode, nil
}

// IsBound reports whether claim is in the Bound phase.
func IsBound(claim *corev1.PersistentVolumeClaim) bool {
	return claim != nil && claim.Status.Phase == corev1.ClaimBound
}

// IsLost reports whether claim is in the Lost phase or marked for deletion.
func IsLost(claim *corev1.PersistentVolumeClaim) bool {
	return claim != nil && (claim.Status.Phase == corev1.ClaimLost || !claim.DeletionTimestamp.IsZero())
}

// VolumeMode returns claim's configured volumeMode, defaulting to Filesystem.
func VolumeMode(claim *corev1.PersistentVolumeClaim) corev1.PersistentVolumeMode {
	if claim == nil {
		return corev1.PersistentVolumeFilesystem
	}

	return ptr.Deref(claim.Spec.VolumeMode, corev1.PersistentVolumeFilesystem)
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
