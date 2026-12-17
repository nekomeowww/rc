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
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	k8sresource "k8s.io/component-helpers/resource"
	ctrl "sigs.k8s.io/controller-runtime"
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

// isPodRebuildRequiredForResourcesChanges reports whether changing the pod's
// resizable compute resources must rebuild the pod instead of patching
// pods/resize in place.
func isPodRebuildRequiredForResourcesChanges(pod *corev1.Pod, desired corev1.ResourceRequirements) bool {
	if !rcplatform.RuntimeClassRequiresPodRebuildForResize(pod.Spec.RuntimeClassName) {
		return false
	}

	plan, found := planPodResourceResize(pod, desired)

	return found && plan.needsResize
}

// isWorkspacePodRebuildRequiredForResourcesChanges prefers the resolved
// RuntimeDefinition resize capability when planned for a Linux Workspace,
// falling back to the RuntimeClass heuristic otherwise.
func isWorkspacePodRebuildRequiredForResourcesChanges(
	pod *corev1.Pod,
	desired corev1.ResourceRequirements,
	resolved *resolvedWorkspace,
) bool {
	if resolved != nil && resolved.runtimeDefPlanned && resolved.runtime.OS() == corev1.Linux {
		if resolved.runtimeDef.Definition.SupportsInPlaceResize() {
			return false
		}

		plan, found := planPodResourceResize(pod, desired)

		return found && plan.needsResize
	}

	return isPodRebuildRequiredForResourcesChanges(pod, desired)
}

func (r *WorkspaceReconciler) reconcileRuntimePodReplacement(
	ctx context.Context,
	key types.NamespacedName,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	pod *corev1.Pod,
	expectedTopology string,
	desiredResources corev1.ResourceRequirements,
	active bool,
) (ctrl.Result, bool, error) {
	topologyChanged := pod.Annotations[workspaceTopologyAnnotation] != expectedTopology
	replaceForResources := !topologyChanged && isWorkspacePodRebuildRequiredForResourcesChanges(pod, desiredResources, resolved)

	if !topologyChanged && !replaceForResources {
		return ctrl.Result{}, false, nil
	}

	if active {
		blockedMessage := "Workspace topology changed while processes are active"
		if replaceForResources {
			blockedMessage = "Workspace resources changed while processes are active"
		}

		return ctrl.Result{}, true, r.setWorkspaceStatus(ctx, key, resolved, metav1.ConditionFalse, "TopologyChangeBlocked", blockedMessage)
	}

	removed, err := r.removeHotMounts(ctx, workspace)
	if err != nil {
		return ctrl.Result{}, false, err
	} else if !removed {
		return ctrl.Result{RequeueAfter: workspaceDependencyRequeue}, true, r.setWorkspaceStatus(ctx, key, resolved, metav1.ConditionFalse, "Unmounting", "Workspace Worktree mounts are stopping")
	}

	if pod.DeletionTimestamp == nil {
		err = r.Delete(ctx, pod)
		if err != nil && !errors.IsNotFound(err) {
			return ctrl.Result{}, false, fmt.Errorf("replace Workspace runtime Pod: %w", err)
		}
	}

	replacingMessage := "Workspace runtime Pod topology changed"
	if replaceForResources {
		replacingMessage = "Workspace runtime Pod resources changed"
	}

	return ctrl.Result{}, true, r.setWorkspaceStatus(ctx, key, resolved, metav1.ConditionFalse, "Replacing", replacingMessage)
}

type podResourceResizePlan struct {
	podLevel       bool
	runtimeIndex   int
	dockerIndex    int
	desiredPod     corev1.ResourceRequirements
	desiredRuntime corev1.ResourceRequirements
	desiredDocker  corev1.ResourceRequirements
	needsResize    bool
}

func planPodResourceResize(pod *corev1.Pod, desired corev1.ResourceRequirements) (podResourceResizePlan, bool) {
	if pod.Spec.Resources != nil {
		desiredPod := podresize.ResizableOnlyResources(desired)

		return podResourceResizePlan{
			podLevel:    true,
			desiredPod:  desiredPod,
			needsResize: !podresize.InPlaceResourcesEqual(*pod.Spec.Resources, desiredPod),
		}, true
	}

	runtimeIndex := slices.IndexFunc(pod.Spec.Containers, func(container corev1.Container) bool {
		return container.Name == runtimeContainerName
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
		runtimeIndex:   runtimeIndex,
		dockerIndex:    dockerIndex,
		desiredRuntime: desiredRuntime,
		desiredDocker:  desiredDocker,
		needsResize:    needsResize,
	}, true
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
	plan, found := planPodResourceResize(pod, desired)
	if !found {
		return nil, nil, nil
	}

	if plan.needsResize {
		before := pod.DeepCopy()

		if plan.podLevel {
			podresize.ApplyInPlaceResources(pod.Spec.Resources, plan.desiredPod)
		} else {
			podresize.ApplyInPlaceResources(&pod.Spec.Containers[plan.runtimeIndex].Resources, plan.desiredRuntime)

			if plan.dockerIndex >= 0 {
				podresize.ApplyInPlaceResources(&pod.Spec.InitContainers[plan.dockerIndex].Resources, plan.desiredDocker)
			}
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
	if pod.Spec.Resources != nil {
		return observedPodLevelAllocatedResources(pod)
	}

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

func observedPodLevelAllocatedResources(pod *corev1.Pod) *corev1.ResourceRequirements {
	if pod.Status.Resources == nil {
		return nil
	}

	total := pod.Status.Resources.DeepCopy()

	status, found := lo.Find(pod.Status.ContainerStatuses, func(status corev1.ContainerStatus) bool {
		return status.Name == runtimeContainerName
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
