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
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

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
	resourceKind:  "WorktreeExec",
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
	runner := oneShotJobRunner[*repositoriesv1alpha1.WorktreeExec]{
		client:           r.Client,
		apiReader:        r.APIReader,
		scheme:           r.Scheme,
		status:           worktreeExecStatus,
		requeueAfter:     worktreeExecDependencyRequeue,
		observeErrPrefix: "observe Worktree Exec Job",
		ownerErrPrefix:   "set WorktreeExec owner on Job",
		createErrPrefix:  "create Worktree Exec Job",
		release: func(ctx context.Context, exec *repositoriesv1alpha1.WorktreeExec) (bool, error) {
			return true, r.releaseClaim(ctx, exec)
		},
		preObserve: func(ctx context.Context, exec *repositoriesv1alpha1.WorktreeExec) (ctrl.Result, bool, error) {
			if len(exec.Spec.Command) == 0 || exec.Spec.Command[0] == "" {
				return ctrl.Result{}, true, r.setSucceeded(ctx, exec, metav1.ConditionFalse, "InvalidCommand", "Command must contain a non-empty executable", "")
			}

			return ctrl.Result{}, false, nil
		},
		onJobPresent:  r.handleJobPresent,
		onJobLost:     r.handleJobLost,
		prepareCreate: r.prepareCreate,
	}

	return runner.reconcile(ctx, req)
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

func (r *WorktreeExecReconciler) handleJobPresent(
	ctx context.Context,
	exec *repositoriesv1alpha1.WorktreeExec,
	condition *metav1.Condition,
	job *batchv1.Job,
) (ctrl.Result, error) {
	if reason, message, stopping := worktreeExecStoppingFailure(condition); stopping {
		if job.DeletionTimestamp.IsZero() {
			return ctrl.Result{RequeueAfter: worktreeExecDependencyRequeue}, r.stopJobAndFail(ctx, exec, job, reason, message)
		}

		return ctrl.Result{RequeueAfter: worktreeExecDependencyRequeue}, nil
	}

	if jobFinished(job) {
		return ctrl.Result{}, r.reflectJobStatus(ctx, exec, job)
	}

	worktree, err := r.readyWorktree(ctx, exec)
	if err != nil {
		return ctrl.Result{RequeueAfter: worktreeExecDependencyRequeue}, r.stopJobAndFail(ctx, exec, job, "WorktreeUnavailable", err.Error())
	}

	acquired, err := r.acquireClaim(ctx, exec, worktree)
	if err != nil {
		return ctrl.Result{RequeueAfter: worktreeExecDependencyRequeue}, r.stopJobAndFail(ctx, exec, job, "WriterVerificationFailed", fmt.Sprintf("Worktree writer could not be verified: %v", err))
	}

	if !acquired {
		return ctrl.Result{RequeueAfter: worktreeExecDependencyRequeue}, r.stopJobAndFail(ctx, exec, job, "WriterLost", "Worktree is held by another writer")
	}

	return ctrl.Result{}, r.reflectJobStatus(ctx, exec, job)
}

func (r *WorktreeExecReconciler) handleJobLost(
	ctx context.Context,
	exec *repositoriesv1alpha1.WorktreeExec,
	condition *metav1.Condition,
) (ctrl.Result, error) {
	podsGone, err := r.stopLostJobPods(ctx, exec)
	if err != nil {
		return ctrl.Result{}, err
	}

	if !podsGone {
		err := r.setSucceeded(ctx, exec, metav1.ConditionUnknown, "StoppingAfterJobLost", "Command Job disappeared; waiting for its Pods to stop", exec.Status.JobName)
		if err != nil {
			return ctrl.Result{}, err
		}

		return ctrl.Result{RequeueAfter: worktreeExecDependencyRequeue}, nil
	}

	err = r.releaseClaim(ctx, exec)
	if err != nil {
		return ctrl.Result{}, err
	}

	if reason, message, stopping := worktreeExecStoppingFailure(condition); stopping {
		return ctrl.Result{}, r.setSucceeded(ctx, exec, metav1.ConditionFalse, reason, message, exec.Status.JobName)
	}

	return ctrl.Result{}, r.setSucceeded(ctx, exec, metav1.ConditionFalse, "JobLost", "Command Job disappeared before its terminal result was recorded", exec.Status.JobName)
}

