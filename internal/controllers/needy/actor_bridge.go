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

package needy

import (
	"context"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/needypod"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/needy"
)

// deleteBridgePods deletes any per-Actor bridge Pods owned by this Actor.
func (r *ActorReconciler) deleteBridgePods(ctx context.Context, actor *workspacesv1alpha1.Actor) error {
	for _, binding := range actor.Spec.Executors {
		if binding.Endpoint == nil {
			continue
		}

		name := needypod.ActorBridgePodName(actor, binding.Name)

		var pod corev1.Pod

		err := r.Get(ctx, types.NamespacedName{Namespace: actor.Namespace, Name: name}, &pod)
		if err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}

			return fmt.Errorf("get bridge Pod %s: %w", name, err)
		}

		if !metav1.IsControlledBy(&pod, actor) {
			continue
		}

		if pod.DeletionTimestamp != nil {
			continue
		}

		err = r.Delete(ctx, &pod)
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete bridge Pod %s: %w", pod.Name, err)
		}
	}

	return nil
}

// bridgePodFailure reports whether any endpoint bridge Pod for this Actor has
// terminated or disappeared while the run is active.
func (r *ActorReconciler) bridgePodFailure(ctx context.Context, actor *workspacesv1alpha1.Actor) (string, error) {
	for _, binding := range actor.Spec.Executors {
		if binding.Endpoint == nil {
			continue
		}

		name := needypod.ActorBridgePodName(actor, binding.Name)

		var pod corev1.Pod

		err := r.Get(ctx, types.NamespacedName{Namespace: actor.Namespace, Name: name}, &pod)
		if err != nil {
			if apierrors.IsNotFound(err) {
				return fmt.Sprintf("Executor %s bridge Pod %s terminated unexpectedly (Pod not found)", binding.Name, name), nil
			}

			return "", fmt.Errorf("get bridge Pod %s: %w", name, err)
		}

		if !metav1.IsControlledBy(&pod, actor) {
			return fmt.Sprintf("Executor %s bridge Pod %s is not owned by Actor %s", binding.Name, name, actor.Name), nil
		}

		if pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded {
			return fmt.Sprintf("Executor %s bridge Pod %s terminated unexpectedly (%s)", binding.Name, name, pod.Status.Phase), nil
		}
	}

	return "", nil
}

