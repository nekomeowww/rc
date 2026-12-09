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
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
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

// Reconcile captures configuration only after acquiring the parent reservation.
//
//nolint:gocyclo // The request lifecycle keeps admission, execution, and cleanup ordering together.
func (r *RepositorySyncReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	// Request status and Job existence must reflect completed API writes, not
	// informer delivery order. This preserves at-most-once execution.
	request := new(repositoriesv1alpha1.RepositorySync)

	err := r.APIReader.Get(ctx, req.NamespacedName, request)
	if err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	holder := repositoryaccess.Holder(repositoryaccess.KindRepositorySync, request, repositoryaccess.Write)

	terminal := meta.FindStatusCondition(request.Status.Conditions, repositoriesv1alpha1.RepositorySyncConditionSucceeded)
	if !request.DeletionTimestamp.IsZero() || (terminal != nil && terminal.Status != metav1.ConditionUnknown) { //nolint:nestif // legacy multi-step branch
		if !request.DeletionTimestamp.IsZero() && request.Status.JobName != "" && (terminal == nil || terminal.Status == metav1.ConditionUnknown) {
			repository := new(repositoriesv1alpha1.Repository)

			err := r.Get(ctx, client.ObjectKey{Namespace: request.Namespace, Name: request.Spec.RepositoryRef.Name}, repository)
			if err != nil && !errors.IsNotFound(err) {
				return ctrl.Result{}, fmt.Errorf("get: %w", err)
			}

			if err == nil {
				err := r.setParent(ctx, request, repository, metav1.ConditionFalse, repositorySyncFailed, "Sync request was deleted", nil)
				if err != nil {
					return ctrl.Result{}, err
				}
			}
		}

		done, err := releaseRepositoryOperation(ctx, r.Client, r.APIReader, request, request.Spec.RepositoryRef.Name, holder.Key(), request.Status.JobName)
		if err != nil {
			return ctrl.Result{}, err
		}

		if !done {
			return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
		}

		if !request.DeletionTimestamp.IsZero() {
			return ctrl.Result{}, nil
		}

		return r.expire(ctx, request, terminal)
	}

	if !controllerutil.ContainsFinalizer(request, repositoryOperationFinalizer) {
		controllerutil.AddFinalizer(request, repositoryOperationFinalizer)

		err := r.Update(ctx, request)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("update: %w", err)
		}
	}

	repository := new(repositoriesv1alpha1.Repository)

	err = r.Get(ctx, client.ObjectKey{Namespace: request.Namespace, Name: request.Spec.RepositoryRef.Name}, repository)
	if err != nil {
		if errors.IsNotFound(err) {
			return ctrl.Result{}, r.setResult(ctx, request, metav1.ConditionFalse, "RepositoryNotFound", "Referenced Repository does not exist", nil)
		}

		return ctrl.Result{}, fmt.Errorf("get: %w", err)
	}

	job, state, err := observeOneShotJob(ctx, r.APIReader, request, request.Status.JobName)
	if err != nil {
		return ctrl.Result{}, err
	}

	switch state {
	case oneShotJobPresent:
		if !jobFinished(job) {
			return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
		}

		return ctrl.Result{}, r.complete(ctx, request, repository, job)
	case oneShotJobLost:
		err := r.setParent(ctx, request, repository, metav1.ConditionFalse, repositorySyncFailed, "Sync Job disappeared before its result was recorded", nil)
		if err != nil {
			return ctrl.Result{}, err
		}

		return ctrl.Result{}, r.setResult(ctx, request, metav1.ConditionFalse, "JobLost", "Sync Job disappeared before its result was recorded", nil)
	case oneShotJobConflict:
		return ctrl.Result{}, r.setResult(ctx, request, metav1.ConditionFalse, "JobConflict", "A Job with this request name already exists", nil)
	case oneShotJobAbsent:
	}
	// Bootstrap must have completed for the current spec. A failed sync remains
	// retryable with a new request even though it made StorageReady false. A
	// Repository that failed otherwise cannot become ready by waiting, so the
	// request fails with the Repository's error.
	ready := meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)
	if ready != nil && ready.Status == metav1.ConditionFalse && ready.ObservedGeneration == repository.Generation && repositoryFailureReasons[ready.Reason] {
		message := fmt.Sprintf("Repository %s failed (%s): %s", repository.Name, ready.Reason, ready.Message)
		return ctrl.Result{}, r.setResult(ctx, request, metav1.ConditionFalse, "RepositoryFailed", message, nil)
	}

	if repository.Status.ObservedGeneration != repository.Generation || ready == nil || ready.ObservedGeneration != repository.Generation ||
		(ready.Status != metav1.ConditionTrue && ready.Reason != repositorySyncFailed) || repository.Status.VolumeClaimName == "" {
		return ctrl.Result{RequeueAfter: 2 * time.Second}, r.setResult(ctx, request, metav1.ConditionUnknown, "RepositoryNotReady", "Waiting for Repository bootstrap", nil)
	}

	gate := repositoryaccess.Gate{Client: r.Client, Reader: r.APIReader}

	admission, err := gate.Acquire(ctx, repository, holder, false)
	if err != nil {
		return ctrl.Result{}, err
	}

	if admission != repositoryaccess.Admitted {
		return ctrl.Result{RequeueAfter: 2 * time.Second}, r.setResult(ctx, request, metav1.ConditionUnknown, "WaitingForRepository", "Waiting for parent writers, mounts, or clones", nil)
	}

	credential, err := repositoryCredential(ctx, r.Client, repository)
	if err != nil {
		if errors.IsNotFound(err) {
			return ctrl.Result{}, r.setResult(ctx, request, metav1.ConditionFalse, "CredentialNotFound", "Referenced Credential does not exist", nil)
		}

		return ctrl.Result{}, err
	}
	// Retain the Job until the result is recorded, even across controller outages.
	job = repositoryCheckoutJob(repository, request.Name, r.RunnerImage, credential)

	err = controllerutil.SetControllerReference(request, job, r.Scheme)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("set controller reference: %w", err)
	}

	request.Status.JobName = job.Name
	request.Status.RepositoryGeneration = repository.Generation

	request.Status.RepositoryUID = string(repository.UID)

	err = r.setResult(ctx, request, metav1.ConditionUnknown, "JobScheduled", "Sync Job is scheduled for creation", nil)
	if err != nil {
		return ctrl.Result{}, err
	}

	err = r.setParent(ctx, request, repository, metav1.ConditionFalse, "SyncRunning", "Repository synchronization is running", nil)
	if err != nil {
		return ctrl.Result{}, err
	}

	err = r.Create(ctx, job)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("create Repository sync Job: %w", err)
	}

	return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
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

