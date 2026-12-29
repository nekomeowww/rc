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
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// JobCompletionTime is the Job's completion time, or the transition time of
// its terminal condition when Kubernetes records no completion time (a failed
// Job). It returns nil when neither is known.
func JobCompletionTime(job *batchv1.Job) *metav1.Time {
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

func TerminalJobOutcome(job *batchv1.Job) (metav1.ConditionStatus, string, string, bool) {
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

func JobFinished(job *batchv1.Job) bool {
	_, _, _, terminal := TerminalJobOutcome(job) //nolint:dogsled // only terminal state is checked here
	return terminal
}

// JobFailed reports whether job has recorded JobFailed=True.
func JobFailed(job *batchv1.Job) bool {
	failed := JobCondition(job, batchv1.JobFailed)
	return failed != nil && failed.Status == corev1.ConditionTrue
}
