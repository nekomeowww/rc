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

const (
	defaultStorageClassAnnotation = "storageclass.kubernetes.io/is-default-class"
	// NOTICE: Kubernetes clusters upgraded from older releases may still mark
	// their default StorageClass using the legacy beta annotation. Keep reading
	// both until clusters with only the beta annotation are no longer supported.
	betaDefaultStorageClassAnnotation  = "storageclass.beta.kubernetes.io/is-default-class"
	storageClassDefaultAnnotationValue = "true"
)

// IsWaitForFirstConsumer reports whether class binds volumes only after a
// consumer Pod is scheduled.
func IsWaitForFirstConsumer(class *storagev1.StorageClass) bool {
	return class != nil &&
		class.VolumeBindingMode != nil &&
		*class.VolumeBindingMode == storagev1.VolumeBindingWaitForFirstConsumer
}

// BindsOnFirstConsumer reports a Pending claim whose effective StorageClass
// binds only after a Pod that uses it is scheduled (WaitForFirstConsumer), such
// as TopoLVM or local-path. When the claim omits storageClassName, the cluster
// default StorageClass is inspected so callers on default-WFFC clusters do not
// deadlock waiting for a volume before creating the consumer Pod.
func BindsOnFirstConsumer(ctx context.Context, reader client.Reader, claim *corev1.PersistentVolumeClaim) (bool, error) {
	if claim == nil || claim.Status.Phase != corev1.ClaimPending {
		return false, nil
	}

	if claim.Spec.StorageClassName == nil || *claim.Spec.StorageClassName == "" {
		return defaultStorageClassBindsOnFirstConsumer(ctx, reader)
	}

	class := new(storagev1.StorageClass)

	err := reader.Get(ctx, client.ObjectKey{Name: *claim.Spec.StorageClassName}, class)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}

		return false, fmt.Errorf("get StorageClass %s: %w", *claim.Spec.StorageClassName, err)
	}

	return IsWaitForFirstConsumer(class), nil
}

func defaultStorageClassBindsOnFirstConsumer(ctx context.Context, reader client.Reader) (bool, error) {
	classes := new(storagev1.StorageClassList)

	err := reader.List(ctx, classes)
	if err != nil {
		return false, fmt.Errorf("list StorageClasses for default binding mode: %w", err)
	}

	for i := range classes.Items {
		sc := &classes.Items[i]
		if sc.Annotations[defaultStorageClassAnnotation] == storageClassDefaultAnnotationValue ||
			sc.Annotations[betaDefaultStorageClassAnnotation] == storageClassDefaultAnnotationValue {
			return IsWaitForFirstConsumer(sc), nil
		}
	}

	return false, nil
}
