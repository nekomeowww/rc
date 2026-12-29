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

package worktreectrl

import (
	"fmt"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/oneshot"
	"github.com/nekomeowww/rc/internal/metrics"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// Reasons of the CheckoutReady condition.
const (
	reasonCheckoutReady       = "CheckoutReady"
	reasonInitializing        = "Initializing"
	reasonVolumeDetaching     = "VolumeDetaching"
	reasonWaitingForWorkspace = "WaitingForWorkspace"
)

// NOTICE: a finished bootstrap Job is kept for three days for inspection,
// then Kubernetes deletes it. CheckoutReady stays True without it.
const bootstrapJobTTLSeconds = int32(3 * 24 * 60 * 60)

// CheckoutPhase owns CheckoutReady: the Git checkout in the child volume.
type CheckoutPhase struct {
	runnerImage string
	metrics     *metrics.RepositoryMetrics
}

// NewCheckoutPhaseParams are the dependencies of CheckoutPhase.
type NewCheckoutPhaseParams struct {
	// RunnerImage runs the bootstrap checkout.
	RunnerImage string
	Metrics     *metrics.RepositoryMetrics
}

// NewCheckoutPhase returns the constructor of CheckoutPhase.
func NewCheckoutPhase() func(params NewCheckoutPhaseParams) (*CheckoutPhase, error) {
	return func(params NewCheckoutPhaseParams) (*CheckoutPhase, error) {
		return &CheckoutPhase{
			runnerImage: params.RunnerImage,
			metrics:     params.Metrics,
		}, nil
	}
}

// Observe reports the recorded CheckoutReady.
func (p *CheckoutPhase) Observe(req *pass) (reconcilex.Observation, error) {
	worktree := req.Object()
	if req.recordedCheckout == nil && checkedOut(worktree) {
		return reconcilex.Healthy(reasonCheckoutReady, "Child volume and isolated Git checkout are ready"), nil
	}

	return recorded(worktree, repositoriesv1alpha1.WorktreeConditionCheckoutReady, reconcilex.TrueIsHealthy), nil
}

// checkedOut reports a recorded checkout. The checkout runs once per
// Worktree, so the result stays after the bootstrap Job is deleted. A
// Worktree that lost the record runs the Job again, which skips a volume it
// already checked out (see repoobj.WorktreeBootstrapScript).
func checkedOut(worktree *repositoriesv1alpha1.Worktree) bool {
	return meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionCheckoutReady)
}

func bootstrapFailed(req *pass) bool {
	return req.recordedCheckout != nil && req.recordedCheckout.Reason == string(repositoriesv1alpha1.WorktreeReasonBootstrapFailed)
}

func jobFailed(job *batchv1.Job) bool {
	failed := repoobj.JobCondition(job, batchv1.JobFailed)
	return failed != nil && failed.Status == corev1.ConditionTrue
}

// Act runs the bootstrap Job once and records its result. A
// Worktree of a Temporary Workspace is checked out by the Workspace runtime
// instead, and this reads the result from its Pods.
func (p *CheckoutPhase) Act(req *pass) (reconcilex.Observation, error) {
	worktree := req.Object()
	deferred := worktreeobj.Deferred(worktree)

	worktree.Status.JobName = ""
	if !deferred {
		worktree.Status.JobName = repoobj.WorktreeBootstrapJobName(worktree)
	}

	job, err := req.Get[batchv1.Job](client.ObjectKey{Namespace: worktree.Namespace, Name: repoobj.WorktreeBootstrapJobName(worktree)})
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if checkedOut(worktree) {
		return reconcilex.Observation{}, nil
	}

	retry, retryPending := worktreeobj.PendingBootstrapRetry(worktree)

	if job == nil {
		return p.actWithoutJob(req, deferred, retry, retryPending)
	}

	if !metav1.IsControlledBy(job, worktree) {
		return reconcilex.Unhealthy(repositoriesv1alpha1.WorktreeReasonBootstrapJobConflict, "A bootstrap Job with the expected name is not owned by this Worktree"), nil
	}

	if retryPending && !deferred {
		obs, handled, err := reconcileRetryJob(req, job, retry)
		if handled || err != nil {
			return obs, err
		}
	}

	if path := job.Annotations[repoobj.WorktreePathAnnotation]; path != "" {
		worktree.Status.WorktreePath = path
	}

	if failed := repoobj.JobCondition(job, batchv1.JobFailed); failed != nil && failed.Status == corev1.ConditionTrue {
		message := failed.Message
		if message == "" {
			message = "Worktree bootstrap Job failed"
		}

		if req.recordedCheckout == nil || req.recordedCheckout.Reason != string(repositoriesv1alpha1.WorktreeReasonBootstrapFailed) {
			p.metrics.RecordWorktreeBootstrapOutcome(req, metrics.WorktreeOutcomeFailure)
		}

		return reconcilex.Unhealthy(repositoriesv1alpha1.WorktreeReasonBootstrapFailed, "%s", message), nil
	}

	if complete := repoobj.JobCondition(job, batchv1.JobComplete); complete != nil && complete.Status == corev1.ConditionTrue {
		// NOTICE: publishing CheckoutReady opens the child RWO volume to
		// Workspaces on other nodes. Confirm outside the cache that the
		// bootstrap node has finished unmounting and detaching the
		// VolumeAttachment first.
		attached, err := volumeclaim.ClaimHasVolumeAttachment(req, req.Kube().LiveReader(), req.claim)
		if err != nil {
			return reconcilex.Observation{}, err
		}

		if attached {
			return reconcilex.Unhealthy(reasonVolumeDetaching, "Waiting for bootstrap volume attachment to detach"), nil
		}

		if !complete.LastTransitionTime.IsZero() {
			p.metrics.RecordVolumeDetachDuration(req, metrics.VolumeKindWorktree, req.Now().Sub(complete.LastTransitionTime.Time))
		}

		p.metrics.RecordWorktreeBootstrapOutcome(req, metrics.WorktreeOutcomeSuccess)

		return reconcilex.Healthy(reasonCheckoutReady, "Child volume and isolated Git checkout are ready"), nil
	}

	return reconcilex.Unhealthy(reasonInitializing, "Worktree bootstrap Job is running"), nil
}

