// Copyright 2026.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package repositories

import (
	"cmp"
	"context"
	"fmt"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	defaultOneShotRequeueAfter     = 2 * time.Second
	defaultOneShotJobLostMessage   = "Command Job disappeared before its terminal result was recorded"
	defaultOneShotJobConflictMsg   = "A Job with the requested name already exists"
	defaultOneShotScheduledMessage = "Command Job is scheduled for creation"
	defaultOneShotOwnerErrPrefix   = "set controller reference"
	defaultOneShotCreateErrPrefix  = "create one-shot Job"
)

type oneShotJobState int

type oneShotStatusAdapter[T client.Object] struct {
	newObject func() T
	status    func(T) (string, []metav1.Condition)
	apply     func(T, string, []metav1.Condition)
	// completedAt returns the address of the status completion time.
	completedAt   func(T) **metav1.Time
	conditionType string
	resourceKind  string
}

type oneShotPreparedJob[T client.Object] struct {
	job *batchv1.Job
	// mutateScheduled updates additional status fields atomically with JobScheduled.
	mutateScheduled func(T)
	// beforeCreate runs after JobScheduled is persisted and before Create(job).
	beforeCreate func(ctx context.Context) error
	// onPrepareError runs if SetControllerReference or JobScheduled persistence fails.
	onPrepareError func(ctx context.Context)
	// afterCreate runs after Create(job) succeeds. Defaults to recording JobCreated.
	afterCreate func(ctx context.Context, obj T, job *batchv1.Job) (ctrl.Result, error)
}

// oneShotJobRunner owns the shared at-most-once Job lifecycle state machine
// (completedAt backfill, terminal/deletion release, retention expiry,
// finalizer management, Job observation, JobLost/JobConflict handling, and
// JobScheduled -> Create -> JobCreated sequencing).
type oneShotJobRunner[T client.Object] struct {
	client    client.Client
	apiReader client.Reader
	scheme    *runtime.Scheme
	status    oneShotStatusAdapter[T]

	finalizer        string
	requeueAfter     time.Duration
	observeErrPrefix string
	ownerErrPrefix   string
	createErrPrefix  string
	jobLostMessage   string
	jobConflictMsg   string
	scheduledMessage string

	retentionTTL  func(T) time.Duration
	beforeRelease func(ctx context.Context, obj T, terminal *metav1.Condition) error
	release       func(ctx context.Context, obj T) (bool, error)
	preObserve    func(ctx context.Context, obj T) (ctrl.Result, bool, error)
	onJobPresent  func(ctx context.Context, obj T, cond *metav1.Condition, job *batchv1.Job) (ctrl.Result, error)
	onJobLost     func(ctx context.Context, obj T, cond *metav1.Condition) (ctrl.Result, error)
	prepareCreate func(ctx context.Context, obj T) (oneShotPreparedJob[T], ctrl.Result, error)
}

func (r oneShotJobRunner[T]) reader() client.Reader {
	if r.apiReader != nil {
		return r.apiReader
	}

	return r.client
}

func (r oneShotJobRunner[T]) requeueInterval() time.Duration {
	return cmp.Or(r.requeueAfter, defaultOneShotRequeueAfter)
}

