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
	stderrors "errors"
	"fmt"
	"slices"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repositorysyncctrl "github.com/nekomeowww/rc/internal/controllers/repositories/repositorysync"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	repositoryaccess "github.com/nekomeowww/rc/internal/repositoryaccess"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// RepositoryReconciler reconciles a Repository object.
type RepositoryReconciler struct {
	client.Client

	// APIReader is required. It bypasses the informer cache; SetupWithManager
	// sets it from the manager.
	APIReader   client.Reader
	Scheme      *runtime.Scheme
	RunnerImage string
}

// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositories,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositories/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositories/finalizers,verbs=update
// +kubebuilder:rbac:groups=configs.rc.ayaka.io,resources=credentials,verbs=get
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=coordination.k8s.io,resources=leases,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch;create;delete
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=worktrees;repositorysyncs;repositoryexecs,verbs=get
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces,verbs=get

// Reconcile ensures that every Repository owns one persistent parent volume and
// that its configured remote is bootstrapped into that volume.
//
// The Repository's access mirror is published after every pass.
func (r *RepositoryReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	result, err := reconcilex.ResultFromError(r.reconcileRepository(ctx, req))
	if err != nil {
		return result, err
	}

	return result, r.publishAccess(ctx, req.NamespacedName)
}

// SetupWithManager sets up the controller with the Manager.
func (r *RepositoryReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.APIReader = mgr.GetAPIReader()
	if r.RunnerImage == "" {
		return stderrors.New("repository runner image must not be empty")
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&repositoriesv1alpha1.Repository{}).
		Owns(&corev1.PersistentVolumeClaim{}).
		Owns(&batchv1.Job{}).
		// Consumers change the access Lease; it is owned, not controlled.
		Watches(&coordinationv1.Lease{}, handler.EnqueueRequestForOwner(mgr.GetScheme(), mgr.GetRESTMapper(), &repositoriesv1alpha1.Repository{})).
		Named("repositories-repository").
		Complete(r)
}

