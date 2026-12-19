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
	"context"
	"fmt"

	batchv1 "k8s.io/api/batch/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

type oneShotJobState int

type oneShotStatusAdapter[T client.Object] struct {
	newObject func() T
	status    func(T) (string, []metav1.Condition)
	apply     func(T, string, []metav1.Condition)
	// completedAt returns the address of the status completion time.
	completedAt   func(T) **metav1.Time
	conditionType string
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
