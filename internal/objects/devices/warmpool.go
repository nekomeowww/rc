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
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
)

// EligibleForWarmPool reports whether dev may claim a replica of its
// DeviceWarmPool.
//
// NOTICE: spec §4.4 invariant: a Device that resumes an existing PVC or sets
// resourceClaims, sidecars, or pod bypasses DeviceWarmPool, because a warm
// replica was built without them.
func EligibleForWarmPool(dev *devicesv1alpha1.Device) bool {
	return dev.Spec.WarmPoolName != "" &&
		dev.Status.StateVolumeClaimName == "" &&
		len(dev.Spec.ResourceClaims) == 0 &&
		len(dev.Spec.Sidecars) == 0 &&
		dev.Spec.Pod == nil
}

func HasWarmPoolProvenance(pod *corev1.Pod) bool {
	if pod == nil {
		return false
	}

	return pod.Labels[LabelWarmPoolName] != "" ||
		pod.Annotations[AnnotationWarmPoolPVC] != "" ||
		pod.Annotations[AnnotationWarmPoolInternalTokenSecret] != ""
}

// IsControlledByWarmPool reports whether the DeviceWarmPool named poolName
// is the controller owner of obj.
func IsControlledByWarmPool(obj metav1.Object, poolName string) bool {
	owner := metav1.GetControllerOf(obj)

	return owner != nil &&
		owner.Kind == kindDeviceWarmPool &&
		owner.Name == poolName
}

func VerifyWarmPoolCompanionOwner(pod *corev1.Pod, obj metav1.Object, kind string) error {
	owner := metav1.GetControllerOf(obj)
	if owner == nil || owner.Kind != kindDeviceWarmPool {
		return fmt.Errorf("refusing to adopt %s %s: controller owner is not DeviceWarmPool", kind, obj.GetName())
	}

	if poolName := pod.Labels[LabelWarmPoolName]; poolName != "" && owner.Name != poolName {
		return fmt.Errorf("refusing to adopt %s %s: controlled by DeviceWarmPool %q, expected %q", kind, obj.GetName(), owner.Name, poolName)
	}

	return nil
}

func PodInternalTokenSecretName(pod *corev1.Pod, deviceName string) string {
	if secretName := WarmPodInternalTokenSecretName(pod); secretName != "" {
		return secretName
	}

	return DeviceInternalTokenSecretName(deviceName)
}

func WarmPodPVCName(pod *corev1.Pod) string {
	if pod == nil {
		return ""
	}

	if pvcName := pod.Annotations[AnnotationWarmPoolPVC]; pvcName != "" {
		return pvcName
	}

	return podVolumeClaimName(pod, stateVolumeName)
}

func WarmPodInternalTokenSecretName(pod *corev1.Pod) string {
	if pod == nil {
		return ""
	}

	if secretName := pod.Annotations[AnnotationWarmPoolInternalTokenSecret]; secretName != "" {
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
