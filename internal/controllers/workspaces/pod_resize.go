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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/podresize"
)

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
	plan, found := workspaceobj.PlanPodResourceResize(pod, desired)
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

		err := cur.SubResource("resize").Patch(ctx, pod, client.MergeFrom(before))
		if err != nil {
			if podresize.IsRejectedError(err) {
				log.FromContext(ctx).Info("API server rejected in-place Pod resize", "pod", pod.Name, "message", err.Error())

				return workspaceobj.ObservedAllocatedResources(pod), &metav1.Condition{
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

	return workspaceobj.ObservedAllocatedResources(pod), workspaceobj.ObservedPodResizeCondition(pod), nil
}
