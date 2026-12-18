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

package devices

import (
	"context"
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// warmPoolStore encapsulates live APIReader queries and CAS-guarded teardown
// for DeviceWarmPool Pods and their companion PVC and internal-token Secret.
type warmPoolStore struct {
	kube *reconcilex.Kube
}

func newWarmPoolStore(kube *reconcilex.Kube) *warmPoolStore {
	return &warmPoolStore{kube: kube}
}

func (s *warmPoolStore) listAvailableByName(ctx context.Context, namespace, poolName string) ([]corev1.Pod, error) {
	pool, err := s.kube.GetOne[*devicesv1alpha1.DeviceWarmPool](ctx, types.NamespacedName{
		Namespace: namespace,
		Name:      poolName,
	})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("get DeviceWarmPool %s: %w", poolName, err)
	}

	if !pool.DeletionTimestamp.IsZero() {
		return nil, nil
	}

	return s.listAvailableIn(ctx, pool)
}

func (s *warmPoolStore) listAvailableIn(ctx context.Context, pool *devicesv1alpha1.DeviceWarmPool) ([]corev1.Pod, error) {
	list, err := s.kube.ListMany[*corev1.PodList](
		ctx,
		client.InNamespace(pool.Namespace),
		client.MatchingLabels{
			labelWarmPoolName:  pool.Name,
			labelWarmPoolState: warmPoolStateAvailable,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("list available warm Pods for pool %s: %w", pool.Name, err)
	}

	// Labels survive pool recreation. Only the current controller UID can
	// authorize counting, claiming, or deleting a standby Pod.
	return slices.DeleteFunc(list.Items, func(pod corev1.Pod) bool {
		return !metav1.IsControlledBy(&pod, pool)
	}), nil
}

// deleteReplica deletes an idle warm Pod and its pool-owned state PVC and
// internal-token Secret using ResourceVersion preconditions and controller
// ownership checks so concurrently claimed resources are never deleted out from
// under an adopting Device.
func (s *warmPoolStore) deleteReplica(
	ctx context.Context,
	pool *devicesv1alpha1.DeviceWarmPool,
	pod *corev1.Pod,
) error {
	rv := pod.ResourceVersion

	_, err := s.kube.DeleteOne(ctx, pod, client.Preconditions{ResourceVersion: &rv})
	if err != nil {
		if apierrors.IsConflict(err) {
			return nil
		}

		return fmt.Errorf("delete warm Pod %s: %w", pod.Name, err)
	}

	if pvcName := warmPodPVCName(pod); pvcName != "" {
		err = s.deleteOwnedPVC(ctx, pool, pod.Namespace, pvcName)
		if err != nil {
			return err
		}
	}

	if secretName := warmPodInternalTokenSecretName(pod); secretName != "" {
		err = s.deleteOwnedSecret(ctx, pool, pod.Namespace, secretName)
		if err != nil {
			return err
		}
	}

	return nil
}

func (s *warmPoolStore) deleteOwnedPVC(
	ctx context.Context,
	pool *devicesv1alpha1.DeviceWarmPool,
	namespace string,
	pvcName string,
) error {
	pvc, err := s.kube.GetOne[*corev1.PersistentVolumeClaim](ctx, types.NamespacedName{
		Namespace: namespace,
		Name:      pvcName,
	})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}

		return fmt.Errorf("get warm PVC %s before delete: %w", pvcName, err)
	}

	if !metav1.IsControlledBy(pvc, pool) {
		return nil
	}

	pvcRV := pvc.ResourceVersion

	_, err = s.kube.DeleteOne(ctx, pvc, client.Preconditions{ResourceVersion: &pvcRV})
	if err != nil && !apierrors.IsConflict(err) {
		return fmt.Errorf("delete warm PVC %s: %w", pvcName, err)
	}

	return nil
}

func (s *warmPoolStore) deleteOwnedSecret(
	ctx context.Context,
	pool *devicesv1alpha1.DeviceWarmPool,
	namespace string,
	secretName string,
) error {
	sec, err := s.kube.GetOne[*corev1.Secret](ctx, types.NamespacedName{
		Namespace: namespace,
		Name:      secretName,
	})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}

		return fmt.Errorf("get warm Secret %s before delete: %w", secretName, err)
	}

	if !metav1.IsControlledBy(sec, pool) {
		return nil
	}

	secRV := sec.ResourceVersion

	_, err = s.kube.DeleteOne(ctx, sec, client.Preconditions{ResourceVersion: &secRV})
	if err != nil && !apierrors.IsConflict(err) {
		return fmt.Errorf("delete warm Secret %s: %w", secretName, err)
	}

	return nil
}

func warmPodPVCName(pod *corev1.Pod) string {
	if pod == nil {
		return ""
	}

	if pvcName := pod.Annotations[annotationWarmPoolPVC]; pvcName != "" {
		return pvcName
	}

	return podVolumeClaimName(pod, stateVolumeName)
}

func warmPodInternalTokenSecretName(pod *corev1.Pod) string {
	if pod == nil {
		return ""
	}

	if secretName := pod.Annotations[annotationWarmPoolInternalTokenSecret]; secretName != "" {
		return secretName
	}

	return podVolumeSecretName(pod, internalTokenVolumeName)
}

func podVolumeClaimName(pod *corev1.Pod, volumeName string) string {
	for i := range pod.Spec.Volumes {
		v := &pod.Spec.Volumes[i]
		if v.Name == volumeName && v.PersistentVolumeClaim != nil {
			return v.PersistentVolumeClaim.ClaimName
		}
	}

	return ""
}

func podVolumeSecretName(pod *corev1.Pod, volumeName string) string {
	for i := range pod.Spec.Volumes {
		v := &pod.Spec.Volumes[i]
		if v.Name == volumeName && v.Secret != nil {
			return v.Secret.SecretName
		}
	}

	return ""
}
