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

package worktreeexecctrl

import (
	"fmt"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/oneshot"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// Reasons of the Succeeded condition that this controller adds to the ones
// of package oneshot.
const (
	reasonInvalidCommand     = "InvalidCommand"
	reasonWorktreeNotReady   = "WorktreeNotReady"
	reasonWaitingForWorktree = "WaitingForWorktree"
)

// SucceededPhase owns Succeeded: it admits the writer, runs the command Job once,
// and stops it when the writer is lost.
type SucceededPhase struct {
	runnerImage string
}

// NewSucceededPhaseParams are the dependencies of SucceededPhase.
type NewSucceededPhaseParams struct {
	// RunnerImage runs the command.
	RunnerImage string
}

// NewSucceededPhase returns the constructor of SucceededPhase.
func NewSucceededPhase() func(params NewSucceededPhaseParams) (*SucceededPhase, error) {
	return func(params NewSucceededPhaseParams) (*SucceededPhase, error) {
		return &SucceededPhase{
			runnerImage: params.RunnerImage,
		}, nil
	}
}

// Observe reports the recorded result.
func (p *SucceededPhase) Observe(req *pass) (reconcilex.Observation, error) {
	return req.record.Observe(), nil
}

// Act reflects the Job of an accepted exec, stops it when its writer is lost,
// or admits the writer and creates the Job. A terminal result is never
// rewritten.
func (p *SucceededPhase) Act(req *pass) (reconcilex.Observation, error) {
	if req.record.Terminal() != nil {
		req.record.Backfill()
		return reconcilex.Observation{}, nil
	}

	exec := req.Object()
	if len(exec.Spec.Command) == 0 || exec.Spec.Command[0] == "" {
		req.record.Finish(nil, req.Now())
		return reconcilex.Unhealthy(reasonInvalidCommand, "Command must contain a non-empty executable"), nil
	}

	job, state, err := oneshot.FindJob(req.Pass, exec.Status.JobName)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	switch state {
	case oneshot.JobPresent:
		return reflectJob(req, job)
	case oneshot.JobLost:
		return finishLost(req)
	case oneshot.JobConflict:
		req.record.Finish(nil, req.Now())
		return reconcilex.Unhealthy(oneshot.ReasonJobConflict, "A Job with this request name already exists"), nil
	default:
		return p.start(req)
	}
}

// reflectJob records a finished Job's result, and stops a running Job whose
// writer can no longer be shown to hold the Worktree.
func reflectJob(req *pass, job *batchv1.Job) (reconcilex.Observation, error) {
	if _, _, stopping := repoobj.WorktreeExecStoppingFailure(recorded(req)); stopping {
		// The Job's deletion event, then its absence, finish the exec as lost.
		return reconcilex.Observation{}, oneshot.StopJob(req.Pass, job)
	}

	if outcome, completed, terminal := oneshot.Outcome(job); terminal {
		err := release(req)
		if err != nil {
			return reconcilex.Observation{}, err
		}

		req.record.Finish(completed, req.Now())

		return outcome, nil
	}

	// NOTICE: stopping a running command cannot be undone, so a cache that
	// lags the Worktree must not cause it.
	worktree, _, message, err := confirmUsable(req, true)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if worktree == nil {
		return stop(req, job, repositoriesv1alpha1.WorktreeExecReasonStoppingAfterWorktreeUnavailable, message)
	}

	if !worktreeobj.Holds(worktree, req.holder) {
		// NOTICE: the cache does not show the holder. Admit reads the
		// Worktree outside the cache and restores a holder that is missing,
		// so a running command never writes without one.
		result, err := req.access().Admit(req, worktree, req.Object(), req.holder)
		if err != nil {
			return stop(req, job, repositoriesv1alpha1.WorktreeExecReasonStoppingAfterWriterVerificationFailed, fmt.Sprintf("Worktree writer could not be verified: %v", err))
		}

		if !result.Admitted && !result.Held {
			return stop(req, job, repositoriesv1alpha1.WorktreeExecReasonStoppingAfterWriterLost, "Worktree is held by another writer")
		}
	}

	return reconcilex.Unknown(oneshot.ReasonRunning, "Command has not completed"), nil
}

// stop deletes a running Job whose writer is lost and records the stopping
// reason, so the exec finishes with its FinalReason once the Job is gone.
func stop(req *pass, job *batchv1.Job, reason repositoriesv1alpha1.WorktreeExecReason, message string) (reconcilex.Observation, error) {
	err := oneshot.StopJob(req.Pass, job)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	return reconcilex.Unknown(reason, "%s", message), nil
}

// finishLost stops the Pods of a Job that disappeared, then releases the
// writer and fails the exec. Pods that still run may still write.
func finishLost(req *pass) (reconcilex.Observation, error) {
	stopped, err := stopLostJobPods(req)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if !stopped {
		return reconcilex.Unknown(repositoriesv1alpha1.WorktreeExecReasonStoppingAfterJobLost, "Command Job disappeared; waiting for its Pods to stop"), nil
	}

	err = release(req)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	req.record.Finish(nil, req.Now())

	if reason, message, stopping := repoobj.WorktreeExecStoppingFailure(recorded(req)); stopping {
		return reconcilex.Unhealthy(reason, "%s", message), nil
	}

	return reconcilex.Unhealthy(oneshot.ReasonJobLost, "Command Job disappeared before its terminal result was recorded"), nil
}

// stopLostJobPods deletes the Pods of the lost Job and reports whether none
// remain. The exec UID label tells them apart from the Pods of another Job
// with the same name.
func stopLostJobPods(req *pass) (bool, error) {
	selector := []client.ListOption{
		client.InNamespace(req.Object().Namespace),
		client.MatchingLabels{
			batchv1.JobNameLabel:         req.Object().Status.JobName,
			repoobj.WorktreeExecUIDLabel: string(req.Object().UID),
		},
	}

	pods, err := req.List[corev1.PodList](selector...)
	if err != nil {
		return false, err
	}

	if len(pods.Items) == 0 {
		// NOTICE: releasing the writer lets another writer in, so confirm
		// outside the cache that no Pod of the lost Job is left.
		pods, err = req.ListLive[corev1.PodList](selector...)
		if err != nil {
			return false, err
		}
	}

	for index := range pods.Items {
		err := req.Delete(&pods.Items[index])
		if err != nil {
			return false, fmt.Errorf("stop Pod %s of lost Job: %w", pods.Items[index].Name, err)
		}
	}

	return len(pods.Items) == 0, nil
}

// start admits the exec as the Worktree's writer and creates the Job.
// Admission compares and swaps against the deletion fence, so a Close that
// commits first refuses this exec, and an admitted exec keeps cleanup
// waiting.
func (p *SucceededPhase) start(req *pass) (reconcilex.Observation, error) {
	// NOTICE: an unavailable Worktree fails the exec for good, so a cache
	// that has not seen a new Worktree yet must not cause it.
	worktree, reason, message, err := confirmUsable(req, false)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if worktree == nil {
		if reason == reasonWorktreeNotReady {
			return reconcilex.Unknown(reason, "%s", message), nil
		}

		req.record.Finish(nil, req.Now())

		return reconcilex.Unhealthy(reason, "%s", message), nil
	}

	// Own the exec from the Worktree even for manifests applied without
	// rcctl, so deleting the Worktree garbage-collects the exec and its Job
	// before volume protection can stall the deletion.
	err = ensureOwner(req, worktree)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if !worktreeobj.Holds(worktree, req.holder) {
		result, err := req.access().Admit(req, worktree, req.Object(), req.holder)
		if err != nil {
			return reconcilex.Observation{}, fmt.Errorf("admit Worktree writer: %w", err)
		}

		if !result.Admitted && !result.Held {
			return reconcilex.Unknown(reasonWaitingForWorktree, "Another runtime or exec is using the Worktree"), nil
		}
	}

	// NOTICE: the Job writes the volume of this Worktree incarnation, so
	// confirm outside the cache that it is still the one admission saw.
	current, err := req.GetLive[repositoriesv1alpha1.Worktree](client.ObjectKeyFromObject(worktree))
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if current, _, _ = usable(current); current == nil || current.UID != worktree.UID {
		err := release(req)
		if err != nil {
			return reconcilex.Observation{}, err
		}

		req.record.Finish(nil, req.Now())

		return reconcilex.Unhealthy(repositoriesv1alpha1.WorktreeExecReasonWorktreeUnavailable, "Worktree changed or closed after admitting its writer"), nil
	}

	job := repoobj.BuildWorktreeExecJob(req.Object(), current, p.runnerImage)

	err = oneshot.Schedule(req.Pass, req.record, job, "Command Job is scheduled for creation")
	if err != nil {
		return reconcilex.Observation{}, err
	}

	logf.FromContext(req).Info("Created Worktree Exec Job", "name", job.Name, "worktree", current.Name)

	return reconcilex.Unknown(oneshot.ReasonJobCreated, "Command Job was created"), nil
}

// confirmUsable reports whether the cached Worktree is usable, and confirms
// outside the cache before it reports a Worktree unusable for good. With
// notReady, a Worktree that is only not ready is confirmed too.
func confirmUsable(req *pass, notReady bool) (*repositoriesv1alpha1.Worktree, string, string, error) {
	worktree, reason, message := usable(req.worktree)
	if worktree != nil || (reason == reasonWorktreeNotReady && !notReady) {
		return worktree, reason, message, nil
	}

	live, err := req.GetLive[repositoriesv1alpha1.Worktree](client.ObjectKey{Namespace: req.Object().Namespace, Name: req.Object().Spec.WorktreeRef.Name})
	if err != nil {
		return nil, "", "", err
	}

	worktree, reason, message = usable(live)

	return worktree, reason, message, nil
}

// usable returns worktree when an exec may write it, or the reason and
// message that say why not. A not-ready Worktree may still become ready.
func usable(worktree *repositoriesv1alpha1.Worktree) (*repositoriesv1alpha1.Worktree, string, string) {
	switch {
	case worktree == nil:
		return nil, string(repositoriesv1alpha1.WorktreeExecReasonWorktreeUnavailable), "referenced Worktree does not exist"
	case worktreeobj.MountsClosed(worktree):
		return nil, string(repositoriesv1alpha1.WorktreeExecReasonWorktreeUnavailable), "referenced Worktree is being deleted"
	case !worktreeobj.ReadyAtCurrentGeneration(worktree) || worktree.Status.VolumeClaimName == "":
		return nil, reasonWorktreeNotReady, "referenced Worktree is not ready"
	default:
		return worktree, "", ""
	}
}

func recorded(req *pass) *metav1.Condition {
	return meta.FindStatusCondition(req.Object().Status.Conditions, oneshot.ConditionSucceeded)
}

func ensureOwner(req *pass, worktree *repositoriesv1alpha1.Worktree) error {
	for _, owner := range req.Object().OwnerReferences {
		if owner.UID == worktree.UID {
			return nil
		}
	}

	var setErr error

	err := req.PatchObject(func(exec *repositoriesv1alpha1.WorktreeExec) {
		setErr = controllerutil.SetOwnerReference(worktree, exec, req.Kube().Scheme())
	})
	if setErr != nil {
		return fmt.Errorf("set owner reference to Worktree %s: %w", worktree.Name, setErr)
	}

	return err
}
