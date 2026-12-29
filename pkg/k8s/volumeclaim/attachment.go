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

package volumeclaim

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// HasVolumeAttachment reports whether any VolumeAttachment currently references
// persistentVolumeName. Presence of a VolumeAttachment — even one with a
// DeletionTimestamp or Status.Attached == false — means CSI
// ControllerUnpublishVolume / NodeUnstageVolume may still be in progress.
// Drivers with attachRequired: false (hostPath, local-path, NFS, TopoLVM) never
// create VolumeAttachment objects, so they report false immediately.
//
// An empty persistentVolumeName short-circuits to false without calling the API
// server.
func HasVolumeAttachment(ctx context.Context, reader client.Reader, persistentVolumeName string) (bool, error) {
	if persistentVolumeName == "" {
		return false, nil
	}

	// Kubernetes does not support a server-side field selector on
	// spec.source.persistentVolumeName, so filter client-side.
	attachments := new(storagev1.VolumeAttachmentList)

	err := reader.List(ctx, attachments)
	if err != nil {
		return false, fmt.Errorf("list VolumeAttachments for PV %s: %w", persistentVolumeName, err)
	}

	for index := range attachments.Items {
		pvName := attachments.Items[index].Spec.Source.PersistentVolumeName
		if pvName != nil && *pvName == persistentVolumeName {
			return true, nil
		}
	}

	return false, nil
}

// ClaimHasVolumeAttachment reports whether claim's bound PersistentVolume is
// currently referenced by any VolumeAttachment. Nil or unbound claims return
// false without calling the API server.
func ClaimHasVolumeAttachment(ctx context.Context, reader client.Reader, claim *corev1.PersistentVolumeClaim) (bool, error) {
	if claim == nil || claim.Spec.VolumeName == "" {
		return false, nil
	}

	return HasVolumeAttachment(ctx, reader, claim.Spec.VolumeName)
}

// ClaimNameHasVolumeAttachment looks up the PersistentVolumeClaim named
// claimName in namespace and reports whether its bound PersistentVolume is
// referenced by any VolumeAttachment. Empty names and missing claims return
// false.
func ClaimNameHasVolumeAttachment(ctx context.Context, reader client.Reader, namespace, claimName string) (bool, error) {
	if claimName == "" {
		return false, nil
	}

	claim := new(corev1.PersistentVolumeClaim)

	err := reader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: claimName}, claim)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}

		return false, fmt.Errorf("get PersistentVolumeClaim %s/%s: %w", namespace, claimName, err)
	}

	return ClaimHasVolumeAttachment(ctx, reader, claim)
}
