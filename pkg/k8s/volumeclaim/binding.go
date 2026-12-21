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
	storagevolume "k8s.io/component-helpers/storage/volume"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// SelectedNodeAnnotation is the standard Kubernetes PVC annotation written
	// by kube-scheduler when binding a WaitForFirstConsumer volume to a node.
	SelectedNodeAnnotation = storagevolume.AnnSelectedNode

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

// IsNodeLocalCloneStorageClass reports whether class uses WaitForFirstConsumer
// binding with a node-local CSI provisioner whose volume clones must be
// provisioned on the same node as the source PVC.
//
// Reference (retrieved 2026-12-21; stable Kubernetes StorageClass.provisioner names):
//   - topolvm.io: https://github.com/topolvm/topolvm
//   - rancher.io/local-path: https://github.com/rancher/local-path-provisioner
//   - local.csi.openebs.io: https://github.com/openebs/lvm-localpv
//   - openebs.io/local: https://github.com/openebs/dynamic-localpv-provisioner
func IsNodeLocalCloneStorageClass(class *storagev1.StorageClass) bool {
	if !IsWaitForFirstConsumer(class) {
		return false
	}

	switch class.Provisioner {
	case "topolvm.io",
		"rancher.io/local-path",
		"local.csi.openebs.io",
		"openebs.io/local":
		return true
	default:
		return false
	}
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
