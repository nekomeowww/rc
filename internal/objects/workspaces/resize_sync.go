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
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/podresize"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// SyncPVCSize expands claim online when desired exceeds the PVC's requested
// storage size, and reports the actual capacity and any active or rejected
// expansion condition.
func SyncPVCSize(
	session reconcilex.Session,
	claim *corev1.PersistentVolumeClaim,
	desired resource.Quantity,
) (*resource.Quantity, *metav1.Condition, error) {
	capacity := volumeclaim.ObservedCapacity(claim)
	if desired.Sign() <= 0 {
		return capacity, ObservedPVCResizeCondition(claim, desired, capacity), nil
	}

	current, hasCurrent := claim.Spec.Resources.Requests[corev1.ResourceStorage]
	if hasCurrent && desired.Cmp(current) < 0 {
		return capacity, &metav1.Condition{
			Type:    workspacesv1alpha1.ConditionStorageResizing,
			Status:  metav1.ConditionFalse,
			Reason:  workspacesv1alpha1.ReasonStorageShrinkUnsupported,
			Message: fmt.Sprintf("Requested storage size %s is smaller than PersistentVolumeClaim %s size %s", desired.String(), claim.Name, current.String()),
		}, nil
	}

	if !hasCurrent || desired.Cmp(current) > 0 {
		before := claim.DeepCopy()

		if claim.Spec.Resources.Requests == nil {
			claim.Spec.Resources.Requests = corev1.ResourceList{}
		}

		claim.Spec.Resources.Requests[corev1.ResourceStorage] = desired.DeepCopy()

		err := session.Kube().Client().Patch(session, claim, client.MergeFrom(before))
		if err != nil {
			if volumeclaim.IsResizeRejectedError(err) {
				log.FromContext(session).Info("API server rejected PersistentVolumeClaim expansion", "pvc", claim.Name, "message", err.Error())

				return capacity, &metav1.Condition{
					Type:    workspacesv1alpha1.ConditionStorageResizing,
					Status:  metav1.ConditionFalse,
					Reason:  workspacesv1alpha1.ReasonStorageResizeUnsupported,
					Message: err.Error(),
				}, nil
			}

			return nil, nil, fmt.Errorf("expand PersistentVolumeClaim %s to %s: %w", claim.Name, desired.String(), err)
		}

		log.FromContext(session).Info("Expanded PersistentVolumeClaim", "pvc", claim.Name, "size", desired.String())
	}

	capacity = volumeclaim.ObservedCapacity(claim)

	return capacity, ObservedPVCResizeCondition(claim, desired, capacity), nil
}

// SyncPodResources applies in-place cpu and memory updates to the runtime
// container (and the docker native sidecar when present) through the
// pods/resize subresource, and returns the Pod's allocated resources and resize
// condition for status publication.
func SyncPodResources(
	session reconcilex.Session,
	pod *corev1.Pod,
	desired corev1.ResourceRequirements,
) (*corev1.ResourceRequirements, *metav1.Condition, error) {
	plan, found := PlanPodResourceResize(pod, desired)
	if !found {
		return nil, nil, nil
	}

	if plan.NeedsResize {
		before := pod.DeepCopy()

		if plan.PodLevel {
			podresize.ApplyInPlaceResources(pod.Spec.Resources, plan.DesiredPod)
		} else {
			podresize.ApplyInPlaceResources(&pod.Spec.Containers[plan.RuntimeIndex].Resources, plan.DesiredRuntime)

			if plan.DockerIndex >= 0 {
				podresize.ApplyInPlaceResources(&pod.Spec.InitContainers[plan.DockerIndex].Resources, plan.DesiredDocker)
			}
		}

		err := session.Kube().Client().SubResource("resize").Patch(session, pod, client.MergeFrom(before))
		if err != nil {
			if podresize.IsRejectedError(err) {
				log.FromContext(session).Info("API server rejected in-place Pod resize", "pod", pod.Name, "message", err.Error())

				return ObservedAllocatedResources(pod), &metav1.Condition{
					Type:    workspacesv1alpha1.ConditionResourcesResizing,
					Status:  metav1.ConditionFalse,
					Reason:  workspacesv1alpha1.ReasonResizeRejected,
					Message: err.Error(),
				}, nil
			}

			return nil, nil, fmt.Errorf("patch Pod %s resize subresource: %w", pod.Name, err)
		}

		log.FromContext(session).Info("Patched Pod resources in place", "pod", pod.Name)
	}

	return ObservedAllocatedResources(pod), ObservedPodResizeCondition(pod), nil
}
