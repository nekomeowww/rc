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
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// Job names can be reused while Pods of the old Job are still running.
// The template carries the execution UID for the lifetime of its Pods.
const worktreeExecUIDAnnotation = "repositories.rc.ayaka.io/worktree-exec-uid"

const worktreeExecDependencyRequeue = 2 * time.Second

var worktreeExecStatus = oneShotStatusAdapter[*repositoriesv1alpha1.WorktreeExec]{
	newObject: func() *repositoriesv1alpha1.WorktreeExec { return new(repositoriesv1alpha1.WorktreeExec) },
	status: func(exec *repositoriesv1alpha1.WorktreeExec) (string, []metav1.Condition) {
		return exec.Status.JobName, exec.Status.Conditions
	},
	apply: func(exec *repositoriesv1alpha1.WorktreeExec, jobName string, conditions []metav1.Condition) {
		exec.Status.JobName = jobName
		exec.Status.Conditions = conditions
	},
	completedAt:   func(exec *repositoriesv1alpha1.WorktreeExec) **metav1.Time { return &exec.Status.CompletedAt },
	conditionType: repositoriesv1alpha1.WorktreeExecConditionSucceeded,
}

// WorktreeExecReconciler reconciles a WorktreeExec object.
type WorktreeExecReconciler struct {
	client.Client

	// APIReader is required. It bypasses the informer cache; SetupWithManager
	// sets it from the manager.
	APIReader   client.Reader
	Scheme      *runtime.Scheme
	RunnerImage string
}

// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=worktreeexecs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=worktreeexecs/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=worktreeexecs/finalizers,verbs=update
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=worktrees,verbs=get;list;watch;patch
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch;create;delete
// +kubebuilder:rbac:groups=coordination.k8s.io,resources=leases,verbs=get;list;delete
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch;delete

// Reconcile runs one exact argv while holding the Worktree's exclusive writer
// holder. Workspace runtimes with writable mounts take the same holder mode.
func (r *WorktreeExecReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return reconcilex.ResultFromError(r.reconcile(ctx, req))
}

// SetupWithManager sets up the controller with the Manager.
func (r *WorktreeExecReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.APIReader = mgr.GetAPIReader()
	if r.RunnerImage == "" {
		return errors.New("worktree exec runner image must not be empty")
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&repositoriesv1alpha1.WorktreeExec{}).
		Owns(&batchv1.Job{}).
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(r.execsForJobPod)).
		Watches(&repositoriesv1alpha1.Worktree{}, handler.EnqueueRequestsFromMapFunc(r.execsForWorktree)).
		Named("repositories-worktreeexec").
		Complete(r)
}

