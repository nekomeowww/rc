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
	"slices"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sresource "k8s.io/component-helpers/resource"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

var inPlaceResizableResources = []corev1.ResourceName{
	corev1.ResourceCPU,
	corev1.ResourceMemory,
}

// nonResizableResources returns a copy of resources with cpu and memory
// removed. Only non-resizable resources (such as GPUs or ephemeral storage)
// stay in the runtime Pod topology hash; cpu and memory changes are applied in
// place through the pods/resize subresource.
func nonResizableResources(resources corev1.ResourceRequirements) corev1.ResourceRequirements {
	copied := resources.DeepCopy()

	return corev1.ResourceRequirements{
		Requests: nilIfEmpty(lo.OmitByKeys(copied.Requests, inPlaceResizableResources)),
		Limits:   nilIfEmpty(lo.OmitByKeys(copied.Limits, inPlaceResizableResources)),
	}
}

// resourceQoSClass returns the QoS class implied by a container's resources,
// or empty for BestEffort so Workspaces without resources keep their existing
// topology hash. Kubernetes forbids in-place resizes that change a Pod's QoS
// class, so the topology hash includes this class to trigger Pod replacement
// when a spec change crosses QoS boundaries.
func resourceQoSClass(resources corev1.ResourceRequirements) corev1.PodQOSClass {
	if len(resources.Requests) == 0 && len(resources.Limits) == 0 {
		return ""
	}

	var class corev1.PodQOSClass

	for _, resourceName := range inPlaceResizableResources {
		resourceClass := singleResourceQoSClass(resources, resourceName)
		if resourceClass == corev1.PodQOSBurstable {
			return corev1.PodQOSBurstable
		}

		if class == "" {
			class = resourceClass

			continue
		}

		if class != resourceClass {
			return corev1.PodQOSBurstable
		}
	}

	if class == corev1.PodQOSBestEffort {
		return ""
	}

	return class
}

func singleResourceQoSClass(resources corev1.ResourceRequirements, name corev1.ResourceName) corev1.PodQOSClass {
	req := resources.Requests[name]
	lim := resources.Limits[name]

	if !req.Equal(lim) {
		return corev1.PodQOSBurstable
	}

	if req.IsZero() {
		return corev1.PodQOSBestEffort
	}

	return corev1.PodQOSGuaranteed
}

