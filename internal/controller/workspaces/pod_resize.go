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
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

// nonResizableResources returns a copy of resources with cpu and memory
// removed. Only non-resizable resources (such as GPUs or ephemeral storage)
// stay in the runtime Pod topology hash; cpu and memory changes are applied in
// place through the pods/resize subresource.
func nonResizableResources(resources corev1.ResourceRequirements) corev1.ResourceRequirements {
	out := corev1.ResourceRequirements{}
	for name, quantity := range resources.Requests {
		if isInPlaceResizableResource(name) {
			continue
		}
		if out.Requests == nil {
			out.Requests = corev1.ResourceList{}
		}
		out.Requests[name] = quantity.DeepCopy()
	}
	for name, quantity := range resources.Limits {
		if isInPlaceResizableResource(name) {
			continue
		}
		if out.Limits == nil {
			out.Limits = corev1.ResourceList{}
		}
		out.Limits[name] = quantity.DeepCopy()
	}

	return out
}

// resourceQoSClass returns the QoS class implied by a container's cpu and
// memory requests and limits. Kubernetes forbids in-place resizes that change
// a Pod's QoS class, so the topology hash includes this class to trigger Pod
// replacement when a spec change crosses QoS boundaries.
func resourceQoSClass(resources corev1.ResourceRequirements) corev1.PodQOSClass {
	hasCPUReq, cpuReq := positiveQuantity(resources.Requests, corev1.ResourceCPU)
	hasMemReq, memReq := positiveQuantity(resources.Requests, corev1.ResourceMemory)
	hasCPULim, cpuLim := positiveQuantity(resources.Limits, corev1.ResourceCPU)
	hasMemLim, memLim := positiveQuantity(resources.Limits, corev1.ResourceMemory)

	if !hasCPUReq && !hasMemReq && !hasCPULim && !hasMemLim {
		return ""
	}
	if hasCPULim && hasMemLim {
		cpuEqual := !hasCPUReq || cpuReq.Cmp(cpuLim) == 0
		memEqual := !hasMemReq || memReq.Cmp(memLim) == 0
		if cpuEqual && memEqual {
			return corev1.PodQOSGuaranteed
		}
	}

	return corev1.PodQOSBurstable
}

func positiveQuantity(list corev1.ResourceList, name corev1.ResourceName) (bool, resource.Quantity) {
	if len(list) == 0 {
		return false, resource.Quantity{}
	}
	quantity, ok := list[name]
	if !ok || quantity.Sign() <= 0 {
		return false, resource.Quantity{}
	}

	return true, quantity
}

func isInPlaceResizableResource(name corev1.ResourceName) bool {
	return name == corev1.ResourceCPU || name == corev1.ResourceMemory
}

// reconcileRuntimePodResources applies in-place cpu and memory updates to the
// runtime container through the pods/resize subresource, and reads the Pod's
// allocated resources and resize conditions for status publication.
func reconcileRuntimePodResources(
	ctx context.Context,
	c client.Client,
	pod *corev1.Pod,
	desired corev1.ResourceRequirements,
) (*corev1.ResourceRequirements, *metav1.Condition, error) {
	index := runtimeContainerIndex(pod)
	if index < 0 {
		return nil, nil, nil
	}

	container := &pod.Spec.Containers[index]
	if !inPlaceResourcesEqual(container.Resources, desired) {
		before := pod.DeepCopy()
		applyInPlaceResources(&container.Resources, desired)
		if err := c.SubResource("resize").Patch(ctx, pod, client.MergeFrom(before)); err != nil {
			if isResizeRejectedError(err) {
				log.FromContext(ctx).Info("API server rejected in-place Pod resize", "pod", pod.Name, "message", err.Error())
				return observedAllocatedResources(pod), &metav1.Condition{
					Type:    workspacesv1alpha1.ConditionResourcesResizing,
					Status:  metav1.ConditionFalse,
					Reason:  workspacesv1alpha1.ReasonResizeRejected,
					Message: err.Error(),
				}, nil
			}
			return nil, nil, fmt.Errorf("patch Pod %s resize subresource: %w", pod.Name, err)
		}
		log.FromContext(ctx).Info("Patched Pod resources in place", "pod", pod.Name)
	}

	return observedAllocatedResources(pod), observedPodResizeCondition(pod), nil
}

