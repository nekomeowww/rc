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

	batchv1 "k8s.io/api/batch/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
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
	resourceKind:  "RepositoryExec",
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
	runner := oneShotJobRunner[*repositoriesv1alpha1.RepositoryExec]{
		client:           r.Client,
		apiReader:        r.APIReader,
		scheme:           r.Scheme,
		status:           repositoryExecStatus,
		finalizer:        repositoryOperationFinalizer,
		observeErrPrefix: "observe Repository Exec Job",
		ownerErrPrefix:   "set RepositoryExec owner on Job",
		createErrPrefix:  "create Repository Exec Job",
		release: func(ctx context.Context, exec *repositoriesv1alpha1.RepositoryExec) (bool, error) {
			holder := repositoryaccess.Holder(repositoryaccess.KindRepositoryExec, exec, repositoryaccess.Write)
			return releaseRepositoryOperation(ctx, r.Client, r.APIReader, exec, exec.Spec.RepositoryRef.Name, holder.Key(), exec.Status.JobName)
		},
		prepareCreate: r.prepareCreate,
	}

	return reconcilex.ResultFromError(runner.reconcile(ctx, req))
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

func (r *RepositoryExecReconciler) prepareCreate(
	ctx context.Context,
	exec *repositoriesv1alpha1.RepositoryExec,
) (oneShotPreparedJob[*repositoriesv1alpha1.RepositoryExec], error) {
	repository := new(repositoriesv1alpha1.Repository)
	repositoryKey := types.NamespacedName{Name: exec.Spec.RepositoryRef.Name, Namespace: exec.Namespace}

	err := r.Get(ctx, repositoryKey, repository)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return oneShotPreparedJob[*repositoriesv1alpha1.RepositoryExec]{}, r.setSucceeded(ctx, exec, metav1.ConditionFalse, "RepositoryNotFound", "Referenced Repository does not exist", "")
		}

		return oneShotPreparedJob[*repositoriesv1alpha1.RepositoryExec]{}, fmt.Errorf("get Repository: %w", err)
	}

	// A command must not run later against a parent that recovers after the
	// caller gave up, so a failed parent ends this one-shot execution.
	if message, failed := repositoryaccess.Failure(repository); failed {
		return oneShotPreparedJob[*repositoriesv1alpha1.RepositoryExec]{}, r.setSucceeded(ctx, exec, metav1.ConditionFalse, repositoryaccess.FailedReason, message, "")
	}

	if !conditions.ReadyAtGeneration(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady, repository.Generation, repository.Status.ObservedGeneration) || repository.Status.VolumeClaimName == "" {
		err := r.setSucceeded(ctx, exec, metav1.ConditionUnknown, "RepositoryNotReady", "Referenced Repository parent volume is not ready", "")
		if err != nil {
			return oneShotPreparedJob[*repositoriesv1alpha1.RepositoryExec]{}, err
		}

		return oneShotPreparedJob[*repositoriesv1alpha1.RepositoryExec]{}, reconcilex.RequeueAfter(2 * time.Second)
	}

	// Ensure Repository ownership even for manifests applied directly without
	// rcctl so deleting the Repository garbage-collects this exec and its
	// Job/Pods before PVC protection can stall deletion.
	err = ensureParentOwnerReference(ctx, r.Client, r.Scheme, repository, exec)
	if err != nil {
		return oneShotPreparedJob[*repositoriesv1alpha1.RepositoryExec]{}, fmt.Errorf("ensure Repository owner on RepositoryExec: %w", err)
	}

	holder := repositoryaccess.Holder(repositoryaccess.KindRepositoryExec, exec, repositoryaccess.Write)

	admission, err := (repositoryaccess.Gate{Client: r.Client, Reader: r.APIReader}).Acquire(ctx, repository, holder, true)
	if err != nil {
		return oneShotPreparedJob[*repositoriesv1alpha1.RepositoryExec]{}, err
	}

	if admission != repositoryaccess.Admitted {
		statusErr := r.setSucceeded(ctx, exec, metav1.ConditionUnknown, "WaitingForRepository", "Repository is in use", "")
		if statusErr != nil {
			return oneShotPreparedJob[*repositoriesv1alpha1.RepositoryExec]{}, statusErr
		}

		return oneShotPreparedJob[*repositoriesv1alpha1.RepositoryExec]{}, reconcilex.RequeueAfter(2 * time.Second)
	}

	return oneShotPreparedJob[*repositoriesv1alpha1.RepositoryExec]{
		job: repoobj.BuildRepositoryExecJob(exec, repository, r.RunnerImage),
		afterCreate: func(ctx context.Context, exec *repositoriesv1alpha1.RepositoryExec, job *batchv1.Job) error {
			logf.FromContext(ctx).Info("Created Repository Exec Job", "name", job.Name, "repository", repository.Name)
			return r.setSucceeded(ctx, exec, metav1.ConditionUnknown, "JobCreated", "Command Job was created", job.Name)
		},
	}, nil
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

func ensureParentOwnerReference(
	ctx context.Context,
	kubeClient client.Client,
	scheme *runtime.Scheme,
	owner client.Object,
	dependent client.Object,
) error {
	if owner.GetUID() == "" {
		return nil
	}

	for _, existing := range dependent.GetOwnerReferences() {
		if existing.UID == owner.GetUID() {
			return nil
		}
	}

	before, ok := dependent.DeepCopyObject().(client.Object)
	if !ok {
		return fmt.Errorf("deep copy %T for owner reference patch", dependent)
	}

	err := controllerutil.SetOwnerReference(owner, dependent, scheme)
	if err != nil {
		return fmt.Errorf("set owner reference: %w", err)
	}

	err = kubeClient.Patch(ctx, dependent, client.MergeFrom(before))
	if err != nil {
		return fmt.Errorf("patch owner references on %s/%s: %w", dependent.GetNamespace(), dependent.GetName(), err)
	}

	return nil
}