func (p *CheckoutPhase) actWithoutJob(req *pass, deferred bool, retry worktreeobj.BootstrapRetry, retryPending bool) (reconcilex.Observation, error) {
	if deferred {
		return observeWorkspaceCheckout(req)
	}

	if !retryPending && bootstrapFailed(req) {
		return reconcilex.Observation{}, nil
	}

	if retryPending {
		// NOTICE: confirm outside the cache that no Pod or VolumeAttachment
		// from the previous failed bootstrap remains before creating the
		// retry Job.
		wait, err := podsWait(req.Pass, req.Kube().LiveReader(), req.claim.Name)
		if err != nil {
			return reconcilex.Observation{}, err
		}

		attached, err := volumeclaim.ClaimHasVolumeAttachment(req, req.Kube().LiveReader(), req.claim)
		if err != nil {
			return reconcilex.Observation{}, err
		}

		if wait != nil || attached {
			return reconcilex.Unhealthy(reasonVolumeDetaching, "Waiting for previous bootstrap volume attachment to detach before retry"), nil
		}

		req.Object().Status.ObservedBootstrapRetry = retry.Raw
	}

	return p.startBootstrap(req)
}

func reconcileRetryJob(req *pass, job *batchv1.Job, retry worktreeobj.BootstrapRetry) (reconcilex.Observation, bool, error) {
	if job.Annotations[worktreeobj.BootstrapRetryAnnotation] == retry.Raw {
		req.Object().Status.ObservedBootstrapRetry = retry.Raw
		return reconcilex.Observation{}, false, nil
	}

	if !bootstrapFailed(req) && !jobFailed(job) {
		return reconcilex.Observation{}, false, nil
	}

	if job.DeletionTimestamp.IsZero() {
		err := req.Kube().Client().Delete(req, job, client.PropagationPolicy(metav1.DeletePropagationBackground))
		if err != nil && !apierrors.IsNotFound(err) {
			return reconcilex.Observation{}, true, fmt.Errorf("delete failed Worktree bootstrap Job for retry: %w", err)
		}
	}

	return reconcilex.Unhealthy(reasonInitializing, "Deleting failed bootstrap Job before retry"), true, nil
}

// startBootstrap creates the bootstrap Job. A new Job always checks out in
// the cloned Repository root, so it records that path, even for a Worktree
// whose status still names the legacy nested path.
func (p *CheckoutPhase) startBootstrap(req *pass) (reconcilex.Observation, error) {
	worktree := req.Object()

	job := repoobj.BuildWorktreeBootstrapJob(worktree, req.claim.Name, p.runnerImage)

	err := oneshot.CreateJob(req.Pass, job)
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("create Worktree bootstrap Job: %w", err)
	}

	worktree.Status.WorktreePath = repoobj.WorkerMountPath

	return reconcilex.Unhealthy(reasonInitializing, "Worktree bootstrap Job is running"), nil
}