func runtimeContainerIndex(pod *corev1.Pod) int {
	for index := range pod.Spec.Containers {
		if pod.Spec.Containers[index].Name == runtimeContainerName {
			return index
		}
	}

	return -1
}

func inPlaceResourcesEqual(current, desired corev1.ResourceRequirements) bool {
	for _, name := range []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory} {
		if !optionalQuantityEqual(current.Requests, desired.Requests, name) {
			return false
		}
		if !optionalQuantityEqual(current.Limits, desired.Limits, name) {
			return false
		}
	}

	return true
}

func optionalQuantityEqual(left, right corev1.ResourceList, name corev1.ResourceName) bool {
	lq, lok := left[name]
	rq, rok := right[name]
	if !lok && !rok {
		return true
	}
	if lok != rok {
		return false
	}

	return lq.Cmp(rq) == 0
}

func applyInPlaceResources(target *corev1.ResourceRequirements, desired corev1.ResourceRequirements) {
	target.Requests = mergeInPlaceResourceList(target.Requests, desired.Requests)
	target.Limits = mergeInPlaceResourceList(target.Limits, desired.Limits)
}

func mergeInPlaceResourceList(current, desired corev1.ResourceList) corev1.ResourceList {
	out := corev1.ResourceList{}
	for name, quantity := range current {
		if !isInPlaceResizableResource(name) {
			out[name] = quantity.DeepCopy()
		}
	}
	for _, name := range []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory} {
		if quantity, ok := desired[name]; ok {
			out[name] = quantity.DeepCopy()
		}
	}
	if len(out) == 0 {
		return nil
	}

	return out
}

func isResizeRejectedError(err error) bool {
	return errors.IsInvalid(err) || errors.IsBadRequest(err) || errors.IsForbidden(err) || errors.IsMethodNotSupported(err)
}

func observedAllocatedResources(pod *corev1.Pod) *corev1.ResourceRequirements {
	for index := range pod.Status.ContainerStatuses {
		status := &pod.Status.ContainerStatuses[index]
		if status.Name != runtimeContainerName {
			continue
		}
		if status.Resources != nil {
			return status.Resources.DeepCopy()
		}
	}

	return nil
}

func observedPodResizeCondition(pod *corev1.Pod) *metav1.Condition {
	for index := range pod.Status.Conditions {
		condition := &pod.Status.Conditions[index]
		if condition.Type == corev1.PodResizePending && condition.Status == corev1.ConditionTrue {
			reason := condition.Reason
			status := metav1.ConditionTrue
			switch reason {
			case corev1.PodReasonInfeasible:
				reason = workspacesv1alpha1.ReasonResizeInfeasible
				status = metav1.ConditionFalse
			case corev1.PodReasonDeferred:
				reason = workspacesv1alpha1.ReasonResizeDeferred
			case "":
				reason = workspacesv1alpha1.ReasonResizeInProgress
			}
			message := condition.Message
			if message == "" {
				message = "Pod resource resize is pending"
			}
			return &metav1.Condition{
				Type:    workspacesv1alpha1.ConditionResourcesResizing,
				Status:  status,
				Reason:  reason,
				Message: message,
			}
		}
	}
	for index := range pod.Status.Conditions {
		condition := &pod.Status.Conditions[index]
		if condition.Type == corev1.PodResizeInProgress && condition.Status == corev1.ConditionTrue {
			message := condition.Message
			if message == "" {
				message = "Pod resource resize is in progress"
			}
			return &metav1.Condition{
				Type:    workspacesv1alpha1.ConditionResourcesResizing,
				Status:  metav1.ConditionTrue,
				Reason:  workspacesv1alpha1.ReasonResizeInProgress,
				Message: message,
			}
		}
	}

	return nil
}
