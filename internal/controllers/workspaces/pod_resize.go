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
	"strings"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sresource "k8s.io/component-helpers/resource"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/podresize"
)

// nonResizableResources returns a copy of resources with cpu and memory
// removed. Only non-resizable resources (such as GPUs or ephemeral storage)
// stay in the runtime Pod topology hash; cpu and memory changes are applied in
// place through the pods/resize subresource.
func nonResizableResources(resources corev1.ResourceRequirements) corev1.ResourceRequirements {
	return podresize.NonResizableResources(resources)
}

// resourceQoSClass returns the QoS class implied by a container's resources,
// or empty for BestEffort so Workspaces without resources keep their existing
// topology hash. Kubernetes forbids in-place resizes that change a Pod's QoS
// class, so the topology hash includes this class to trigger Pod replacement
// when a spec change crosses QoS boundaries.
func resourceQoSClass(resources corev1.ResourceRequirements) corev1.PodQOSClass {
	class := podresize.ComputeContainerQoS(resources)
	if class == corev1.PodQOSBestEffort {
		return ""
	}

	return class
}

// runtimeClassRequiresPodReplacementForResize reports whether pods using
// runtimeClassName run inside a microVM runtime (such as Kata Containers)
// where Kubernetes in-place pods/resize updates container cgroups without
// hotplugging or shrinking guest VM physical memory and vCPUs.
func runtimeClassRequiresPodReplacementForResize(runtimeClassName *string) bool {
	if runtimeClassName == nil {
		return false
	}

	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(*runtimeClassName)), "kata")
}

// podRequiresReplacementForResources reports whether changing the pod's
// resizable compute resources must replace the pod instead of patching
// pods/resize in place.
func podRequiresReplacementForResources(pod *corev1.Pod, desired corev1.ResourceRequirements) bool {
	if !runtimeClassRequiresPodReplacementForResize(pod.Spec.RuntimeClassName) {
		return false
	}

	index, dockerIndex, desiredRuntime, desiredDocker, found := desiredInPlacePodResources(pod, desired)
	if !found {
		return false
	}

	return podNeedsInPlaceResize(pod, index, dockerIndex, desiredRuntime, desiredDocker)
}

func desiredInPlacePodResources(
	pod *corev1.Pod,
	desired corev1.ResourceRequirements,
) (int, int, corev1.ResourceRequirements, corev1.ResourceRequirements, bool) {
	index := slices.IndexFunc(pod.Spec.Containers, func(container corev1.Container) bool {
		return container.Name == runtimeContainerName
	})
	if index < 0 {
		return -1, -1, corev1.ResourceRequirements{}, corev1.ResourceRequirements{}, false
	}

	dockerIndex := slices.IndexFunc(pod.Spec.InitContainers, func(container corev1.Container) bool {
		return container.Name == rcplatform.DockerContainerName
	})
	desiredRuntime := desired

	var desiredDocker corev1.ResourceRequirements

	if dockerIndex >= 0 {
		desiredRuntime, desiredDocker = rcplatform.SplitDockerResources(desired)
	}

	return index, dockerIndex, desiredRuntime, desiredDocker, true
}

func podNeedsInPlaceResize(
	pod *corev1.Pod,
	runtimeIndex int,
	dockerIndex int,
	desiredRuntime corev1.ResourceRequirements,
	desiredDocker corev1.ResourceRequirements,
) bool {
	needsResize := !podresize.InPlaceResourcesEqual(pod.Spec.Containers[runtimeIndex].Resources, desiredRuntime)
	if dockerIndex >= 0 {
		needsResize = needsResize || !podresize.InPlaceResourcesEqual(pod.Spec.InitContainers[dockerIndex].Resources, desiredDocker)
	}

	return needsResize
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
	index, dockerIndex, desiredRuntime, desiredDocker, found := desiredInPlacePodResources(pod, desired)
	if !found {
		return nil, nil, nil
	}

	container := &pod.Spec.Containers[index]

	if podNeedsInPlaceResize(pod, index, dockerIndex, desiredRuntime, desiredDocker) {
		before := pod.DeepCopy()

		podresize.ApplyInPlaceResources(&container.Resources, desiredRuntime)

		if dockerIndex >= 0 {
			podresize.ApplyInPlaceResources(&pod.Spec.InitContainers[dockerIndex].Resources, desiredDocker)
		}

		err := cur.SubResource("resize").Patch(ctx, pod, client.MergeFrom(before))
		if err != nil {
			if podresize.IsRejectedError(err) {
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
		podresize.AddResizableResources(total.Requests, dockerStatus.Resources.Requests)
		podresize.AddResizableResources(total.Limits, dockerStatus.Resources.Limits)
	}

	return total
}

func observedPodResizeCondition(pod *corev1.Pod) *metav1.Condition {
	if pending, found := conditions.FindTruePodCondition(pod, corev1.PodResizePending); found {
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

	if inProgress, found := conditions.FindTruePodCondition(pod, corev1.PodResizeInProgress); found {
		return &metav1.Condition{
			Type:    workspacesv1alpha1.ConditionResourcesResizing,
			Status:  metav1.ConditionTrue,
			Reason:  workspacesv1alpha1.ReasonResizeInProgress,
			Message: lo.CoalesceOrEmpty(inProgress.Message, "Pod resource resize is in progress"),
		}
	}

	return nil
}