//nolint:gocyclo // reconcileRepository is an existing explicit resource lifecycle state machine.
func (r *RepositoryReconciler) reconcileRepository(ctx context.Context, req ctrl.Request) error {
	log := logf.FromContext(ctx)

	repository := new(repositoriesv1alpha1.Repository)

	err := r.Get(ctx, req.NamespacedName, repository)
	if err != nil {
		return client.IgnoreNotFound(err)
	}

	if !repository.DeletionTimestamp.IsZero() {
		return r.reconcileDeletionBlocked(ctx, repository)
	}
	// A reservation whose owner was force-deleted would block writers forever.
	err = r.sweepRepositoryHolders(ctx, repository)
	if err != nil {
		return err
	}

	gate := repositoryaccess.Gate{Client: r.Client, Reader: r.APIReader}

	holder := repositoryaccess.Holder(repositoryaccess.KindRepository, repository, repositoryaccess.Write)

	busy, err := gate.Busy(ctx, repository, holder.Key())
	if err != nil {
		return err
	} else if busy {
		return reconcilex.RequeueAfter(2 * time.Second)
	}
	// Sync owns readiness until its result is persisted. An old completed bootstrap
	// must not turn a failed or running sync back into StorageReady=True.
	if condition := meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady); condition != nil &&
		condition.ObservedGeneration == repository.Generation && (condition.Reason == repositorysyncctrl.ReasonSyncRunning || condition.Reason == repositorysyncctrl.ReasonSyncFailed) {
		return nil
	}

	jobs := new(batchv1.JobList)

	err = r.APIReader.List(ctx, jobs, client.InNamespace(repository.Namespace))
	if err != nil {
		return fmt.Errorf("list: %w", err)
	}

	for _, previous := range jobs.Items {
		if metav1.IsControlledBy(&previous, repository) && previous.Name != repoobj.RepositoryBootstrapJobName(repository) && !repoobj.JobFinished(&previous) {
			return reconcilex.RequeueAfter(2 * time.Second)
		}
	}

	claimName, claim, err := volumeclaim.Resolve(ctx, r.APIReader, repository, volumeclaim.Repository, 0, repository.Status.VolumeClaimName)
	// A Repository recreated right after deletion finds the previous parent
	// volume still terminating; once it is gone, this pass creates a new one.
	if volumeclaim.IsTerminating(err) {
		message := fmt.Sprintf("Waiting for the terminating PersistentVolumeClaim %s to be deleted", claimName)
		statusErr := setRepositoryStorageReady(ctx, r.Client, repository, metav1.ConditionFalse, "VolumeClaimTerminating", message, repository.Status.VolumeClaimName, nil)
		if statusErr != nil {
			return statusErr
		}

		return reconcilex.RequeueAfter(2 * time.Second)
	}

	if volumeclaim.IsConflict(err) {
		return setRepositoryStorageReady(ctx, r.Client, repository, metav1.ConditionFalse, "VolumeClaimConflict", err.Error(), repository.Status.VolumeClaimName, nil)
	}

	if err != nil {
		return fmt.Errorf("get parent PersistentVolumeClaim: %w", err)
	}

	if claim == nil {
		claim = repoobj.ParentVolumeClaim(repository, claimName)

		err := controllerutil.SetControllerReference(repository, claim, r.Scheme)
		if err != nil {
			return fmt.Errorf("set Repository owner on PersistentVolumeClaim: %w", err)
		}

		err = r.Create(ctx, claim)
		if err != nil {
			return fmt.Errorf("create parent PersistentVolumeClaim: %w", err)
		}

		log.Info("Created parent PersistentVolumeClaim", "name", claim.Name)

		return setRepositoryStorageReady(ctx, r.Client, repository, metav1.ConditionFalse, "Provisioning", "Parent volume is provisioning", claim.Name, nil)
	}

	// Persist recovery before admission: the Repository gate compares the
	// entire captured status with the API before allowing a checkout.
	if repository.Status.VolumeClaimName != claim.Name {
		return setRepositoryStorageReady(ctx, r.Client, repository, metav1.ConditionFalse, "Provisioning", "Recovered existing parent volume", claim.Name, nil)
	}

	if claim.Spec.StorageClassName == nil || *claim.Spec.StorageClassName != repository.Spec.Storage.StorageClassName {
		return setRepositoryStorageReady(ctx, r.Client, repository, metav1.ConditionFalse, "StorageClassChangeUnsupported", "Changing storageClassName on an existing Repository is not supported", claim.Name, nil)
	}

	currentSize := claim.Spec.Resources.Requests[corev1.ResourceStorage]
	desiredSize := repository.Spec.Storage.Size

	switch desiredSize.Cmp(currentSize) {
	case -1:
		return setRepositoryStorageReady(ctx, r.Client, repository, metav1.ConditionFalse, "VolumeShrinkUnsupported", "Shrinking a Repository volume is not supported", claim.Name, nil)
	case 1:
		claim.Spec.Resources.Requests[corev1.ResourceStorage] = desiredSize

		err := r.Update(ctx, claim)
		if err != nil {
			return fmt.Errorf("expand parent PersistentVolumeClaim: %w", err)
		}

		return setRepositoryStorageReady(ctx, r.Client, repository, metav1.ConditionFalse, "Expanding", "Parent volume is expanding", claim.Name, nil)
	}

	if ready := meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady); ready != nil && //nolint:nestif // legacy multi-step branch
		ready.Status == metav1.ConditionTrue && repository.Status.ObservedGeneration == repository.Generation &&
		claim.Status.Phase == corev1.ClaimBound {
		err := gate.Release(ctx, repository, holder.Key())
		if err != nil {
			return err
		}

		if repository.Status.LastUpdatedAt != nil {
			return nil
		}
		// Re-read a completed Job so an upgraded controller can backfill the
		// timestamp and a future sync Job can advance it without duplicate work.
		completedJob := new(batchv1.Job)
		jobKey := types.NamespacedName{Name: repoobj.RepositoryBootstrapJobName(repository), Namespace: repository.Namespace}

		err = r.Get(ctx, jobKey, completedJob)
		if err == nil {
			if completionTime := completedJob.Status.CompletionTime; completionTime != nil {
				if condition := repoobj.JobCondition(completedJob, batchv1.JobComplete); condition != nil && condition.Status == corev1.ConditionTrue {
					admission, err := gate.Acquire(ctx, repository, holder, true)
					if err != nil {
						return err
					}

					if admission != repositoryaccess.Admitted {
						return reconcilex.RequeueAfter(2 * time.Second)
					}

					err = setRepositoryStorageReady(ctx, r.Client, repository, metav1.ConditionTrue, "RepositoryReady", "Repository Git content is ready", claim.Name, completionTime)
					if err != nil {
						return err
					}

					return gate.Release(ctx, repository, holder.Key())
				}
			}
		} else if !errors.IsNotFound(err) {
			return fmt.Errorf("get completed Repository bootstrap Job: %w", err)
		}

		return nil
	}

	job := new(batchv1.Job)
	jobKey := types.NamespacedName{Name: repoobj.RepositoryBootstrapJobName(repository), Namespace: repository.Namespace}

	err = r.Get(ctx, jobKey, job)
	if errors.IsNotFound(err) {
		admission, err := gate.Acquire(ctx, repository, holder, false)
		if err != nil {
			return err
		}

		if admission != repositoryaccess.Admitted {
			return reconcilex.RequeueAfter(2 * time.Second)
		}

		credential, credentialErr := repositoryCredential(ctx, r.Client, repository)
		if credentialErr != nil {
			if errors.IsNotFound(credentialErr) {
				return setRepositoryStorageReady(ctx, r.Client, repository, metav1.ConditionFalse, "CredentialNotFound", "Referenced Credential does not exist", claim.Name, nil)
			}

			return credentialErr
		}

		job = repoobj.BuildCheckoutJob(repository, repoobj.RepositoryBootstrapJobName(repository), r.RunnerImage, credential)

		err = controllerutil.SetControllerReference(repository, job, r.Scheme)
		if err != nil {
			return fmt.Errorf("set Repository owner on bootstrap Job: %w", err)
		}

		err = r.Create(ctx, job)
		if err != nil {
			return fmt.Errorf("create Repository bootstrap Job: %w", err)
		}

		return setRepositoryStorageReady(ctx, r.Client, repository, metav1.ConditionFalse, "Initializing", "Repository bootstrap Job is running", claim.Name, nil)
	}

	if err != nil {
		return fmt.Errorf("get Repository bootstrap Job: %w", err)
	}

	if !metav1.IsControlledBy(job, repository) {
		return setRepositoryStorageReady(ctx, r.Client, repository, metav1.ConditionFalse, "BootstrapJobConflict", "A bootstrap Job with the expected name is not owned by this Repository", claim.Name, nil)
	}

	if repoobj.JobFinished(job) {
		admission, err := gate.Acquire(ctx, repository, holder, false)
		if err != nil {
			return err
		}

		if admission != repositoryaccess.Admitted {
			return reconcilex.RequeueAfter(2 * time.Second)
		}
	}

	if condition := repoobj.JobCondition(job, batchv1.JobFailed); condition != nil && condition.Status == corev1.ConditionTrue {
		result, found, err := readCheckoutResult(ctx, r.APIReader, job)
		if err != nil {
			return err
		}

		message := repoobj.CheckoutFailureMessage(job, result)

		err = setRepositoryStorageReady(ctx, r.Client, repository, metav1.ConditionFalse, "BootstrapFailed", message, claim.Name, nil)
		if err != nil {
			return err
		}

		if found {
			err := setRepositorySubmodulesReady(ctx, r.Client, repository, result.SubmoduleFailures)
			if err != nil {
				return err
			}
		}

		return gate.Release(ctx, repository, holder.Key())
	}

	if condition := repoobj.JobCondition(job, batchv1.JobComplete); condition != nil && condition.Status == corev1.ConditionTrue {
		result, found, err := readCheckoutResult(ctx, r.APIReader, job)
		if err != nil {
			return err
		}

		err = setRepositoryStorageReady(ctx, r.Client, repository, metav1.ConditionTrue, "RepositoryReady", "Repository Git content is ready", claim.Name, job.Status.CompletionTime)
		if err != nil {
			return err
		}

		if found {
			err := setRepositorySubmodulesReady(ctx, r.Client, repository, result.SubmoduleFailures)
			if err != nil {
				return err
			}
		}

		return gate.Release(ctx, repository, holder.Key())
	}

	message := "Repository bootstrap Job is running"

	if job.Status.Failed > 0 {
		result, _, err := readCheckoutResult(ctx, r.APIReader, job)
		if err != nil {
			return err
		}

		message = fmt.Sprintf("Repository bootstrap Job is retrying after %d failed attempt(s)", job.Status.Failed)
		if result.Diagnostic != "" {
			message += ": " + result.Diagnostic
		}
	}

	return setRepositoryStorageReady(ctx, r.Client, repository, metav1.ConditionFalse, "Initializing", message, claim.Name, nil)
}