// expireBootstrapJob sets the TTL of a finished bootstrap Job once its
// result is recorded.
func expireBootstrapJob(req *pass) (reconcilex.Observation, error) {
	// The Job is the only evidence of the checkout result until status
	// records it; a TTL that deleted it first would let a restart run the
	// checkout again on an existing branch.
	if !resultRecorded(req.recordedCheckout) {
		return reconcilex.Observation{}, nil
	}

	if _, pending := worktreeobj.PendingBootstrapRetry(req.Object()); pending {
		return reconcilex.Observation{}, nil
	}

	worktree := req.Object()

	job, err := req.Get[batchv1.Job](client.ObjectKey{Namespace: worktree.Namespace, Name: repoobj.WorktreeBootstrapJobName(worktree)})
	if err != nil || job == nil || !metav1.IsControlledBy(job, worktree) || !repoobj.JobFinished(job) {
		return reconcilex.Observation{}, err
	}

	if job.Spec.TTLSecondsAfterFinished != nil || !job.DeletionTimestamp.IsZero() {
		return reconcilex.Observation{}, nil
	}

	next := job.DeepCopy()
	next.Spec.TTLSecondsAfterFinished = new(bootstrapJobTTLSeconds)

	err = req.Kube().Client().Patch(req, next, client.MergeFromWithOptions(job, client.MergeFromWithOptimisticLock{}))
	if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
		// A changed Job's event starts the next pass.
		return reconcilex.Observation{}, nil
	}

	if err != nil {
		// NOTICE: the TTL only cleans up. A pass error would turn Ready
		// Unknown and block every Workspace that mounts this Worktree, so
		// the failure is logged and the next pass tries again.
		logf.FromContext(req).Error(err, "Could not set Worktree bootstrap Job TTL", "job", job.Name)
	}

	return reconcilex.Observation{}, nil
}

// resultRecorded reports a CheckoutReady condition, as read at the start of
// the pass, that holds the bootstrap Job's final result.
func resultRecorded(condition *metav1.Condition) bool {
	return condition != nil && (condition.Status == metav1.ConditionTrue || condition.Reason == string(repositoriesv1alpha1.WorktreeReasonBootstrapFailed))
}

// observeWorkspaceCheckout reads the checkout result of a Temporary
// Workspace Worktree from the Pods that mount its child volume.
func observeWorkspaceCheckout(req *pass) (reconcilex.Observation, error) {
	worktree := req.Object()

	pods, err := req.List[corev1.PodList](client.InNamespace(worktree.Namespace))
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("list Pods while observing Workspace Worktree initialization: %w", err)
	}

	containerName := worktreeobj.ContainerName(worktree.Namespace, worktree.Name, worktree.UID)
	generatedWorkspace := worktree.Labels[worktreeobj.GeneratedForLabel]
	initializing := false
	failedMessage := ""

	for index := range pods.Items {
		pod := &pods.Items[index]
		if !repoobj.PodUsesPersistentVolumeClaim(pod, req.claim.Name) {
			continue
		}

		if generatedWorkspace != "" && pod.Spec.OS != nil && pod.Spec.OS.Name == corev1.Windows && pod.Labels[metadata.LabelWorkspace] == generatedWorkspace {
			// Windows runs lifecycle initialization before starting rc-kube in
			// its main container, not in Kubernetes init containers. Its health
			// probe can succeed only after every initializer has completed.
			if pod.Status.Phase == corev1.PodRunning && podReady(pod) {
				return reconcilex.Healthy(reasonCheckoutReady, "Windows Workspace initialized the isolated Git checkout"), nil
			}

			initializing = true
		}

		for _, status := range pod.Status.InitContainerStatuses {
			if status.Name != containerName {
				continue
			}

			terminated := status.State.Terminated
			if terminated == nil && status.State.Waiting != nil {
				terminated = status.LastTerminationState.Terminated
			}

			switch {
			case terminated == nil:
				initializing = true
			case terminated.ExitCode == 0:
				return reconcilex.Healthy(reasonCheckoutReady, "Workspace runtime initialized the isolated Git checkout"), nil
			default:
				failedMessage = fmt.Sprintf("Workspace bootstrap init container exited with code %d", terminated.ExitCode)
			}
		}
	}

	switch {
	case failedMessage != "":
		return reconcilex.Unhealthy(repositoriesv1alpha1.WorktreeReasonBootstrapFailed, "%s", failedMessage), nil
	case initializing:
		return reconcilex.Unhealthy(reasonInitializing, "Workspace bootstrap init container is running"), nil
	default:
		return reconcilex.Unhealthy(reasonWaitingForWorkspace, "Child volume is waiting for a Workspace runtime to initialize its Git branch"), nil
	}
}

// podReady reports a Pod whose Ready condition is True.
func podReady(pod *corev1.Pod) bool {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady {
			return condition.Status == corev1.ConditionTrue
		}
	}

	return false
}