// reconcileRuntimePodResources applies in-place cpu and memory updates to the
// runtime container (and the docker native sidecar when present) through the
// pods/resize subresource, and reads the Pod's allocated resources and resize
// conditions for status publication.
func reconcileRuntimePodResources(
	ctx context.Context,
	cur client.Client,
	pod *corev1.Pod,
	desired corev1.ResourceRequirements,
) (*corev1.ResourceRequirements, *metav1.Condition, error) {
	index := slices.IndexFunc(pod.Spec.Containers, func(container corev1.Container) bool {
		return container.Name == runtimeContainerName
	})
	if index < 0 {
		return nil, nil, nil
	}

	dockerIndex := slices.IndexFunc(pod.Spec.InitContainers, func(container corev1.Container) bool {
		return container.Name == rcplatform.DockerContainerName
	})
	desiredRuntime := desired

	var desiredDocker corev1.ResourceRequirements

	if dockerIndex >= 0 {
		desiredRuntime, desiredDocker = rcplatform.SplitDockerResources(desired)
	}

	container := &pod.Spec.Containers[index]

	needsResize := !inPlaceResourcesEqual(container.Resources, desiredRuntime)
	if dockerIndex >= 0 {
		needsResize = needsResize || !inPlaceResourcesEqual(pod.Spec.InitContainers[dockerIndex].Resources, desiredDocker)
	}

	if needsResize {
		before := pod.DeepCopy()

		applyInPlaceResources(&container.Resources, desiredRuntime)

		if dockerIndex >= 0 {
			applyInPlaceResources(&pod.Spec.InitContainers[dockerIndex].Resources, desiredDocker)
		}

		err := cur.SubResource("resize").Patch(ctx, pod, client.MergeFrom(before))
		if err != nil {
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

func inPlaceResourcesEqual(current, desired corev1.ResourceRequirements) bool {
	return apiequality.Semantic.DeepEqual(
		corev1.ResourceRequirements{
			Requests: nilIfEmpty(lo.PickByKeys(current.Requests, inPlaceResizableResources)),
			Limits:   nilIfEmpty(lo.PickByKeys(current.Limits, inPlaceResizableResources)),
		},
		corev1.ResourceRequirements{
			Requests: nilIfEmpty(lo.PickByKeys(desired.Requests, inPlaceResizableResources)),
			Limits:   nilIfEmpty(lo.PickByKeys(desired.Limits, inPlaceResizableResources)),
		},
	)
}

func applyInPlaceResources(target *corev1.ResourceRequirements, desired corev1.ResourceRequirements) {
	desiredCopy := desired.DeepCopy()
	target.Requests = nilIfEmpty(lo.Assign(
		lo.OmitByKeys(target.Requests, inPlaceResizableResources),
		lo.PickByKeys(desiredCopy.Requests, inPlaceResizableResources),
	))
	target.Limits = nilIfEmpty(lo.Assign(
		lo.OmitByKeys(target.Limits, inPlaceResizableResources),
		lo.PickByKeys(desiredCopy.Limits, inPlaceResizableResources),
	))
}

func nilIfEmpty(list corev1.ResourceList) corev1.ResourceList {
	if len(list) == 0 {
		return nil
	}

	return list
}

func isResizeRejectedError(err error) bool {
	return errors.IsInvalid(err) || errors.IsBadRequest(err) || errors.IsForbidden(err) || errors.IsMethodNotSupported(err)
}

func observedAllocatedResources(pod *corev1.Pod) *corev1.ResourceRequirements {
	status, found := lo.Find(pod.Status.ContainerStatuses, func(status corev1.ContainerStatus) bool {
		return status.Name == runtimeContainerName
	})
	if !found || status.Resources == nil {
		return nil
	}

	total := status.Resources.DeepCopy()
	if dockerStatus, hasDocker := lo.Find(pod.Status.InitContainerStatuses, func(status corev1.ContainerStatus) bool {
		return status.Name == rcplatform.DockerContainerName
	}); hasDocker && dockerStatus.Resources != nil {
		addResourceLists(total.Requests, dockerStatus.Resources.Requests)
		addResourceLists(total.Limits, dockerStatus.Resources.Limits)
	}

	return total
}

func addResourceLists(dst, src corev1.ResourceList) {
	if dst == nil || len(src) == 0 {
		return
	}

	for _, name := range inPlaceResizableResources {
		qty, ok := src[name]
		if !ok {
			continue
		}

		existing := dst[name]
		existing.Add(qty)
		dst[name] = existing
	}
}

func observedPodResizeCondition(pod *corev1.Pod) *metav1.Condition {
	if pending, found := findTruePodCondition(pod, corev1.PodResizePending); found {
		reason := pending.Reason
		status := metav1.ConditionTrue

		switch {
		case k8sresource.IsPodResizeInfeasible(pod):
			reason = workspacesv1alpha1.ReasonResizeInfeasible
			status = metav1.ConditionFalse
		case k8sresource.IsPodResizeDeferred(pod):
			reason = workspacesv1alpha1.ReasonResizeDeferred
		case reason == "":
			reason = workspacesv1alpha1.ReasonResizeInProgress
		}

		return &metav1.Condition{
			Type:    workspacesv1alpha1.ConditionResourcesResizing,
			Status:  status,
			Reason:  reason,
			Message: lo.CoalesceOrEmpty(pending.Message, "Pod resource resize is pending"),
		}
	}

	if inProgress, found := findTruePodCondition(pod, corev1.PodResizeInProgress); found {
		return &metav1.Condition{
			Type:    workspacesv1alpha1.ConditionResourcesResizing,
			Status:  metav1.ConditionTrue,
			Reason:  workspacesv1alpha1.ReasonResizeInProgress,
			Message: lo.CoalesceOrEmpty(inProgress.Message, "Pod resource resize is in progress"),
		}
	}

	return nil
}

func findTruePodCondition(pod *corev1.Pod, condType corev1.PodConditionType) (corev1.PodCondition, bool) {
	return lo.Find(pod.Status.Conditions, func(condition corev1.PodCondition) bool {
		return condition.Type == condType && condition.Status == corev1.ConditionTrue
	})
}
