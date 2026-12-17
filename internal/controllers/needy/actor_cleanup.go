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
	"k8s.io/apimachinery/pkg/types"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/needypod"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// cleanUp ends what a terminal Actor still holds: the runner Pod, then the
// runner credential, then the Actor itself after deleteAfterCompleted. The
// credential is revoked only after the Pod has ended, because an ephemeral
// runner whose credential is refused exits with an error.
func (r *ActorReconciler) cleanUp(ctx context.Context, scope *reconcilex.Scope[*workspacesv1alpha1.Actor]) error {
	actor := scope.Object()
	if !actor.Status.Phase.IsTerminal() {
		return nil
	}

	err := r.releaseExecutorLeases(ctx, actor)
	if err != nil {
		return err
	}

	err = r.deleteBridgePods(ctx, actor)
	if err != nil {
		return err
	}

	err = r.endRunnerPod(ctx, actor)
	if err != nil {
		return err
	}

	if needsCredentialRevocation(actor) {
		err = r.revoke(ctx, actor)
		if err != nil {
			if errors.Is(err, errNeedyDaemonNotReady) {
				return reconcilex.RequeueAfter(needyDaemonPoll)
			}

			return err
		}

		markCredentialRevoked(actor)

		err = scope.Checkpoint(ctx)
		if err != nil {
			return fmt.Errorf("checkpoint revoked annotation: %w", err)
		}

		logf.FromContext(ctx).Info("Revoked needy actor runner credential", "runner", actor.Status.RunnerName)
	}

	after := actor.Spec.DeleteAfterCompleted
	if after == nil || actor.Status.CompletedAt == nil {
		return reconcilex.Done()
	}

	err = reconcilex.AwaitUntil(actor.Status.CompletedAt.Add(after.Duration), r.now())
	if err != nil {
		return err
	}

	logf.FromContext(ctx).Info("Deleting completed Actor")

	_, err = scope.Kube().DeleteIfExists(ctx, actor)
	if err != nil {
		return fmt.Errorf("delete completed Actor %s: %w", actor.Name, err)
	}

	return reconcilex.Done()
}

// endRunnerPod returns nil when the runner Pod has ended, or a RequeueAfter
// control error while waiting for a lingering Pod to exit or be deleted.
func (r *ActorReconciler) endRunnerPod(ctx context.Context, actor *workspacesv1alpha1.Actor) error {
	podName := needypod.ActorPodName(actor)

	var pod corev1.Pod

	err := r.Get(ctx, types.NamespacedName{Namespace: actor.Namespace, Name: podName}, &pod)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}

		return fmt.Errorf("get runner Pod %s: %w", podName, err)
	}

	if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
		return nil
	}

	if actor.Status.CompletedAt != nil {
		err = reconcilex.AwaitUntil(actor.Status.CompletedAt.Add(actorPodLinger), r.now())
		if err != nil {
			return err
		}
	}

	if pod.DeletionTimestamp == nil {
		err = r.Delete(ctx, &pod)
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete runner Pod %s: %w", podName, err)
		}
	}

	return reconcilex.RequeueAfter(actorPoll)
}

// finalize stops a live run before the Actor goes away. A namespace whose
// daemon is gone has nothing left to stop.
func (r *ActorReconciler) finalize(ctx context.Context, scope *reconcilex.Scope[*workspacesv1alpha1.Actor]) error {
	actor := scope.Object()

	err := r.finalizeResources(ctx, actor)

	return joinReleaseError(err, r.releaseExecutorLeases(ctx, actor))
}

func (r *ActorReconciler) finalizeResources(ctx context.Context, actor *workspacesv1alpha1.Actor) error {
	err := r.stopLiveRun(ctx, actor)
	if err != nil {
		return err
	}

	err = r.deleteBridgePods(ctx, actor)
	if err != nil {
		return err
	}

	if needsCredentialRevocation(actor) {
		err = r.revoke(ctx, actor)
		if err != nil {
			if errors.Is(err, errNeedyDaemonNotReady) {
				if !r.daemons.IsGone(ctx, actor.Namespace) {
					return reconcilex.RequeueAfter(needyDaemonPoll)
				}

				return nil
			}

			return err
		}

		markCredentialRevoked(actor)
	}

	return nil
}

func needsCredentialRevocation(actor *workspacesv1alpha1.Actor) bool {
	return actor.Status.RunnerName != "" && actor.Annotations[actorCredentialRevokedAnnotation] == ""
}

func markCredentialRevoked(actor *workspacesv1alpha1.Actor) {
	if actor.Annotations == nil {
		actor.Annotations = make(map[string]string)
	}

	actor.Annotations[actorCredentialRevokedAnnotation] = annotationTrue
}

func (r *ActorReconciler) stopLiveRun(ctx context.Context, actor *workspacesv1alpha1.Actor) error {
	if actor.Status.RunID == "" || actor.Status.Phase.IsTerminal() {
		return nil
	}

	daemon, err := r.daemons.Dial(ctx, actor.Namespace)
	if err != nil {
		if errors.Is(err, errNeedyDaemonNotReady) {
			if !r.daemons.IsGone(ctx, actor.Namespace) {
				return reconcilex.RequeueAfter(needyDaemonPoll)
			}

			return nil
		}

		return err
	}

	defer func() {
		_ = daemon.Close()
	}()

	err = translateDaemonError(daemon.StopRunIfPresent(ctx, actor.Status.RunID))
	if err != nil {
		return err
	}

	logf.FromContext(ctx).Info("Stopped needy run of deleted Actor", "run", actor.Status.RunID)

	return nil
}

func (r *ActorReconciler) revoke(ctx context.Context, actor *workspacesv1alpha1.Actor) error {
	daemon, err := r.daemons.Dial(ctx, actor.Namespace)
	if err != nil {
		return err
	}

	defer func() {
		_ = daemon.Close()
	}()

	return translateDaemonError(daemon.RevokeCredentialIfPresent(ctx, actor.Status.RunnerName))
}