func (r oneShotJobRunner[T]) reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	// Request status and Job existence must reflect completed API writes, not
	// informer delivery order. This preserves at-most-once execution.
	reader := r.reader()
	obj := r.status.newObject()

	err := reader.Get(ctx, req.NamespacedName, obj)
	if err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	recordedJobName, conds := r.status.status(obj)
	condition := meta.FindStatusCondition(conds, r.status.conditionType)
	isTerminal := condition != nil && condition.Status != metav1.ConditionUnknown
	deleting := !obj.GetDeletionTimestamp().IsZero()

	if isTerminal || (r.finalizer != "" && deleting) {
		return r.handleTerminalOrDeleting(ctx, req.NamespacedName, obj, condition, isTerminal, deleting)
	}

	if r.finalizer != "" {
		_, err = reconcilex.EnsureFinalizer(ctx, r.client, obj, r.finalizer)
		if err != nil {
			return ctrl.Result{}, err
		}
	}

	if r.preObserve != nil {
		result, handled, err := r.preObserve(ctx, obj)
		if handled || err != nil {
			return result, err
		}
	}

	job, jobState, err := observeOneShotJob(ctx, reader, obj, recordedJobName)
	if err != nil {
		if r.observeErrPrefix != "" {
			return ctrl.Result{}, fmt.Errorf("%s: %w", r.observeErrPrefix, err)
		}

		return ctrl.Result{}, err
	}

	switch jobState {
	case oneShotJobPresent:
		if r.onJobPresent != nil {
			return r.onJobPresent(ctx, obj, condition, job)
		}

		return ctrl.Result{}, r.reflectJobStatus(ctx, obj, job)
	case oneShotJobLost:
		if r.onJobLost != nil {
			return r.onJobLost(ctx, obj, condition)
		}

		msg := cmp.Or(r.jobLostMessage, defaultOneShotJobLostMessage)

		return ctrl.Result{}, r.status.set(ctx, r.client, client.ObjectKeyFromObject(obj), metav1.ConditionFalse, "JobLost", msg, recordedJobName)
	case oneShotJobConflict:
		msg := cmp.Or(r.jobConflictMsg, defaultOneShotJobConflictMsg)

		return ctrl.Result{}, r.status.set(ctx, r.client, client.ObjectKeyFromObject(obj), metav1.ConditionFalse, "JobConflict", msg, "")
	case oneShotJobAbsent:
		return r.createJob(ctx, obj)
	}

	return ctrl.Result{}, nil
}

func (r oneShotJobRunner[T]) handleTerminalOrDeleting(
	ctx context.Context,
	key client.ObjectKey,
	obj T,
	condition *metav1.Condition,
	isTerminal bool,
	deleting bool,
) (ctrl.Result, error) {
	if isTerminal && *r.status.completedAt(obj) == nil {
		err := r.status.backfillCompletedAt(ctx, r.client, key)
		if err != nil {
			return ctrl.Result{}, err
		}

		// Re-read so subsequent finalizer removal or retention deletion uses
		// the updated ResourceVersion.
		err = r.reader().Get(ctx, key, obj)
		if err != nil {
			return ctrl.Result{}, client.IgnoreNotFound(err)
		}

		_, conds := r.status.status(obj)
		condition = meta.FindStatusCondition(conds, r.status.conditionType)
	}

	if r.beforeRelease != nil {
		err := r.beforeRelease(ctx, obj, condition)
		if err != nil {
			return ctrl.Result{}, err
		}
	}

	if r.release != nil {
		done, err := r.release(ctx, obj)
		if err != nil {
			return ctrl.Result{}, err
		}

		if !done {
			return ctrl.Result{RequeueAfter: r.requeueInterval()}, nil
		}
	}

	if deleting || r.retentionTTL == nil {
		return ctrl.Result{}, nil
	}

	return r.expire(ctx, obj, condition)
}

func (r oneShotJobRunner[T]) createJob(ctx context.Context, obj T) (ctrl.Result, error) {
	prepared, result, err := r.prepareCreate(ctx, obj)
	if err != nil || prepared.job == nil {
		return result, err
	}

	job := prepared.job

	err = controllerutil.SetControllerReference(obj, job, r.scheme)
	if err != nil {
		if prepared.onPrepareError != nil {
			prepared.onPrepareError(ctx)
		}

		return ctrl.Result{}, fmt.Errorf("%s: %w", cmp.Or(r.ownerErrPrefix, defaultOneShotOwnerErrPrefix), err)
	}

	scheduledMsg := cmp.Or(r.scheduledMessage, defaultOneShotScheduledMessage)

	err = r.status.setWith(ctx, r.client, client.ObjectKeyFromObject(obj), metav1.ConditionUnknown, "JobScheduled", scheduledMsg, job.Name, nil, prepared.mutateScheduled)
	if err != nil {
		if prepared.onPrepareError != nil {
			prepared.onPrepareError(ctx)
		}

		return ctrl.Result{}, err
	}

	if prepared.beforeCreate != nil {
		err = prepared.beforeCreate(ctx)
		if err != nil {
			return ctrl.Result{}, err
		}
	}

	err = r.client.Create(ctx, job)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("%s: %w", cmp.Or(r.createErrPrefix, defaultOneShotCreateErrPrefix), err)
	}

	if prepared.afterCreate != nil {
		return prepared.afterCreate(ctx, obj, job)
	}

	return ctrl.Result{}, r.status.set(ctx, r.client, client.ObjectKeyFromObject(obj), metav1.ConditionUnknown, "JobCreated", "Command Job was created", job.Name)
}

