package repositories

import (
	"context"
	stderrors "errors"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	batchv1 "k8s.io/api/batch/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories/v1alpha1"
	repositoryaccess "github.com/nekomeowww/rc/internal/repositoryaccess"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// RepositorySyncReconciler owns one authenticated sync and its durable result.
// Admission precedes Job creation. Readiness and the result are persisted before
// releasing the parent, so subsequent clones cannot observe a partial reset.
type RepositorySyncReconciler struct {
	client.Client

	// APIReader is required. It bypasses the informer cache; SetupWithManager
	// sets it from the manager.
	APIReader   client.Reader
	Scheme      *runtime.Scheme
	RunnerImage string
}

// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch;create;update;delete
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositorysyncs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositorysyncs/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositorysyncs/finalizers,verbs=update

var repositorySyncStatus = oneShotStatusAdapter[*repositoriesv1alpha1.RepositorySync]{
	newObject: func() *repositoriesv1alpha1.RepositorySync { return new(repositoriesv1alpha1.RepositorySync) },
	status: func(request *repositoriesv1alpha1.RepositorySync) (string, []metav1.Condition) {
		return request.Status.JobName, request.Status.Conditions
	},
	apply: func(request *repositoriesv1alpha1.RepositorySync, jobName string, conds []metav1.Condition) {
		request.Status.JobName = jobName
		request.Status.Conditions = conds
	},
	completedAt:   func(request *repositoriesv1alpha1.RepositorySync) **metav1.Time { return &request.Status.CompletedAt },
	conditionType: repositoriesv1alpha1.RepositorySyncConditionSucceeded,
}

// Reconcile captures configuration only after acquiring the parent reservation.
func (r *RepositorySyncReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return reconcilex.ResultFromError(r.reconcile(ctx, req))
}

// SetupWithManager watches Jobs and keeps admission reads outside the cache.
func (r *RepositorySyncReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.RunnerImage == "" {
		return stderrors.New("repository sync runner image must not be empty")
	}

	r.APIReader = mgr.GetAPIReader()

	return ctrl.NewControllerManagedBy(mgr).For(&repositoriesv1alpha1.RepositorySync{}).Owns(&batchv1.Job{}).Named("repositories-repositorysync").Complete(r)
}

//nolint:gocyclo // Keep admission, durable scheduling and recovery in execution order.
func (r *RepositorySyncReconciler) reconcile(ctx context.Context, req ctrl.Request) error {
	// Read both checkpoints and Jobs live. Informer delivery order cannot
	// distinguish a delayed creation from a lost command.
	key := req.NamespacedName
	request := new(repositoriesv1alpha1.RepositorySync)
	err := r.APIReader.Get(ctx, key, request)
	if err != nil {
		return client.IgnoreNotFound(err)
	}

	condition := meta.FindStatusCondition(request.Status.Conditions, repositorySyncStatus.conditionType)
	terminal := condition != nil && condition.Status != metav1.ConditionUnknown

	deleting := !request.DeletionTimestamp.IsZero()
	repositoryKey := client.ObjectKey{Name: request.Spec.RepositoryRef.Name, Namespace: request.Namespace}
	holder := repositoryaccess.Holder(repositoryaccess.KindRepositorySync, request, repositoryaccess.Write)
	gate := repositoryaccess.Gate{Client: r.Client, Reader: r.APIReader}
	if terminal || deleting { //nolint:nestif // Drain the Job and Pods before releasing the parent and finalizer.
		if terminal && request.Status.CompletedAt == nil {
			err = repositorySyncStatus.backfillCompletedAt(ctx, r.Client, key)
			if err != nil {
				return err
			}

			err = r.APIReader.Get(ctx, key, request)
			if err != nil {
				return client.IgnoreNotFound(err)
			}
		}

		if deleting && !terminal && request.Status.JobName != "" {
			parent := new(repositoriesv1alpha1.Repository)
			err = r.Get(ctx, repositoryKey, parent)
			if err == nil {
				err = r.setParent(ctx, request, parent, metav1.ConditionFalse, repositorySyncFailed, "Sync request was deleted", nil)
				if err != nil {
					return err
				}
			} else if !errors.IsNotFound(err) {
				return fmt.Errorf("get: %w", err)
			}
		}

		if jobName := request.Status.JobName; jobName != "" {
			job, state, err := observeOneShotJob(ctx, r.APIReader, request, jobName)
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

			active, err := activeJobPods(ctx, r.APIReader, request.Namespace, jobName)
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

		err = removeOperationFinalizer(ctx, r.Client, request)
		if err != nil {
			return err
		}

		if deleting {
			return nil
		}
		// Retention survives restart, including legacy results without CompletedAt.
		completed := request.Status.CompletedAt
		if completed == nil {
			completed = &condition.LastTransitionTime
		}

		ttl := repositorySyncDefaultTTL
		if request.Spec.TTLSecondsAfterFinished != nil {
			ttl = time.Duration(*request.Spec.TTLSecondsAfterFinished) * time.Second
		}
		if remaining := time.Until(completed.Add(ttl)); remaining > 0 {
			return reconcilex.RequeueAfter(remaining)
		}

		return client.IgnoreNotFound(r.Delete(ctx, request, client.PropagationPolicy(metav1.DeletePropagationBackground), client.Preconditions{UID: &request.UID, ResourceVersion: &request.ResourceVersion}))
	}

	_, err = reconcilex.EnsureFinalizer(ctx, r.Client, request, repositoryOperationFinalizer)
	if err != nil {
		return err
	}

	repository := new(repositoriesv1alpha1.Repository)
	err = r.Get(ctx, repositoryKey, repository)
	if err != nil {
		if errors.IsNotFound(err) {
			return r.setResult(ctx, request, metav1.ConditionFalse, "RepositoryNotFound", "Referenced Repository does not exist", nil)
		}

		return fmt.Errorf("get: %w", err)
	}

	job, state, err := observeOneShotJob(ctx, r.APIReader, request, request.Status.JobName)
	if err != nil {
		return err
	}

	switch state {
	case oneShotJobAbsent:
	// Only an unscheduled request may reach admission below.
	case oneShotJobPresent:
		status, reason, message, done := repoobj.TerminalJobOutcome(job)
		if !done {
			return reconcilex.RequeueAfter(2 * time.Second)
		}

		result, found, err := readCheckoutResult(ctx, r.APIReader, job)
		if err != nil {
			return err
		}

		if status != metav1.ConditionTrue {
			message = repoobj.CheckoutFailureMessage(job, result)
		}

		if status == metav1.ConditionTrue {
			request.Status.Commit = result.Commit
			if request.Status.Commit == "" {
				status = metav1.ConditionFalse
				reason = "ResultUnavailable"
				message = "Sync completed but the resolved commit is unavailable"
			}
		}

		parentReason := repositorySyncFailed
		if status == metav1.ConditionTrue {
			parentReason = "RepositoryReady"
			reason = "SyncSucceeded"
			message = "Repository synchronization completed"
		}

		completed := job.Status.CompletionTime
		if completed == nil {
			now := metav1.Now()
			completed = &now
		}

		err = r.setParent(ctx, request, repository, status, parentReason, message, completed)
		if err != nil {
			return err
		}

		if found && string(repository.UID) == request.Status.RepositoryUID {
			captured := repository.DeepCopy()

			captured.Generation = request.Status.RepositoryGeneration

			err := setRepositorySubmodulesReady(ctx, r.Client, captured, result.SubmoduleFailures)
			if err != nil {
				return err
			}
		}

		if status == metav1.ConditionTrue && len(result.SubmoduleFailures) > 0 {
			message += "; " + repoobj.SubmoduleFailureMessage(result.SubmoduleFailures)
		}

		err = r.setResult(ctx, request, status, reason, message, completed)
		if err != nil {
			return err
		}

		return nil
	case oneShotJobLost:
		err := r.setParent(ctx, request, repository, metav1.ConditionFalse, repositorySyncFailed, "Sync Job disappeared before its result was recorded", nil)
		if err != nil {
			return err
		}

		return r.setResult(ctx, request, metav1.ConditionFalse, "JobLost", "Sync Job disappeared before its result was recorded", nil)
	case oneShotJobConflict:
		return repositorySyncStatus.set(ctx, r.Client, key, metav1.ConditionFalse, "JobConflict", "A Job with this request name already exists", "")
	}
	// Bootstrap must have completed for the current spec. A failed sync remains
	// retryable with a new request even though it made StorageReady false. A
	// Repository that failed otherwise cannot become ready by waiting, so the
	// request fails with the Repository's error.
	ready := meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)
	if ready != nil && ready.Status == metav1.ConditionFalse && ready.ObservedGeneration == repository.Generation && repositoryFailureReasons[ready.Reason] {
		detail := ready.Message
		if ready.Reason == bootstrapFailedReason {
			detail = repoobj.CheckoutDiagnostic(detail)
		}

		message := fmt.Sprintf("Repository %s failed (%s)", repository.Name, ready.Reason)
		if detail != "" {
			message += ": " + detail
		}

		return r.setResult(ctx, request, metav1.ConditionFalse, "RepositoryFailed", message, nil)
	}

	if repository.Status.ObservedGeneration != repository.Generation || ready == nil || ready.ObservedGeneration != repository.Generation ||
		(ready.Status != metav1.ConditionTrue && ready.Reason != repositorySyncFailed) || repository.Status.VolumeClaimName == "" {
		statusErr := r.setResult(ctx, request, metav1.ConditionUnknown, "RepositoryNotReady", "Waiting for Repository bootstrap", nil)
		if statusErr != nil {
			return statusErr
		}

		return reconcilex.RequeueAfter(2 * time.Second)
	}

	admission, err := gate.Acquire(ctx, repository, holder, false)
	if err != nil {
		return err
	}

	if admission != repositoryaccess.Admitted {
		statusErr := r.setResult(ctx, request, metav1.ConditionUnknown, "WaitingForRepository", "Waiting for parent writers, mounts, or clones", nil)
		if statusErr != nil {
			return statusErr
		}

		return reconcilex.RequeueAfter(2 * time.Second)
	}

	credential, err := repositoryCredential(ctx, r.Client, repository)
	if err != nil {
		if errors.IsNotFound(err) {
			return r.setResult(ctx, request, metav1.ConditionFalse, "CredentialNotFound", "Referenced Credential does not exist", nil)
		}

		return err
	}

	// Retain the Job until the result is recorded, even across controller outages.
	job = repoobj.BuildCheckoutJob(repository, request.Name, r.RunnerImage, credential)
	request.Status.JobName = job.Name
	request.Status.RepositoryGeneration = repository.Generation
	request.Status.RepositoryUID = string(repository.UID)

	err = controllerutil.SetControllerReference(request, job, r.Scheme)
	if err != nil {
		return fmt.Errorf("set controller reference: %w", err)
	}

	err = r.setResult(ctx, request, metav1.ConditionUnknown, "JobScheduled", "Sync Job is scheduled for creation", nil)
	if err != nil {
		return err
	}

	err = r.setParent(ctx, request, repository, metav1.ConditionFalse, "SyncRunning", "Repository synchronization is running", nil)
	if err != nil {
		return err
	}

	err = r.Create(ctx, job)
	if err != nil {
		return fmt.Errorf("create Repository sync Job: %w", err)
	}

	return reconcilex.RequeueAfter(2 * time.Second)
}

const (
	repositorySyncFailed     = "SyncFailed"
	repositorySyncDefaultTTL = 72 * time.Hour
)

// repositoryFailureReasons are the StorageReady reasons that stay false until
// the Repository spec or its cluster state changes.
var repositoryFailureReasons = map[string]bool{
	"VolumeClaimConflict":           true,
	"StorageClassChangeUnsupported": true,
	"VolumeShrinkUnsupported":       true,
	"CredentialNotFound":            true,
	bootstrapFailedReason:           true,
	"BootstrapJobConflict":          true,
}

func (r *RepositorySyncReconciler) setParent(ctx context.Context, request *repositoriesv1alpha1.RepositorySync, repository *repositoriesv1alpha1.Repository, status metav1.ConditionStatus, reason, message string, completed *metav1.Time) error {
	if string(repository.UID) != request.Status.RepositoryUID {
		return nil
	}

	captured := repository.DeepCopy()
	captured.Generation = request.Status.RepositoryGeneration

	if status != metav1.ConditionTrue {
		completed = nil
	}

	return setRepositoryStorageReady(ctx, r.Client, captured, status, reason, message, repository.Status.VolumeClaimName, completed)
}

func (r *RepositorySyncReconciler) setResult(ctx context.Context, request *repositoriesv1alpha1.RepositorySync, status metav1.ConditionStatus, reason, message string, completed *metav1.Time) error {
	return repositorySyncStatus.setWith(
		ctx,
		r.Client,
		client.ObjectKeyFromObject(request),
		status,
		reason,
		message,
		request.Status.JobName,
		completed,
		func(current *repositoriesv1alpha1.RepositorySync) {
			current.Status.RepositoryGeneration = request.Status.RepositoryGeneration
			current.Status.RepositoryUID = request.Status.RepositoryUID
			current.Status.Commit = request.Status.Commit
		},
	)
}