//nolint:gocyclo // Keep admission, durable scheduling and recovery in execution order.
func (r *WorktreeExecReconciler) reconcile(ctx context.Context, req ctrl.Request) error {
	// Read both checkpoints and Jobs live. Informer delivery order cannot
	// distinguish a delayed creation from a lost command.
	key := req.NamespacedName
	exec := new(repositoriesv1alpha1.WorktreeExec)
	err := r.APIReader.Get(ctx, key, exec)
	if err != nil {
		return client.IgnoreNotFound(err)
	}

	condition := meta.FindStatusCondition(exec.Status.Conditions, worktreeExecStatus.conditionType)
	terminal := condition != nil && condition.Status != metav1.ConditionUnknown
	if terminal && exec.Status.CompletedAt == nil {
		err = worktreeExecStatus.backfillCompletedAt(ctx, r.Client, key)
		if err != nil {
			return err
		}

		err = r.APIReader.Get(ctx, key, exec)
		if err != nil {
			return client.IgnoreNotFound(err)
		}
	}

	worktreeKey := client.ObjectKey{Namespace: exec.Namespace, Name: exec.Spec.WorktreeRef.Name}
	holderKey := repoobj.ExecHolder(exec).Key()

	var preparationErr error

	var (
		completed       *metav1.Time
		status          metav1.ConditionStatus
		reason, message string
	)
	if !terminal { //nolint:nestif // Keep Job transitions and their common release in one place.
		if len(exec.Spec.Command) == 0 || exec.Spec.Command[0] == "" {
			return r.setSucceeded(ctx, exec, metav1.ConditionFalse, "InvalidCommand", "Command must contain a non-empty executable", "")
		}

		job, state, err := observeOneShotJob(ctx, r.APIReader, exec, exec.Status.JobName)
		if err != nil {
			return fmt.Errorf("observe Worktree Exec Job: %w", err)
		}

		failure, detail, stopping := repoobj.WorktreeExecStoppingFailure(condition)
		switch state {
		case oneShotJobConflict, oneShotJobLost:
			if exec.Status.JobName == "" {
				return r.setSucceeded(ctx, exec, metav1.ConditionFalse, "JobConflict", "A Job with the requested name already exists", "")
			}
			// A foreign Job may have reused the recorded name while the old
			// Pods still hold the writer. Its Pods must never be stopped here.
			// Only live absence permits release, even if the informer has seen no Pods.
			worktree := new(repositoriesv1alpha1.Worktree)
			err = r.APIReader.Get(ctx, worktreeKey, worktree)
			if client.IgnoreNotFound(err) != nil {
				return fmt.Errorf("read Worktree for lost Job: %w", err)
			}

			pods := new(corev1.PodList)
			err = r.APIReader.List(ctx, pods, client.InNamespace(exec.Namespace))
			if err != nil {
				return fmt.Errorf("list Pods for lost Worktree Exec Job: %w", err)
			}

			waiting := false
			for index := range pods.Items {
				pod := &pods.Items[index]
				owner := metav1.GetControllerOf(pod)
				ownedByJob := owner != nil && owner.Kind == "Job" && owner.APIVersion == batchv1.SchemeGroupVersion.String() && owner.Name == exec.Status.JobName
				marked := exec.UID != "" && pod.Annotations[worktreeExecUIDAnnotation] == string(exec.UID)
				usesClaim := worktree.Status.VolumeClaimName != "" && repoobj.PodUsesPersistentVolumeClaim(pod, worktree.Status.VolumeClaimName)
				if !marked && !usesClaim {
					continue
				}
				if !marked || !ownedByJob || !usesClaim || (job != nil && owner.UID == job.UID) {
					// Older Jobs lack the execution UID. Wait for possible writers
					// to stop, but do not delete a Pod of uncertain provenance.
					if pod.Status.Phase != corev1.PodSucceeded && pod.Status.Phase != corev1.PodFailed {
						waiting = true
					}

					continue
				}

				waiting = true
				err = r.Delete(ctx, pod, client.PropagationPolicy(metav1.DeletePropagationForeground), client.Preconditions{UID: &pod.UID, ResourceVersion: &pod.ResourceVersion})
				if err != nil && !apierrors.IsNotFound(err) {
					return fmt.Errorf("stop Pod %q for lost Worktree Exec Job: %w", pod.Name, err)
				}
			}
			if waiting {
				err = r.setSucceeded(ctx, exec, metav1.ConditionUnknown, "StoppingAfterJobLost", "Command Job disappeared; waiting for its Pods to stop", exec.Status.JobName)
				if err != nil {
					return err
				}

				return reconcilex.RequeueAfter(worktreeExecDependencyRequeue)
			}

			status, reason, message = metav1.ConditionFalse, "JobLost", "Command Job disappeared before its terminal result was recorded"
			if stopping {
				reason, message = failure, detail
			}
		case oneShotJobPresent:
			if !stopping {
				var done bool

				status, reason, message, done = repoobj.TerminalJobOutcome(job)
				if done {
					completed = repoobj.JobCompletionTime(job)
					exec.Status.JobName = job.Name

					break
				}

				worktree, err := r.readyWorktree(ctx, exec)
				if err != nil {
					failure, detail = "WorktreeUnavailable", err.Error()
				} else {
					acquired, err := r.acquireClaim(ctx, exec, worktree)
					switch {
					case err != nil:
						failure, detail = "WriterVerificationFailed", fmt.Sprintf("Worktree writer could not be verified: %v", err)
					case !acquired:
						failure, detail = "WriterLost", "Worktree is held by another writer"
					default:
						return r.setSucceeded(ctx, exec, metav1.ConditionUnknown, "CommandRunning", "Command has not completed", job.Name)
					}
				}
			} else if !job.DeletionTimestamp.IsZero() {
				return reconcilex.RequeueAfter(worktreeExecDependencyRequeue)
			}

			err = r.Delete(ctx, job, client.PropagationPolicy(metav1.DeletePropagationForeground), client.Preconditions{UID: &job.UID})
			if err != nil && !apierrors.IsNotFound(err) {
				return fmt.Errorf("stop Worktree Exec Job safely: %w", err)
			}

			err = r.setSucceeded(ctx, exec, metav1.ConditionUnknown, "StoppingAfter"+failure, detail, job.Name)
			if err != nil {
				return err
			}

			return reconcilex.RequeueAfter(worktreeExecDependencyRequeue)
		case oneShotJobAbsent:
			// Re-read readiness after admission. The writer and deletion fence
			// share a CAS, so a Close that commits first refuses this exec.
			worktree, err := r.readyWorktree(ctx, exec)
			if err != nil {
				if errors.Is(err, errWorktreeNotReady) {
					statusErr := r.setSucceeded(ctx, exec, metav1.ConditionUnknown, "WorktreeNotReady", err.Error(), "")
					if statusErr != nil {
						return statusErr
					}

					return reconcilex.RequeueAfter(worktreeExecDependencyRequeue)
				}

				return r.setSucceeded(ctx, exec, metav1.ConditionFalse, "WorktreeUnavailable", err.Error(), "")
			}

			acquired, err := r.acquireClaim(ctx, exec, worktree)
			if err != nil {
				return err
			}

			if !acquired {
				err := r.setSucceeded(ctx, exec, metav1.ConditionUnknown, "WaitingForWorktree", "Another runtime or exec is using the Worktree", "")
				if err != nil {
					return err
				}

				return reconcilex.RequeueAfter(worktreeExecDependencyRequeue)
			}

			current, err := r.readyWorktree(ctx, exec)
			if err != nil || current.UID != worktree.UID {
				status, reason, message = metav1.ConditionFalse, "WorktreeUnavailable", "Worktree changed or closed after admitting its writer"
				break
			}

			job = repoobj.BuildWorktreeExecJob(exec, worktree, r.RunnerImage)
			job.Spec.Template.Annotations = map[string]string{worktreeExecUIDAnnotation: string(exec.UID)}
			err = controllerutil.SetControllerReference(exec, job, r.Scheme)
			if err != nil {
				preparationErr = fmt.Errorf("set WorktreeExec owner on Job: %w", err)
				break
			}

			err = r.setSucceeded(ctx, exec, metav1.ConditionUnknown, "JobScheduled", "Command Job is scheduled for creation", job.Name)
			if err != nil {
				preparationErr = err
				break
			}

			err = r.Create(ctx, job)
			if err != nil {
				return fmt.Errorf("create Worktree Exec Job: %w", err)
			}

			logf.FromContext(ctx).Info("Created Worktree Exec Job", "name", job.Name, "worktree", worktree.Name)

			return r.setSucceeded(ctx, exec, metav1.ConditionUnknown, "JobCreated", "Command Job was created", job.Name)
		}
	}

	err = r.access().Release(ctx, worktreeKey, "", holderKey)
	if err != nil {
		return fmt.Errorf("release Worktree writer: %w", err)
	}

	err = worktrees.ReleaseLegacyWriteLeases(ctx, r.Client, r.APIReader, exec.Namespace, exec.Name, exec.UID, nil)
	if err != nil || terminal || preparationErr != nil {
		return errors.Join(err, preparationErr)
	}

	err = worktreeExecStatus.setAt(ctx, r.Client, key, status, reason, message, exec.Status.JobName, completed)
	if err != nil {
		return err
	}
	if exec.Status.JobName == "" {
		return reconcilex.RequeueAfter(worktreeExecDependencyRequeue)
	}

	return nil
}