// SetupWithManager watches Jobs and keeps admission reads outside the cache.
func (r *RepositorySyncReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.RunnerImage == "" {
		return stderrors.New("repository sync runner image must not be empty")
	}

	r.APIReader = mgr.GetAPIReader()

	return ctrl.NewControllerManagedBy(mgr).For(&repositoriesv1alpha1.RepositorySync{}).Owns(&batchv1.Job{}).Named("repositories-repositorysync").Complete(r)
}

// expire runs only after the terminal result is recorded and consumers stop.
// RequeueAfter restores the deadline on reconciliation, including after restart.
func (r *RepositorySyncReconciler) expire(ctx context.Context, request *repositoriesv1alpha1.RepositorySync, terminal *metav1.Condition) (ctrl.Result, error) {
	completed := request.Status.CompletedAt
	if completed == nil {
		// Failures recorded before completion timestamps were added still have a
		// persisted terminal transition time. Never restart their retention clock.
		completed = &terminal.LastTransitionTime
	}

	ttl := repositorySyncDefaultTTL
	if request.Spec.TTLSecondsAfterFinished != nil {
		ttl = time.Duration(*request.Spec.TTLSecondsAfterFinished) * time.Second
	}

	if remaining := time.Until(completed.Add(ttl)); remaining > 0 {
		return ctrl.Result{RequeueAfter: remaining}, nil
	}

	policy := metav1.DeletePropagationBackground
	err := r.Delete(ctx, request, &client.DeleteOptions{
		PropagationPolicy: &policy,
		Preconditions:     &metav1.Preconditions{UID: &request.UID, ResourceVersion: &request.ResourceVersion},
	})

	return ctrl.Result{}, client.IgnoreNotFound(err)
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
	return retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		current := new(repositoriesv1alpha1.RepositorySync)

		err := r.Get(ctx, client.ObjectKeyFromObject(request), current)
		if err != nil {
			return fmt.Errorf("get: %w", err)
		}

		if condition := meta.FindStatusCondition(current.Status.Conditions, repositoriesv1alpha1.RepositorySyncConditionSucceeded); condition != nil && condition.Status != metav1.ConditionUnknown {
			return nil
		}

		before := current.DeepCopy()
		current.Status.JobName = request.Status.JobName
		current.Status.RepositoryGeneration = request.Status.RepositoryGeneration
		current.Status.RepositoryUID = request.Status.RepositoryUID
		current.Status.Commit = request.Status.Commit

		current.Status.CompletedAt = completed

		if status != metav1.ConditionUnknown && completed == nil {
			now := metav1.Now()
			current.Status.CompletedAt = &now
		}

		meta.SetStatusCondition(&current.Status.Conditions, metav1.Condition{Type: repositoriesv1alpha1.RepositorySyncConditionSucceeded, Status: status, Reason: reason, Message: message, ObservedGeneration: current.Generation})

		if equality.Semantic.DeepEqual(before.Status, current.Status) {
			return nil
		}

		return r.Status().Patch(ctx, current, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
	})
}
