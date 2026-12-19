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

package repositories

import (
	"context"
	"errors"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	batchv1 "k8s.io/api/batch/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories/v1alpha1"
	repositoryaccess "github.com/nekomeowww/rc/internal/repositoryaccess"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

var repositoryExecStatus = oneShotStatusAdapter[*repositoriesv1alpha1.RepositoryExec]{
	newObject: func() *repositoriesv1alpha1.RepositoryExec { return new(repositoriesv1alpha1.RepositoryExec) },
	status: func(exec *repositoriesv1alpha1.RepositoryExec) (string, []metav1.Condition) {
		return exec.Status.JobName, exec.Status.Conditions
	},
	apply: func(exec *repositoriesv1alpha1.RepositoryExec, jobName string, conditions []metav1.Condition) {
		exec.Status.JobName = jobName
		exec.Status.Conditions = conditions
	},
	completedAt:   func(exec *repositoriesv1alpha1.RepositoryExec) **metav1.Time { return &exec.Status.CompletedAt },
	conditionType: repositoriesv1alpha1.RepositoryExecConditionSucceeded,
}

// RepositoryExecReconciler reconciles a RepositoryExec object.
type RepositoryExecReconciler struct {
	client.Client

	// APIReader is required. It bypasses the informer cache; SetupWithManager
	// sets it from the manager.
	APIReader   client.Reader
	Scheme      *runtime.Scheme
	RunnerImage string
}

// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositoryexecs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositoryexecs/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositoryexecs/finalizers,verbs=update
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositories,verbs=get;list;watch
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch;create;delete

// Reconcile runs one exact argv against a Repository parent volume. Execs for
// the same Repository are serialized because the parent has one writer.
func (r *RepositoryExecReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return reconcilex.ResultFromError(r.reconcile(ctx, req))
}

// SetupWithManager sets up the controller with the Manager.
func (r *RepositoryExecReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.APIReader = mgr.GetAPIReader()
	if r.RunnerImage == "" {
		return errors.New("repository exec runner image must not be empty")
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&repositoriesv1alpha1.RepositoryExec{}).
		Owns(&batchv1.Job{}).
		Named("repositories-repositoryexec").
		Complete(r)
}

//nolint:gocyclo // Keep admission, durable scheduling and recovery in execution order.
func (r *RepositoryExecReconciler) reconcile(ctx context.Context, req ctrl.Request) error {
	// Read both checkpoints and Jobs live. Informer delivery order cannot
	// distinguish a delayed creation from a lost command.
	key := req.NamespacedName
	exec := new(repositoriesv1alpha1.RepositoryExec)
	err := r.APIReader.Get(ctx, key, exec)
	if err != nil {
		return client.IgnoreNotFound(err)
	}

	condition := meta.FindStatusCondition(exec.Status.Conditions, repositoryExecStatus.conditionType)
	terminal := condition != nil && condition.Status != metav1.ConditionUnknown

	deleting := !exec.DeletionTimestamp.IsZero()
	repositoryKey := client.ObjectKey{Name: exec.Spec.RepositoryRef.Name, Namespace: exec.Namespace}
	holder := repositoryaccess.Holder(repositoryaccess.KindRepositoryExec, exec, repositoryaccess.Write)
	gate := repositoryaccess.Gate{Client: r.Client, Reader: r.APIReader}
	if terminal || deleting { //nolint:nestif // Drain the Job and Pods before releasing the parent and finalizer.
		if terminal && exec.Status.CompletedAt == nil {
			err = repositoryExecStatus.backfillCompletedAt(ctx, r.Client, key)
			if err != nil {
				return err
			}

			err = r.APIReader.Get(ctx, key, exec)
			if err != nil {
				return client.IgnoreNotFound(err)
			}
		}

		if jobName := exec.Status.JobName; jobName != "" {
			job, state, err := observeOneShotJob(ctx, r.APIReader, exec, jobName)
			if err != nil {
				return err
			}
			if state == oneShotJobPresent && deleting {
				if job.DeletionTimestamp.IsZero() {
					err = r.Delete(ctx, job, client.PropagationPolicy(metav1.DeletePropagationForeground), client.Preconditions{UID: &job.UID})
					if client.IgnoreNotFound(err) != nil {
						return fmt.Errorf("delete: %w", err)
					}
				}

				return reconcilex.RequeueAfter(2 * time.Second)
			}
			if state == oneShotJobPresent && !repoobj.JobFinished(job) {
				return reconcilex.RequeueAfter(2 * time.Second)
			}
			if state == oneShotJobPresent && job.Spec.TTLSecondsAfterFinished == nil {
				job.Spec.TTLSecondsAfterFinished = new(repoobj.ExecJobTTLSeconds)
				err = r.Update(ctx, job)
				if err != nil {
					return fmt.Errorf("update: %w", err)
				}
			}

			active, err := activeJobPods(ctx, r.APIReader, exec.Namespace, jobName)
			if err != nil {
				return err
			}
			if active {
				return reconcilex.RequeueAfter(2 * time.Second)
			}
		}

		err = gate.ReleaseNamed(ctx, repositoryKey, holder.Key())
		if err != nil {
			return err
		}

		err = removeOperationFinalizer(ctx, r.Client, exec)
		if err != nil {
			return err
		}

		return nil
	}

	_, err = reconcilex.EnsureFinalizer(ctx, r.Client, exec, repositoryOperationFinalizer)
	if err != nil {
		return err
	}

	job, state, err := observeOneShotJob(ctx, r.APIReader, exec, exec.Status.JobName)
	if err != nil {
		return fmt.Errorf("observe Repository Exec Job: %w", err)
	}

	switch state {
	case oneShotJobAbsent:
	// Only an unscheduled request may reach admission below.
	case oneShotJobPresent:
		if status, reason, message, done := repoobj.TerminalJobOutcome(job); done {
			return repositoryExecStatus.setAt(ctx, r.Client, key, status, reason, message, job.Name, repoobj.JobCompletionTime(job))
		}

		return r.setSucceeded(ctx, exec, metav1.ConditionUnknown, "CommandRunning", "Command has not completed", job.Name)
	case oneShotJobLost:
		return r.setSucceeded(ctx, exec, metav1.ConditionFalse, "JobLost", "Command Job disappeared before its terminal result was recorded", exec.Status.JobName)
	case oneShotJobConflict:
		return r.setSucceeded(ctx, exec, metav1.ConditionFalse, "JobConflict", "A Job with the requested name already exists", "")
	}

	repository := new(repositoriesv1alpha1.Repository)

	err = r.Get(ctx, repositoryKey, repository)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return r.setSucceeded(ctx, exec, metav1.ConditionFalse, "RepositoryNotFound", "Referenced Repository does not exist", "")
		}

		return fmt.Errorf("get Repository: %w", err)
	}

	// A command must not run later against a parent that recovers after the
	// caller gave up, so a failed parent ends this one-shot execution.
	if message, failed := repositoryaccess.Failure(repository); failed {
		return r.setSucceeded(ctx, exec, metav1.ConditionFalse, repositoryaccess.FailedReason, message, "")
	}

	if !conditions.ReadyAtGeneration(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady, repository.Generation, repository.Status.ObservedGeneration) || repository.Status.VolumeClaimName == "" {
		err := r.setSucceeded(ctx, exec, metav1.ConditionUnknown, "RepositoryNotReady", "Referenced Repository parent volume is not ready", "")
		if err != nil {
			return err
		}

		return reconcilex.RequeueAfter(2 * time.Second)
	}

	admission, err := gate.Acquire(ctx, repository, holder, true)
	if err != nil {
		return err
	}

	if admission != repositoryaccess.Admitted {
		statusErr := r.setSucceeded(ctx, exec, metav1.ConditionUnknown, "WaitingForRepository", "Repository is in use", "")
		if statusErr != nil {
			return statusErr
		}

		return reconcilex.RequeueAfter(2 * time.Second)
	}

	job = repoobj.BuildRepositoryExecJob(exec, repository, r.RunnerImage)
	err = controllerutil.SetControllerReference(exec, job, r.Scheme)
	if err != nil {
		return fmt.Errorf("set RepositoryExec owner on Job: %w", err)
	}

	err = r.setSucceeded(ctx, exec, metav1.ConditionUnknown, "JobScheduled", "Command Job is scheduled for creation", job.Name)
	if err != nil {
		return err
	}

	err = r.Create(ctx, job)
	if err != nil {
		return fmt.Errorf("create Repository Exec Job: %w", err)
	}

	logf.FromContext(ctx).Info("Created Repository Exec Job", "name", job.Name, "repository", repository.Name)

	return r.setSucceeded(ctx, exec, metav1.ConditionUnknown, "JobCreated", "Command Job was created", job.Name)
}
func (r *RepositoryExecReconciler) setSucceeded(
	ctx context.Context,
	exec *repositoriesv1alpha1.RepositoryExec,
	status metav1.ConditionStatus,
	reason string,
	message string,
	jobName string,
) error {
	return repositoryExecStatus.set(ctx, r.Client, client.ObjectKeyFromObject(exec), status, reason, message, jobName)
}
