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

package actorctrl

import (
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	needyobj "github.com/nekomeowww/rc/internal/objects/workspaces/needy"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// cleanUp ends what an ended Actor still holds: its executor leases, its
// bridge Pods, its runner Pod, then the runner credential, then the Actor
// itself after spec.deleteAfterCompleted. The credential is revoked only
// after the runner Pod has ended, because an ephemeral runner whose
// credential is refused exits with an error.
func (s *pass) cleanUp() (reconcilex.Observation, error) {
	if !s.ended() {
		return reconcilex.Observation{}, nil
	}

	err := s.releaseExecutorLeases()
	if err != nil {
		return reconcilex.Observation{}, err
	}

	err = s.deleteBridgePods()
	if err != nil {
		return reconcilex.Observation{}, err
	}

	podEnded, err := s.endRunnerPod()
	if err != nil || !podEnded {
		return reconcilex.Observation{}, err
	}

	revoked, err := s.revokeCredential()
	if err != nil || !revoked {
		return reconcilex.Observation{}, err
	}

	return reconcilex.Observation{}, s.deleteWhenExpired()
}

// deleteBridgePods deletes the bridge Pods that this Actor controls.
func (s *pass) deleteBridgePods() error {
	for _, pod := range s.bridgePods {
		if pod == nil || pod.DeletionTimestamp != nil || !metav1.IsControlledBy(pod, s.Object()) {
			continue
		}

		err := s.Delete(pod)
		if err != nil {
			return fmt.Errorf("delete bridge Pod %s: %w", pod.Name, err)
		}
	}

	return nil
}

// endRunnerPod reports whether the runner Pod has ended. A Pod that outlives
// its run by podLinger is deleted; its deletion event starts the next pass.
func (s *pass) endRunnerPod() (bool, error) {
	pod := s.runnerPod

	switch {
	case pod == nil,
		!metav1.IsControlledBy(pod, s.Object()),
		pod.Status.Phase == corev1.PodSucceeded,
		pod.Status.Phase == corev1.PodFailed:
		return true, nil
	case pod.DeletionTimestamp != nil:
		return false, nil
	}

	completed := s.Object().Status.CompletedAt
	if completed != nil && s.Now().Before(completed.Add(podLinger)) {
		// NOTICE: deadline. An ephemeral runner exits on its own when the
		// actor ends; it is deleted only if it lingers past podLinger.
		s.RequeueAt(completed.Add(podLinger))

		return false, nil
	}

	err := s.Delete(pod)
	if err != nil {
		return false, fmt.Errorf("delete runner Pod %s: %w", pod.Name, err)
	}

	return false, nil
}

// revokeCredential revokes the runner's credential once and records that on
// the Actor. It reports whether the credential is revoked.
func (s *pass) revokeCredential() (bool, error) {
	actor := s.Object()
	if !needyobj.ActorNeedsCredentialRevocation(actor) {
		return true, nil
	}

	daemon, err := s.daemon()
	if errors.Is(err, errDaemonNotReady) {
		// The daemon Deployment watch starts the next pass.
		return false, nil
	}

	if err != nil {
		return false, err
	}

	err = daemon.RevokeCredentialIfPresent(s, actor.Status.RunnerName)
	if err != nil {
		_, err = s.daemonError(err)
		return false, err
	}

	err = s.PatchObject(func(a *workspacesv1alpha1.Actor) {
		if a.Annotations == nil {
			a.Annotations = make(map[string]string)
		}

		a.Annotations[needyobj.AnnotationCredentialRevoked] = "true"
	})
	if err != nil {
		return false, err
	}

	logf.FromContext(s).Info("Revoked needy actor runner credential", "runner", actor.Status.RunnerName)

	return true, nil
}

// deleteWhenExpired deletes the Actor spec.deleteAfterCompleted after it
// ended.
func (s *pass) deleteWhenExpired() error {
	actor := s.Object()

	after := actor.Spec.DeleteAfterCompleted
	if after == nil || actor.Status.CompletedAt == nil {
		return nil
	}

	deadline := actor.Status.CompletedAt.Add(after.Duration)
	if s.Now().Before(deadline) {
		// NOTICE: deadline. spec.deleteAfterCompleted keeps an ended Actor
		// readable for that long.
		s.RequeueAt(deadline)

		return nil
	}

	logf.FromContext(s).Info("Deleting completed Actor")

	err := client.IgnoreNotFound(s.Kube().Client().Delete(s, actor, client.Preconditions{UID: &actor.UID}))
	if err != nil {
		return fmt.Errorf("delete completed Actor %s: %w", actor.Name, err)
	}

	return nil
}

// finalize stops a live run, deletes the bridge Pods, revokes the runner
// credential, and releases the executor leases before the Actor goes away. A
// namespace whose daemon Deployment is gone has nothing left to stop.
func (r *Reconciler) finalize(base *reconcilex.Pass[*workspacesv1alpha1.Actor]) (bool, error) {
	state, err := r.newPass(base)
	if err != nil {
		return false, err
	}

	stopped, err := state.stopRunOfDeleted()
	if err != nil || !stopped {
		return false, err
	}

	err = state.deleteBridgePods()
	if err != nil {
		return false, err
	}

	if needyobj.ActorNeedsCredentialRevocation(base.Object()) && state.deployment != nil {
		daemon, err := state.daemon()
		if errors.Is(err, errDaemonNotReady) {
			// The daemon Deployment watch starts the next pass.
			return false, nil
		}

		if err != nil {
			return false, err
		}

		err = daemon.RevokeCredentialIfPresent(state, base.Object().Status.RunnerName)
		if err != nil {
			_, err = state.daemonError(err)
			return false, err
		}
	}

	err = state.releaseExecutorLeases()
	if err != nil {
		return false, err
	}

	return true, nil
}

// stopRunOfDeleted stops the live run of a deleted Actor. It reports whether
// nothing is left to stop.
func (s *pass) stopRunOfDeleted() (bool, error) {
	actor := s.Object()
	if !s.started() || s.ended() || s.deployment == nil {
		return true, nil
	}

	daemon, err := s.daemon()
	if errors.Is(err, errDaemonNotReady) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	err = daemon.StopRunIfPresent(s, actor.Status.RunID)
	if err != nil {
		_, err = s.daemonError(err)
		return false, err
	}

	logf.FromContext(s).Info("Stopped needy run of deleted Actor", "run", actor.Status.RunID)

	return true, nil
}