var errWorktreeNotReady = errors.New("referenced Worktree is not ready")

func (r *WorktreeExecReconciler) readyWorktree(ctx context.Context, exec *repositoriesv1alpha1.WorktreeExec) (*repositoriesv1alpha1.Worktree, error) {
	worktree := new(repositoriesv1alpha1.Worktree)

	key := types.NamespacedName{Name: exec.Spec.WorktreeRef.Name, Namespace: exec.Namespace}

	err := r.APIReader.Get(ctx, key, worktree)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, errors.New("referenced Worktree does not exist")
		}

		return nil, fmt.Errorf("get Worktree: %w", err)
	}

	if worktrees.MountsClosed(worktree) {
		return nil, errors.New("referenced Worktree is being deleted")
	}

	if !worktrees.ReadyAtCurrentGeneration(worktree) || worktree.Status.VolumeClaimName == "" {
		return nil, errWorktreeNotReady
	}

	return worktree, nil
}

// acquireClaim admits this exec as the Worktree's writer by CAS on the
// Worktree, the same object the deletion fence closes. A legacy write Lease
// held by anyone else still blocks it until that Lease disappears.
func (r *WorktreeExecReconciler) acquireClaim(ctx context.Context, exec *repositoriesv1alpha1.WorktreeExec, worktree *repositoriesv1alpha1.Worktree) (bool, error) {
	legacy, err := worktrees.LegacyWriterOf(ctx, r.APIReader, worktree)
	if err != nil {
		return false, fmt.Errorf("check legacy Worktree write Lease: %w", err)
	}

	if legacy != nil && legacy.Holder != exec.UID {
		return false, nil
	}

	result, err := r.access().Admit(ctx, worktree, exec, repoobj.ExecHolder(exec))
	if err != nil {
		return false, fmt.Errorf("admit Worktree writer: %w", err)
	}

	return result.Admitted || result.Held, nil
}