func (r oneShotJobRunner[T]) reflectJobStatus(ctx context.Context, obj T, job *batchv1.Job) error {
	if status, reason, message, terminal := terminalJobOutcome(job); terminal {
		return r.status.setAt(ctx, r.client, client.ObjectKeyFromObject(obj), status, reason, message, job.Name, jobCompletionTime(job))
	}

	return r.status.set(ctx, r.client, client.ObjectKeyFromObject(obj), metav1.ConditionUnknown, "CommandRunning", "Command has not completed", job.Name)
}

// expire runs only after the terminal result is recorded and consumers stop.
// RequeueAfter restores the deadline on reconciliation, including after restart.
func (r oneShotJobRunner[T]) expire(ctx context.Context, obj T, terminal *metav1.Condition) (ctrl.Result, error) {
	completed := *r.status.completedAt(obj)
	if completed == nil && terminal != nil {
		// Failures recorded before completion timestamps were added still have a
		// persisted terminal transition time. Never restart their retention clock.
		completed = &terminal.LastTransitionTime
	}

	if completed == nil {
		return ctrl.Result{}, nil
	}

	ttl := r.retentionTTL(obj)
	if remaining := time.Until(completed.Add(ttl)); remaining > 0 {
		return ctrl.Result{RequeueAfter: remaining}, nil
	}

	policy := metav1.DeletePropagationBackground
	uid := obj.GetUID()
	rv := obj.GetResourceVersion()
	err := r.client.Delete(ctx, obj, &client.DeleteOptions{
		PropagationPolicy: &policy,
		Preconditions:     &metav1.Preconditions{UID: &uid, ResourceVersion: &rv},
	})

	return ctrl.Result{}, client.IgnoreNotFound(err)
}

const (
	oneShotJobAbsent oneShotJobState = iota
	oneShotJobPresent
	oneShotJobLost
	oneShotJobConflict
)

// observeOneShotJob distinguishes a command that has never been scheduled from
// one whose recorded Job disappeared. Recreating the latter could repeat an
// arbitrary side effect, so callers must terminate it as JobLost.
func observeOneShotJob(
	ctx context.Context,
	kubeClient client.Reader,
	owner client.Object,
	recordedJobName string,
) (*batchv1.Job, oneShotJobState, error) {
	jobName := recordedJobName
	if jobName == "" {
		jobName = owner.GetName()
	}

	job := new(batchv1.Job)

	err := kubeClient.Get(ctx, client.ObjectKey{Name: jobName, Namespace: owner.GetNamespace()}, job)
	if err == nil {
		if !metav1.IsControlledBy(job, owner) {
			return job, oneShotJobConflict, nil
		}

		return job, oneShotJobPresent, nil
	}

	if !apierrors.IsNotFound(err) {
		return nil, oneShotJobAbsent, fmt.Errorf("get command Job: %w", err)
	}

	if recordedJobName != "" {
		return nil, oneShotJobLost, nil
	}

	return nil, oneShotJobAbsent, nil
}

func (a oneShotStatusAdapter[T]) set(
	ctx context.Context,
	kubeClient client.Client,
	key client.ObjectKey,
	status metav1.ConditionStatus,
	reason string,
	message string,
	jobName string,
) error {
	return a.setAt(ctx, kubeClient, key, status, reason, message, jobName, nil)
}