// prepareCreate validates Worktree readiness, acquires the exclusive writer
// holder, and re-reads readiness after admission. Admission already
// compared-and-swapped against the deletion fence, so a Close that commits
// first refuses this exec, and an admitted exec keeps cleanup waiting.
func (r *WorktreeExecReconciler) prepareCreate(
	ctx context.Context,
	exec *repositoriesv1alpha1.WorktreeExec,
) (oneShotPreparedJob[*repositoriesv1alpha1.WorktreeExec], ctrl.Result, error) {
	worktree, err := r.readyWorktree(ctx, exec)
	if err != nil {
		if errors.Is(err, errWorktreeNotReady) {
			statusErr := r.setSucceeded(ctx, exec, metav1.ConditionUnknown, "WorktreeNotReady", err.Error(), "")
			if statusErr != nil {
				return oneShotPreparedJob[*repositoriesv1alpha1.WorktreeExec]{}, ctrl.Result{}, statusErr
			}

			return oneShotPreparedJob[*repositoriesv1alpha1.WorktreeExec]{}, ctrl.Result{RequeueAfter: worktreeExecDependencyRequeue}, nil
		}

		return oneShotPreparedJob[*repositoriesv1alpha1.WorktreeExec]{}, ctrl.Result{}, r.setSucceeded(ctx, exec, metav1.ConditionFalse, "WorktreeUnavailable", err.Error(), "")
	}

	acquired, err := r.acquireClaim(ctx, exec, worktree)
	if err != nil {
		return oneShotPreparedJob[*repositoriesv1alpha1.WorktreeExec]{}, ctrl.Result{}, err
	}

	if !acquired {
		err := r.setSucceeded(ctx, exec, metav1.ConditionUnknown, "WaitingForWorktree", "Another runtime or exec is using the Worktree", "")
		if err != nil {
			return oneShotPreparedJob[*repositoriesv1alpha1.WorktreeExec]{}, ctrl.Result{}, err
		}

		return oneShotPreparedJob[*repositoriesv1alpha1.WorktreeExec]{}, ctrl.Result{RequeueAfter: worktreeExecDependencyRequeue}, nil
	}

	current, err := r.readyWorktree(ctx, exec)
	if err != nil || current.UID != worktree.UID {
		releaseErr := r.releaseClaim(ctx, exec)
		if releaseErr != nil {
			return oneShotPreparedJob[*repositoriesv1alpha1.WorktreeExec]{}, ctrl.Result{}, releaseErr
		}

		return oneShotPreparedJob[*repositoriesv1alpha1.WorktreeExec]{}, ctrl.Result{RequeueAfter: worktreeExecDependencyRequeue}, r.setSucceeded(ctx, exec, metav1.ConditionFalse, "WorktreeUnavailable", "Worktree changed or closed after admitting its writer", "")
	}

	return oneShotPreparedJob[*repositoriesv1alpha1.WorktreeExec]{
		job: worktreeExecJob(exec, worktree, r.RunnerImage),
		onPrepareError: func(ctx context.Context) {
			_ = r.releaseClaim(ctx, exec)
		},
		afterCreate: func(ctx context.Context, exec *repositoriesv1alpha1.WorktreeExec, job *batchv1.Job) (ctrl.Result, error) {
			logf.FromContext(ctx).Info("Created Worktree Exec Job", "name", job.Name, "worktree", worktree.Name)
			return ctrl.Result{}, r.setSucceeded(ctx, exec, metav1.ConditionUnknown, "JobCreated", "Command Job was created", job.Name)
		},
	}, ctrl.Result{}, nil
}

func (r *WorktreeExecReconciler) stopLostJobPods(ctx context.Context, exec *repositoriesv1alpha1.WorktreeExec) (bool, error) {
	pods := new(corev1.PodList)

	err := r.List(ctx, pods, client.InNamespace(exec.Namespace), client.MatchingLabels{"job-name": exec.Status.JobName})
	if err != nil {
		return false, fmt.Errorf("list Pods for lost Worktree Exec Job: %w", err)
	}

	if len(pods.Items) == 0 {
		return true, nil
	}

	foreground := metav1.DeletePropagationForeground

	for index := range pods.Items {
		pod := &pods.Items[index]

		err := r.Delete(ctx, pod, &client.DeleteOptions{PropagationPolicy: &foreground})
		if err != nil && !apierrors.IsNotFound(err) {
			return false, fmt.Errorf("stop Pod %q for lost Worktree Exec Job: %w", pod.Name, err)
		}
	}

	return false, nil
}

