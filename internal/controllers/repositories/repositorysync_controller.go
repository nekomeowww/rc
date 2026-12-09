package repositories

import (
	"context"
	stderrors "errors"
	"fmt"
	"regexp"
	"time"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repositoryaccess "github.com/nekomeowww/rc/internal/repositoryaccess"
	batchv1 "k8s.io/api/batch/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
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
	resourceKind:  "RepositorySync",
}

// Reconcile captures configuration only after acquiring the parent reservation.
func (r *RepositorySyncReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var repository *repositoriesv1alpha1.Repository

	runner := oneShotJobRunner[*repositoriesv1alpha1.RepositorySync]{
		client:           r.Client,
		apiReader:        r.APIReader,
		scheme:           r.Scheme,
		status:           repositorySyncStatus,
		finalizer:        repositoryOperationFinalizer,
		ownerErrPrefix:   "set controller reference",
		createErrPrefix:  "create Repository sync Job",
		jobConflictMsg:   "A Job with this request name already exists",
		scheduledMessage: "Sync Job is scheduled for creation",
		retentionTTL: func(request *repositoriesv1alpha1.RepositorySync) time.Duration {
			if request.Spec.TTLSecondsAfterFinished != nil {
				return time.Duration(*request.Spec.TTLSecondsAfterFinished) * time.Second
			}

			return repositorySyncDefaultTTL
		},
		beforeRelease: r.failParentIfDeletedMidRun,
		release: func(ctx context.Context, request *repositoriesv1alpha1.RepositorySync) (bool, error) {
			holder := repositoryaccess.Holder(repositoryaccess.KindRepositorySync, request, repositoryaccess.Write)
			return releaseRepositoryOperation(ctx, r.Client, r.APIReader, request, request.Spec.RepositoryRef.Name, holder.Key(), request.Status.JobName)
		},
		preObserve: func(ctx context.Context, request *repositoriesv1alpha1.RepositorySync) (ctrl.Result, bool, error) {
			loaded := new(repositoriesv1alpha1.Repository)

			err := r.Get(ctx, client.ObjectKey{Namespace: request.Namespace, Name: request.Spec.RepositoryRef.Name}, loaded)
			if err != nil {
				if errors.IsNotFound(err) {
					return ctrl.Result{}, true, r.setResult(ctx, request, metav1.ConditionFalse, "RepositoryNotFound", "Referenced Repository does not exist", nil)
				}

				return ctrl.Result{}, true, fmt.Errorf("get: %w", err)
			}

			repository = loaded

			return ctrl.Result{}, false, nil
		},
		onJobPresent: func(ctx context.Context, request *repositoriesv1alpha1.RepositorySync, _ *metav1.Condition, job *batchv1.Job) (ctrl.Result, error) {
			if !jobFinished(job) {
				return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
			}

			return ctrl.Result{}, r.complete(ctx, request, repository, job)
		},
		onJobLost: func(ctx context.Context, request *repositoriesv1alpha1.RepositorySync, _ *metav1.Condition) (ctrl.Result, error) {
			err := r.setParent(ctx, request, repository, metav1.ConditionFalse, repositorySyncFailed, "Sync Job disappeared before its result was recorded", nil)
			if err != nil {
				return ctrl.Result{}, err
			}

			return ctrl.Result{}, r.setResult(ctx, request, metav1.ConditionFalse, "JobLost", "Sync Job disappeared before its result was recorded", nil)
		},
		prepareCreate: func(ctx context.Context, request *repositoriesv1alpha1.RepositorySync) (oneShotPreparedJob[*repositoriesv1alpha1.RepositorySync], ctrl.Result, error) {
			return r.prepareCreate(ctx, request, repository)
		},
	}

	return runner.reconcile(ctx, req)
}

// SetupWithManager watches Jobs and keeps admission reads outside the cache.
func (r *RepositorySyncReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.RunnerImage == "" {
		return stderrors.New("repository sync runner image must not be empty")
	}

	r.APIReader = mgr.GetAPIReader()

	return ctrl.NewControllerManagedBy(mgr).For(&repositoriesv1alpha1.RepositorySync{}).Owns(&batchv1.Job{}).Named("repositories-repositorysync").Complete(r)
}

func (r *RepositorySyncReconciler) failParentIfDeletedMidRun(
	ctx context.Context,
	request *repositoriesv1alpha1.RepositorySync,
	terminal *metav1.Condition,
) error {
	if request.DeletionTimestamp.IsZero() || request.Status.JobName == "" || (terminal != nil && terminal.Status != metav1.ConditionUnknown) {
		return nil
	}

	repository := new(repositoriesv1alpha1.Repository)

	err := r.Get(ctx, client.ObjectKey{Namespace: request.Namespace, Name: request.Spec.RepositoryRef.Name}, repository)
	if err != nil {
		if errors.IsNotFound(err) {
			return nil
		}

		return fmt.Errorf("get: %w", err)
	}

	return r.setParent(ctx, request, repository, metav1.ConditionFalse, repositorySyncFailed, "Sync request was deleted", nil)
}