// setAt records the Succeeded condition. A terminal status also records
// completedAt once: completed when known, otherwise the time of this write.
// A terminal condition is never rewritten.
func (a oneShotStatusAdapter[T]) setAt(
	ctx context.Context,
	kubeClient client.Client,
	key client.ObjectKey,
	status metav1.ConditionStatus,
	reason string,
	message string,
	jobName string,
	completed *metav1.Time,
) error {
	return a.setWith(ctx, kubeClient, key, status, reason, message, jobName, completed, nil)
}

func (a oneShotStatusAdapter[T]) setWith(
	ctx context.Context,
	kubeClient client.Client,
	key client.ObjectKey,
	status metav1.ConditionStatus,
	reason string,
	message string,
	jobName string,
	completed *metav1.Time,
	mutate func(T),
) error {
	return reconcilex.PatchStatusOnConflict(
		ctx,
		kubeClient,
		kubeClient.Status(),
		key,
		a.newObject,
		func(current T) (bool, error) {
			_, currentConditions := a.status(current)
			if condition := meta.FindStatusCondition(currentConditions, a.conditionType); condition != nil && condition.Status != metav1.ConditionUnknown {
				return false, nil
			}

			before := current.DeepCopyObject()

			conds := append([]metav1.Condition(nil), currentConditions...)
			conditions.Set(&conds, current.GetGeneration(), a.conditionType, status, reason, message)
			a.apply(current, jobName, conds)

			if mutate != nil {
				mutate(current)
			}

			completedAt := a.completedAt(current)
			if status != metav1.ConditionUnknown && *completedAt == nil {
				if completed != nil {
					*completedAt = completed.DeepCopy()
				} else {
					now := metav1.Now()
					*completedAt = &now
				}
			}

			return !equality.Semantic.DeepEqual(before, current), nil
		},
		reconcilex.WithOptimisticLock(),
	)
}

// backfillCompletedAt sets completedAt once on a result recorded before the
// field existed. The terminal condition's transition time is that result's
// recording time, so the retention clock does not restart.
func (a oneShotStatusAdapter[T]) backfillCompletedAt(ctx context.Context, kubeClient client.Client, key client.ObjectKey) error {
	return reconcilex.PatchStatusOnConflict(
		ctx,
		kubeClient,
		kubeClient.Status(),
		key,
		a.newObject,
		func(current T) (bool, error) {
			_, conds := a.status(current)
			condition := meta.FindStatusCondition(conds, a.conditionType)
			completedAt := a.completedAt(current)

			if condition == nil || condition.Status == metav1.ConditionUnknown || *completedAt != nil {
				return false, nil
			}

			*completedAt = condition.LastTransitionTime.DeepCopy()

			return true, nil
		},
		reconcilex.WithOptimisticLock(),
	)
}

// jobCompletionTime is the Job's completion time, or the transition time of
// its terminal condition when Kubernetes records no completion time (a failed
// Job). It returns nil when neither is known.
func jobCompletionTime(job *batchv1.Job) *metav1.Time {
	if job.Status.CompletionTime != nil {
		return job.Status.CompletionTime
	}

	for _, condition := range job.Status.Conditions {
		if condition.Status == corev1.ConditionTrue && (condition.Type == batchv1.JobComplete || condition.Type == batchv1.JobFailed) && !condition.LastTransitionTime.IsZero() {
			return &condition.LastTransitionTime
		}
	}

	return nil
}

func terminalJobOutcome(job *batchv1.Job) (metav1.ConditionStatus, string, string, bool) {
	for _, condition := range job.Status.Conditions {
		if condition.Status != corev1.ConditionTrue {
			continue
		}

		switch condition.Type {
		case batchv1.JobComplete:
			return metav1.ConditionTrue, "CommandSucceeded", "Command completed successfully", true
		case batchv1.JobFailed:
			message := condition.Message
			if message == "" {
				message = "Command failed"
			}

			return metav1.ConditionFalse, "CommandFailed", message, true
		default:
		}
	}

	return metav1.ConditionUnknown, "", "", false
}

func jobFinished(job *batchv1.Job) bool {
	_, _, _, terminal := terminalJobOutcome(job) //nolint:dogsled // only terminal state is checked here
	return terminal
}