func (r *WorktreeExecReconciler) stopJobAndFail(
	ctx context.Context,
	exec *repositoriesv1alpha1.WorktreeExec,
	job *batchv1.Job,
	reason string,
	message string,
) error {
	foreground := metav1.DeletePropagationForeground

	err := r.Delete(ctx, job, &client.DeleteOptions{PropagationPolicy: &foreground})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("stop Worktree Exec Job safely: %w", err)
	}

	return r.setSucceeded(ctx, exec, metav1.ConditionUnknown, "StoppingAfter"+reason, message, job.Name)
}

func worktreeExecStoppingFailure(condition *metav1.Condition) (string, string, bool) {
	if condition == nil || condition.Status != metav1.ConditionUnknown {
		return "", "", false
	}

	switch condition.Reason {
	case "StoppingAfterJobLost":
		return "JobLost", condition.Message, true
	case "StoppingAfterWorktreeUnavailable":
		return "WorktreeUnavailable", condition.Message, true
	case "StoppingAfterWriterLost", "StoppingAfterWriteLeaseLost":
		return "WriterLost", condition.Message, true
	case "StoppingAfterWriterVerificationFailed", "StoppingAfterWriteLeaseVerificationFailed":
		return "WriterVerificationFailed", condition.Message, true
	default:
		return "", "", false
	}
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

	result, err := r.access().Admit(ctx, worktree, exec, execHolder(exec))
	if err != nil {
		return false, fmt.Errorf("admit Worktree writer: %w", err)
	}

	return result.Admitted || result.Held, nil
}

// releaseClaim drops this exec's writer holder after its Pods have stopped,
// and deletes a legacy write Lease an older controller created for it.
func (r *WorktreeExecReconciler) releaseClaim(ctx context.Context, exec *repositoriesv1alpha1.WorktreeExec) error {
	key := client.ObjectKey{Namespace: exec.Namespace, Name: exec.Spec.WorktreeRef.Name}

	err := r.access().Release(ctx, key, "", execHolder(exec).Key())
	if err != nil {
		return fmt.Errorf("release Worktree writer: %w", err)
	}

	return worktrees.ReleaseLegacyWriteLeases(ctx, r.Client, r.APIReader, exec.Namespace, exec.Name, exec.UID, nil)
}

func (r *WorktreeExecReconciler) access() worktrees.MountAccess {
	return worktrees.MountAccess{Client: r.Client, Reader: r.APIReader}
}

func execHolder(exec *repositoriesv1alpha1.WorktreeExec) holdset.Holder {
	return holdset.HolderFor(worktrees.KindWorktreeExec, exec, worktrees.Write)
}

func worktreeExecJob(exec *repositoriesv1alpha1.WorktreeExec, worktree *repositoriesv1alpha1.Worktree, runnerImage string) *batchv1.Job {
	backoffLimit := int32(0)
	ttl := execJobTTLSeconds
	allowPrivilegeEscalation := false
	root := worktrees.VolumeRootMountPath(worktree.Name)

	workingDirectory := worktrees.NativeWorktreeMountPath(worktree.Name)

	if worktree.Status.WorktreePath == workerMountPath {
		workingDirectory = root
	}

	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: exec.Name, Namespace: exec.Namespace},
		Spec: batchv1.JobSpec{
			BackoffLimit: &backoffLimit, TTLSecondsAfterFinished: &ttl,
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				RestartPolicy: corev1.RestartPolicyNever, SecurityContext: rcplatform.AgentPodSecurityContext(),
				Containers: []corev1.Container{{
					Name: "exec", Image: runnerImage, Command: []string{exec.Spec.Command[0]}, Args: append([]string(nil), exec.Spec.Command[1:]...), WorkingDir: workingDirectory,
					SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: &allowPrivilegeEscalation, Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{allCapabilitiesDrop}}},
					VolumeMounts:    []corev1.VolumeMount{{Name: workerVolumeName, MountPath: root}},
				}},
				Volumes: []corev1.Volume{{Name: workerVolumeName, VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: worktree.Status.VolumeClaimName}}}},
			}},
		},
	}
}

func (r *WorktreeExecReconciler) reflectJobStatus(ctx context.Context, exec *repositoriesv1alpha1.WorktreeExec, job *batchv1.Job) error {
	if status, reason, message, terminal := terminalJobOutcome(job); terminal {
		err := r.releaseClaim(ctx, exec)
		if err != nil {
			return err
		}

		return worktreeExecStatus.setAt(ctx, r.Client, client.ObjectKeyFromObject(exec), status, reason, message, job.Name, jobCompletionTime(job))
	}

	return r.setSucceeded(ctx, exec, metav1.ConditionUnknown, "CommandRunning", "Command has not completed", job.Name)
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
