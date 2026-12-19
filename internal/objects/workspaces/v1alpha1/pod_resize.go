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
	"slices"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sresource "k8s.io/component-helpers/resource"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/podresize"
)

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

// IsPodRebuildRequiredForResourcesChanges reports whether changing the pod's
// resizable compute resources must rebuild the pod instead of patching
// pods/resize in place.
func IsPodRebuildRequiredForResourcesChanges(pod *corev1.Pod, desired corev1.ResourceRequirements) bool {
	if !rcplatform.RuntimeClassRequiresPodRebuildForResize(pod.Spec.RuntimeClassName) {
		return false
	}

	plan, found := PlanPodResourceResize(pod, desired)

	return found && plan.NeedsResize
}

// IsWorkspacePodRebuildRequiredForResourcesChanges prefers the resolved
// RuntimeDefinition resize capability when planned for a Linux Workspace,
// falling back to the RuntimeClass heuristic otherwise.
func IsWorkspacePodRebuildRequiredForResourcesChanges(
	pod *corev1.Pod,
	desired corev1.ResourceRequirements,
	resolved *ResolvedWorkspace,
) bool {
	if resolved != nil && resolved.RuntimeDef != nil && resolved.Runtime.OS() == corev1.Linux {
		if resolved.RuntimeDef.Definition.SupportsInPlaceResize() {
			return false
		}

		plan, found := PlanPodResourceResize(pod, desired)

		return found && plan.NeedsResize
	}

	return IsPodRebuildRequiredForResourcesChanges(pod, desired)
}

type podResourceResizePlan struct {
	PodLevel       bool
	RuntimeIndex   int
	DockerIndex    int
	DesiredPod     corev1.ResourceRequirements
	DesiredRuntime corev1.ResourceRequirements
	DesiredDocker  corev1.ResourceRequirements
	NeedsResize    bool
}

func PlanPodResourceResize(pod *corev1.Pod, desired corev1.ResourceRequirements) (podResourceResizePlan, bool) {
	if pod.Spec.Resources != nil {
		desiredPod := podresize.ResizableOnlyResources(desired)

		return podResourceResizePlan{
			PodLevel:    true,
			DesiredPod:  desiredPod,
			NeedsResize: !podresize.InPlaceResourcesEqual(*pod.Spec.Resources, desiredPod),
		}, true
	}

	runtimeIndex := slices.IndexFunc(pod.Spec.Containers, func(container corev1.Container) bool {
		return container.Name == RuntimeContainerName
	})
	if runtimeIndex < 0 {
		return podResourceResizePlan{}, false
	}

	dockerIndex := slices.IndexFunc(pod.Spec.InitContainers, func(container corev1.Container) bool {
		return container.Name == rcplatform.DockerContainerName
	})
	desiredRuntime := desired

	var desiredDocker corev1.ResourceRequirements

	if dockerIndex >= 0 {
		desiredRuntime, desiredDocker = rcplatform.SplitDockerResources(desired)
	}

	needsResize := !podresize.InPlaceResourcesEqual(pod.Spec.Containers[runtimeIndex].Resources, desiredRuntime)
	if dockerIndex >= 0 {
		needsResize = needsResize || !podresize.InPlaceResourcesEqual(pod.Spec.InitContainers[dockerIndex].Resources, desiredDocker)
	}

	return podResourceResizePlan{
		RuntimeIndex:   runtimeIndex,
		DockerIndex:    dockerIndex,
		DesiredRuntime: desiredRuntime,
		DesiredDocker:  desiredDocker,
		NeedsResize:    needsResize,
	}, true
}

func ObservedAllocatedResources(pod *corev1.Pod) *corev1.ResourceRequirements {
	if pod.Spec.Resources != nil {
		return observedPodLevelAllocatedResources(pod)
	}

	status, found := lo.Find(pod.Status.ContainerStatuses, func(status corev1.ContainerStatus) bool {
		return status.Name == RuntimeContainerName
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

func observedPodLevelAllocatedResources(pod *corev1.Pod) *corev1.ResourceRequirements {
	if pod.Status.Resources == nil {
		return nil
	}

	total := pod.Status.Resources.DeepCopy()

	status, found := lo.Find(pod.Status.ContainerStatuses, func(status corev1.ContainerStatus) bool {
		return status.Name == RuntimeContainerName
	})
	if !found || status.Resources == nil {
		return total
	}

	nonResizable := podresize.NonResizableResources(*status.Resources)
	total.Requests = mergeResourceLists(total.Requests, nonResizable.Requests)
	total.Limits = mergeResourceLists(total.Limits, nonResizable.Limits)

	return total
}

func mergeResourceLists(dst, src corev1.ResourceList) corev1.ResourceList {
	if len(src) == 0 {
		return dst
	}

	if dst == nil {
		dst = corev1.ResourceList{}
	}

	for k, v := range src {
		dst[k] = v.DeepCopy()
	}

	return dst
}

func ObservedPodResizeCondition(pod *corev1.Pod) *metav1.Condition {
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