func (r *RepositorySyncReconciler) prepareCreate(
	ctx context.Context,
	request *repositoriesv1alpha1.RepositorySync,
	repository *repositoriesv1alpha1.Repository,
) (oneShotPreparedJob[*repositoriesv1alpha1.RepositorySync], ctrl.Result, error) {
	// Bootstrap must have completed for the current spec. A failed sync remains
	// retryable with a new request even though it made StorageReady false. A
	// Repository that failed otherwise cannot become ready by waiting, so the
	// request fails with the Repository's error.
	ready := meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)
	if ready != nil && ready.Status == metav1.ConditionFalse && ready.ObservedGeneration == repository.Generation && repositoryFailureReasons[ready.Reason] {
		message := fmt.Sprintf("Repository %s failed (%s): %s", repository.Name, ready.Reason, ready.Message)
		return oneShotPreparedJob[*repositoriesv1alpha1.RepositorySync]{}, ctrl.Result{}, r.setResult(ctx, request, metav1.ConditionFalse, "RepositoryFailed", message, nil)
	}

	if repository.Status.ObservedGeneration != repository.Generation || ready == nil || ready.ObservedGeneration != repository.Generation ||
		(ready.Status != metav1.ConditionTrue && ready.Reason != repositorySyncFailed) || repository.Status.VolumeClaimName == "" {
		return oneShotPreparedJob[*repositoriesv1alpha1.RepositorySync]{}, ctrl.Result{RequeueAfter: 2 * time.Second}, r.setResult(ctx, request, metav1.ConditionUnknown, "RepositoryNotReady", "Waiting for Repository bootstrap", nil)
	}

	holder := repositoryaccess.Holder(repositoryaccess.KindRepositorySync, request, repositoryaccess.Write)
	gate := repositoryaccess.Gate{Client: r.Client, Reader: r.APIReader}

	admission, err := gate.Acquire(ctx, repository, holder, false)
	if err != nil {
		return oneShotPreparedJob[*repositoriesv1alpha1.RepositorySync]{}, ctrl.Result{}, err
	}

	if admission != repositoryaccess.Admitted {
		return oneShotPreparedJob[*repositoriesv1alpha1.RepositorySync]{}, ctrl.Result{RequeueAfter: 2 * time.Second}, r.setResult(ctx, request, metav1.ConditionUnknown, "WaitingForRepository", "Waiting for parent writers, mounts, or clones", nil)
	}

	credential, err := repositoryCredential(ctx, r.Client, repository)
	if err != nil {
		if errors.IsNotFound(err) {
			return oneShotPreparedJob[*repositoriesv1alpha1.RepositorySync]{}, ctrl.Result{}, r.setResult(ctx, request, metav1.ConditionFalse, "CredentialNotFound", "Referenced Credential does not exist", nil)
		}

		return oneShotPreparedJob[*repositoriesv1alpha1.RepositorySync]{}, ctrl.Result{}, err
	}

	// Retain the Job until the result is recorded, even across controller outages.
	job := repositoryCheckoutJob(repository, request.Name, r.RunnerImage, credential)
	request.Status.JobName = job.Name
	request.Status.RepositoryGeneration = repository.Generation
	request.Status.RepositoryUID = string(repository.UID)

	return oneShotPreparedJob[*repositoriesv1alpha1.RepositorySync]{
		job: job,
		mutateScheduled: func(current *repositoriesv1alpha1.RepositorySync) {
			current.Status.RepositoryGeneration = repository.Generation
			current.Status.RepositoryUID = string(repository.UID)
		},
		beforeCreate: func(ctx context.Context) error {
			return r.setParent(ctx, request, repository, metav1.ConditionFalse, "SyncRunning", "Repository synchronization is running", nil)
		},
		afterCreate: func(_ context.Context, _ *repositoriesv1alpha1.RepositorySync, _ *batchv1.Job) (ctrl.Result, error) {
			return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
		},
	}, ctrl.Result{}, nil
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
	"BootstrapFailed":               true,
	"BootstrapJobConflict":          true,
}

var resolvedCommitPattern = regexp.MustCompile(`^(?:[a-f0-9]{40}|[a-f0-9]{64})$`)

func (r *RepositorySyncReconciler) complete(ctx context.Context, request *repositoriesv1alpha1.RepositorySync, repository *repositoriesv1alpha1.Repository, job *batchv1.Job) error {
	status, reason, message, _ := terminalJobOutcome(job)

	result, found, err := readCheckoutResult(ctx, r.APIReader, job)
	if err != nil {
		return err
	}

	if status != metav1.ConditionTrue {
		message = checkoutFailureMessage(job, result, message)
	}

	if status == metav1.ConditionTrue {
		request.Status.Commit = result.commit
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

		err := setRepositorySubmodulesReady(ctx, r.Client, captured, result.submoduleFailures)
		if err != nil {
			return err
		}
	}

	if status == metav1.ConditionTrue && len(result.submoduleFailures) > 0 {
		message += "; " + submoduleFailureMessage(result.submoduleFailures)
	}

	err = r.setResult(ctx, request, status, reason, message, completed)
	if err != nil {
		return err
	}

	return nil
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
