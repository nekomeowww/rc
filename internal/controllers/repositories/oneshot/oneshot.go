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

// Package oneshot holds the phase steps that RepositorySync, RepositoryExec,
// and WorktreeExec share: each runs one Job at most once and records a
// terminal Succeeded condition that is never rewritten.
//
// The steps take the controller's *reconcilex.Pass, so this is controller
// code, not domain code. The Job outcome rules themselves are pure and live in
// internal/objects/repositories.
package oneshot

import (
	"errors"
	"fmt"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// ConditionSucceeded is the condition every one-shot request owns. Unknown
// means the request is waiting or running; True and False are terminal.
const ConditionSucceeded = "Succeeded"

// Reasons this package reports.
const (
	ReasonPending      = "Pending"
	ReasonJobScheduled = "JobScheduled"
	ReasonJobCreated   = "JobCreated"
	ReasonJobLost      = "JobLost"
	ReasonJobConflict  = "JobConflict"
	ReasonRunning      = "CommandRunning"
)

// Conditions is the condition set of a one-shot request. Ready mirrors
// Succeeded.
var Conditions = &reconcilex.ConditionSet{
	Ready:       "Ready",
	ReadyReason: "Succeeded",
	Types: []*reconcilex.ConditionType{
		{Name: ConditionSucceeded, CountsTowardReady: true},
	},
}

// Record points into the status fields of one request.
type Record struct {
	JobName     *string
	CompletedAt **metav1.Time
	Conditions  *[]metav1.Condition
}

// Terminal returns the recorded Succeeded condition when it is True or False.
func (r Record) Terminal() *metav1.Condition {
	condition := meta.FindStatusCondition(*r.Conditions, ConditionSucceeded)
	if condition == nil || condition.Status == metav1.ConditionUnknown {
		return nil
	}

	return condition
}

// Observe reports the recorded Succeeded condition, so a terminal result is
// kept as it is and a running request keeps its last reason.
func (r Record) Observe() reconcilex.Observation {
	condition := meta.FindStatusCondition(*r.Conditions, ConditionSucceeded)

	switch {
	case condition == nil:
		return reconcilex.Unknown(ReasonPending, "Request has not been accepted yet")
	case condition.Status == metav1.ConditionTrue:
		return reconcilex.Healthy(condition.Reason, "%s", condition.Message)
	case condition.Status == metav1.ConditionFalse:
		return reconcilex.Unhealthy(condition.Reason, "%s", condition.Message)
	default:
		return reconcilex.Unknown(condition.Reason, "%s", condition.Message)
	}
}

// Finish records completedAt once for a terminal result: completed when
// known, otherwise now. It never moves a recorded time.
func (r Record) Finish(completed *metav1.Time, now time.Time) {
	if *r.CompletedAt != nil {
		return
	}

	if completed != nil {
		*r.CompletedAt = completed.DeepCopy()
	} else {
		*r.CompletedAt = new(metav1.NewTime(now))
	}
}

// Backfill sets completedAt on a terminal result recorded before the field
// existed. The terminal transition time is when the result was recorded, so
// the retention clock does not restart.
func (r Record) Backfill() {
	if terminal := r.Terminal(); terminal != nil && *r.CompletedAt == nil {
		*r.CompletedAt = terminal.LastTransitionTime.DeepCopy()
	}
}

// JobState says what the cluster holds for a request's Job.
type JobState int

// Job states.
const (
	// JobAbsent means the request never scheduled a Job.
	JobAbsent JobState = iota
	// JobPresent means the request's own Job exists.
	JobPresent
	// JobLost means the recorded Job is gone before its result was recorded.
	JobLost
	// JobConflict means a Job with the name exists but another owner controls it.
	JobConflict
)

// FindJob reads the request's Job: the recorded name, or the request's own
// name when none is recorded. A recorded Job that the cache does not show is
// confirmed outside the cache before it is reported lost.
func FindJob[T client.Object](pass *reconcilex.Pass[T], recorded string) (*batchv1.Job, JobState, error) {
	name := recorded
	if name == "" {
		name = pass.Object().GetName()
	}

	key := client.ObjectKey{Namespace: pass.Object().GetNamespace(), Name: name}

	job, err := pass.Get[batchv1.Job](key)
	if err != nil {
		return nil, JobAbsent, err
	}

	if job == nil && recorded != "" {
		// NOTICE: reporting JobLost ends the request for good, and a cache
		// that has not seen a just-created Job yet must not cause that.
		job, err = pass.GetLive[batchv1.Job](key)
		if err != nil {
			return nil, JobAbsent, err
		}
	}

	switch {
	case job != nil && !metav1.IsControlledBy(job, pass.Object()):
		return job, JobConflict, nil
	case job != nil:
		return job, JobPresent, nil
	case recorded != "":
		return nil, JobLost, nil
	default:
		return nil, JobAbsent, nil
	}
}

// Schedule records job and creates it. See RecordJob and CreateJob.
func Schedule[T client.Object](pass *reconcilex.Pass[T], r Record, job *batchv1.Job, message string) error {
	err := RecordJob(pass, r, job.Name, message)
	if err != nil {
		return err
	}

	return CreateJob(pass, job)
}

// RecordJob records jobName as the request's Job, with a scheduled condition,
// and writes that record before the Job exists: a crash between the two then
// reports JobLost instead of running the command a second time.
func RecordJob[T client.Object](pass *reconcilex.Pass[T], r Record, jobName, message string) error {
	*r.JobName = jobName
	meta.SetStatusCondition(r.Conditions, metav1.Condition{
		Type:               ConditionSucceeded,
		Status:             metav1.ConditionUnknown,
		Reason:             ReasonJobScheduled,
		Message:            message,
		ObservedGeneration: pass.Generation(),
		LastTransitionTime: metav1.NewTime(pass.Now()),
	})

	// NOTICE: this write-ahead is the at-most-once record. Without it, a
	// crash after the Job ran and was cleaned up, but before status named it,
	// would let the next pass create the Job again.
	return pass.WriteAhead("scheduled Job " + jobName)
}

// CreateJob creates a recorded Job.
func CreateJob[T client.Object](pass *reconcilex.Pass[T], job *batchv1.Job) error {
	// NOTICE: creating the Job runs an arbitrary command, so confirm outside
	// the cache that no Job with the name exists.
	existing, err := pass.GetLive[batchv1.Job](client.ObjectKeyFromObject(job))
	if err != nil {
		return err
	}

	if existing != nil {
		return errors.New("job " + job.Name + " already exists")
	}

	return pass.Create(job)
}

// Outcome reports a Job's result. terminal is false while it still runs;
// completed is the Job's completion time when Kubernetes recorded one.
func Outcome(job *batchv1.Job) (reconcilex.Observation, *metav1.Time, bool) {
	status, reason, message, terminal := repoobj.TerminalJobOutcome(job)

	switch {
	case !terminal:
		return reconcilex.Unknown(ReasonRunning, "Command has not completed"), nil, false
	case status == metav1.ConditionTrue:
		return reconcilex.Healthy(reason, "%s", message), repoobj.JobCompletionTime(job), true
	default:
		return reconcilex.Unhealthy(reason, "%s", message), repoobj.JobCompletionTime(job), true
	}
}

// Expire deletes a terminal request once ttl has passed since it completed,
// and otherwise asks for a pass at that deadline.
func Expire[T client.Object](pass *reconcilex.Pass[T], r Record, ttl time.Duration) error {
	completed := *r.CompletedAt
	if completed == nil {
		if terminal := r.Terminal(); terminal != nil {
			completed = &terminal.LastTransitionTime
		}
	}

	if completed == nil {
		return nil
	}

	deadline := completed.Add(ttl)
	if pass.Now().Before(deadline) {
		// NOTICE: retention is a real deadline. completedAt is persisted, so a
		// manager restart does not move it.
		pass.RequeueAt(deadline)

		return nil
	}

	obj := pass.Object()
	uid := obj.GetUID()
	resourceVersion := obj.GetResourceVersion()
	policy := metav1.DeletePropagationBackground

	err := pass.Kube().Client().Delete(pass, obj, &client.DeleteOptions{
		PropagationPolicy: &policy,
		Preconditions:     &metav1.Preconditions{UID: &uid, ResourceVersion: &resourceVersion},
	})
	if client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("delete expired %s: %w", pass.Key(), err)
	}

	return nil
}