// reconcileDeletionBlocked publishes why a deleting Repository is still
// present. rc holds no Repository finalizer: only Kubernetes garbage collection
// (foreground deletion) or foreign finalizers keep it. rc reports the waits it
// can observe: live Pods using the parent volume, then the owned parent PVC.
func (r *RepositoryReconciler) reconcileDeletionBlocked(ctx context.Context, repository *repositoriesv1alpha1.Repository) error {
	wait, err := r.repositoryDeletionWait(ctx, repository)
	if err != nil {
		return err
	}

	err = r.setDeletionBlocked(ctx, repository, wait)
	if err != nil {
		return err
	}

	if wait == nil {
		return nil
	}

	return reconcilex.RequeueAfter(2 * time.Second)
}

func (r *RepositoryReconciler) repositoryDeletionWait(ctx context.Context, repository *repositoriesv1alpha1.Repository) (*cleanupWait, error) {
	claimName := repository.Status.VolumeClaimName
	if claimName == "" {
		return nil, nil
	}

	consumers, err := volumeclaim.ActivePodsUsingClaim(ctx, r.APIReader, repository.Namespace, claimName)
	if err != nil {
		return nil, fmt.Errorf("list Pods using deleting Repository volume: %w", err)
	}

	if len(consumers) > 0 {
		slices.Sort(consumers)
		return &cleanupWait{reason: repositoriesv1alpha1.DeletionBlockedReasonWaitingForPods, message: "Waiting for Pods using the Repository volume to stop: " + strings.Join(consumers, ", ")}, nil
	}

	claim := new(corev1.PersistentVolumeClaim)

	err = r.APIReader.Get(ctx, client.ObjectKey{Namespace: repository.Namespace, Name: claimName}, claim)
	if errors.IsNotFound(err) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("get deleting Repository PersistentVolumeClaim: %w", err)
	}

	if !metav1.IsControlledBy(claim, repository) {
		return nil, nil
	}

	return &cleanupWait{reason: repositoriesv1alpha1.DeletionBlockedReasonWaitingForVolume, message: fmt.Sprintf("Waiting for PersistentVolumeClaim %s to be deleted", claim.Name)}, nil
}