func (r *WorktreeExecReconciler) access() worktrees.MountAccess {
	return worktrees.MountAccess{Client: r.Client, Reader: r.APIReader}
}

func (r *WorktreeExecReconciler) setSucceeded(ctx context.Context, exec *repositoriesv1alpha1.WorktreeExec, status metav1.ConditionStatus, reason, message, jobName string) error {
	return worktreeExecStatus.set(ctx, r.Client, client.ObjectKeyFromObject(exec), status, reason, message, jobName)
}

func (r *WorktreeExecReconciler) execsForWorktree(ctx context.Context, object client.Object) []reconcile.Request {
	execs := new(repositoriesv1alpha1.WorktreeExecList)

	err := r.List(ctx, execs, client.InNamespace(object.GetNamespace()))
	if err != nil {
		return nil
	}

	requests := make([]reconcile.Request, 0)

	for index := range execs.Items {
		exec := &execs.Items[index]
		if exec.Spec.WorktreeRef.Name == object.GetName() {
			requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(exec)})
		}
	}

	return requests
}

func (r *WorktreeExecReconciler) execsForJobPod(ctx context.Context, object client.Object) []reconcile.Request {
	jobName := object.GetLabels()["job-name"]
	if jobName == "" {
		return nil
	}

	execs := new(repositoriesv1alpha1.WorktreeExecList)

	err := r.List(ctx, execs, client.InNamespace(object.GetNamespace()))
	if err != nil {
		return nil
	}

	requests := make([]reconcile.Request, 0, 1)

	for index := range execs.Items {
		exec := &execs.Items[index]
		if exec.Status.JobName == jobName {
			requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(exec)})
		}
	}

	return requests
}