// resolveExecutors maps each Actor executor binding to either a Workspace
// runner name or a per-Actor bridge Pod endpoint.
func (r *ActorReconciler) resolveExecutors(
	ctx context.Context,
	scope *reconcilex.Scope[*workspacesv1alpha1.Actor],
) (map[string]needy.ExecutorBinding, error) {
	actor := scope.Object()
	bindings := make(map[string]needy.ExecutorBinding, len(actor.Spec.Executors))

	var (
		waitReason  string
		waitMessage string
	)

	for _, binding := range actor.Spec.Executors {
		switch {
		case (binding.WorkspaceRef == nil) == (binding.Endpoint == nil):
			return nil, r.fail(ctx, scope, workspacesv1alpha1.ActorReasonInvalidProfile, fmt.Sprintf("Executor %s must set exactly one of workspaceRef and endpoint", binding.Name))

		case binding.WorkspaceRef != nil:
			var workspace workspacesv1alpha1.Workspace

			err := r.Get(ctx, types.NamespacedName{Namespace: actor.Namespace, Name: binding.WorkspaceRef.Name}, &workspace)
			if err != nil {
				if apierrors.IsNotFound(err) {
					if waitReason == "" {
						waitReason = workspacesv1alpha1.ActorReasonExecutorNotReady
						waitMessage = fmt.Sprintf("Workspace %s of executor %s does not exist", binding.WorkspaceRef.Name, binding.Name)
					}

					continue
				}

				return nil, fmt.Errorf("get Workspace %s: %w", binding.WorkspaceRef.Name, err)
			}

			if workspace.Spec.Needy == nil || workspace.Spec.Needy.Executor == nil {
				if waitReason == "" {
					waitReason = workspacesv1alpha1.ActorReasonExecutorNotReady
					waitMessage = fmt.Sprintf("Workspace %s of executor %s does not set spec.needy.executor", workspace.Name, binding.Name)
				}

				continue
			}

			ready := meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
			if workspace.Spec.DesiredState == workspacesv1alpha1.WorkspaceDesiredStateSuspended ||
				ready == nil ||
				ready.Status != metav1.ConditionTrue ||
				ready.ObservedGeneration != workspace.Generation {
				if waitReason == "" {
					waitReason = "WaitingForExecutor"
					waitMessage = fmt.Sprintf("Waiting for Workspace %s to wake and become Ready", workspace.Name)
				}

				continue
			}

			bindings[binding.Name] = needy.ExecutorBinding{Runner: needypod.WorkspaceRunnerName(workspace.Name)}

		case binding.Endpoint != nil:
			pod, err := r.ensureBridgePod(ctx, actor, binding)
			if err != nil {
				if errors.Is(err, errBridgePodConflict) {
					return nil, r.fail(ctx, scope, workspacesv1alpha1.ActorReasonExecutorNotReady, err.Error())
				}

				return nil, err
			}

			if pod == nil || pod.DeletionTimestamp != nil {
				if waitReason == "" {
					waitReason = workspacesv1alpha1.ActorReasonExecutorNotReady

					if pod != nil {
						waitMessage = fmt.Sprintf("Waiting for terminating bridge Pod %s of executor %s to finish deleting", pod.Name, binding.Name)
					} else {
						waitMessage = fmt.Sprintf("Waiting for bridge Pod %s of executor %s to be ready", needypod.ActorBridgePodName(actor, binding.Name), binding.Name)
					}
				}

				continue
			}

			if pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded {
				return nil, r.fail(ctx, scope, workspacesv1alpha1.ActorReasonExecutorNotReady, fmt.Sprintf("Bridge Pod %s of executor %s ended before the run started", pod.Name, binding.Name))
			}

			if !isBridgePodRunning(pod) {
				if waitReason == "" {
					waitReason = workspacesv1alpha1.ActorReasonExecutorNotReady
					waitMessage = fmt.Sprintf("Waiting for bridge Pod %s of executor %s to be running", pod.Name, binding.Name)
				}

				continue
			}

			port := needypod.ActorBridgePort(binding.Endpoint)
			bindings[binding.Name] = needy.ExecutorBinding{
				Endpoint: needy.BridgeDialEndpoint(pod.Status.PodIP, port),
			}
		}
	}

	if waitReason != "" {
		return nil, r.wait(scope, waitReason, waitMessage, actorPoll)
	}

	return bindings, nil
}

func (r *ActorReconciler) ensureBridgePod(ctx context.Context, actor *workspacesv1alpha1.Actor, binding workspacesv1alpha1.ActorExecutor) (*corev1.Pod, error) {
	name := needypod.ActorBridgePodName(actor, binding.Name)

	var pod corev1.Pod

	err := r.Get(ctx, types.NamespacedName{Namespace: actor.Namespace, Name: name}, &pod)
	if err == nil {
		if !metav1.IsControlledBy(&pod, actor) {
			return nil, fmt.Errorf("%w: bridge Pod %s is not controlled by Actor %s", errBridgePodConflict, name, actor.Name)
		}

		return &pod, nil
	}

	if !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("get bridge Pod %s: %w", name, err)
	}

	desired := needypod.ActorBridgePod(actor, binding)

	err = controllerutil.SetControllerReference(actor, desired, r.Scheme)
	if err != nil {
		return nil, fmt.Errorf("set controller reference on bridge Pod %s: %w", name, err)
	}

	err = r.Create(ctx, desired)
	if err != nil {
		if apierrors.IsAlreadyExists(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("create bridge Pod %s: %w", name, err)
	}

	logf.FromContext(ctx).Info("Created needy executor bridge Pod", "pod", desired.Name, "executor", binding.Name)

	return desired, nil
}

func isBridgePodRunning(pod *corev1.Pod) bool {
	if pod.Status.Phase != corev1.PodRunning || pod.Status.PodIP == "" {
		return false
	}

	for _, status := range pod.Status.ContainerStatuses {
		if status.Name == needypod.ActorBridgeContainer && status.State.Running != nil {
			return true
		}
	}

	return false
}