// setDeletionBlocked writes DeletionBlocked only while the Repository is
// deleting. A nil wait removes the condition.
func (r *RepositoryReconciler) setDeletionBlocked(ctx context.Context, repository *repositoriesv1alpha1.Repository, wait *cleanupWait) error {
	return reconcilex.PatchStatusOnConflict(
		ctx,
		r.APIReader,
		r.Status(),
		client.ObjectKeyFromObject(repository),
		func() *repositoriesv1alpha1.Repository { return new(repositoriesv1alpha1.Repository) },
		func(current *repositoriesv1alpha1.Repository) (bool, error) {
			if current.UID != repository.UID || current.DeletionTimestamp.IsZero() {
				return false, nil
			}

			before := append([]metav1.Condition(nil), current.Status.Conditions...)

			if wait == nil {
				meta.RemoveStatusCondition(&current.Status.Conditions, repositoriesv1alpha1.RepositoryConditionDeletionBlocked)
			} else {
				conditions.Set(&current.Status.Conditions, current.Generation, repositoriesv1alpha1.RepositoryConditionDeletionBlocked, metav1.ConditionTrue, wait.reason, wait.message)
			}

			return !slices.Equal(current.Status.Conditions, before), nil
		},
		reconcilex.WithOptimisticLock(),
	)
}
