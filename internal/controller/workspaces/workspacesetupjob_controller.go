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

package workspaces

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nekomeowww/rc/envbuild/pkg/report"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	envbuilder "github.com/nekomeowww/rc/envbuild/pkg/builder"
	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
	"github.com/nekomeowww/rc/internal/version"
)

// NOTICE: These intervals poll for changes no watch reports. The controller
// watches WorkspaceSetupJobs and their Jobs only (SetupWithManager): a queued
// WorkspaceSetupJob is not woken when another build frees a slot, and a Pod
// that stays Unschedulable changes no Job status. The 30s poll keeps the slot
// release close to DefaultUnschedulableSlotReleaseGrace (2m).
const (
	setupJobQueueRequeueAfter         = 10 * time.Second
	setupJobUnschedulableRequeueAfter = 30 * time.Second
)

// WorkspaceSetupJobReconciler reconciles a WorkspaceSetupJob object.
type WorkspaceSetupJobReconciler struct {
	client.Client
	Scheme        *runtime.Scheme
	EnvBuildImage string
	// SetupRuntimeClassName is the sandboxing RuntimeClass, gVisor in
	// production, that root setups run under.
	SetupRuntimeClassName string
	// AllowDefaultSetupRuntime lets root setups run under the cluster default
	// runtime when SetupRuntimeClassName is empty. Development only, for
	// example kind e2e clusters.
	AllowDefaultSetupRuntime bool
	Concurrency              SetupJobConcurrencyConfig
	Clock                    func() time.Time
}

// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspacesetupjobs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspacesetupjobs/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspacesetupjobs/finalizers,verbs=update
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspacesetups,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=configmaps,verbs=get;list;watch;create

// Reconcile drives a WorkspaceSetupJob through Pending -> Building -> Succeeded|Failed|Cancelled.
func (r *WorkspaceSetupJobReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	setupJob := new(workspacesv1alpha1.WorkspaceSetupJob)
	if err := r.Get(ctx, req.NamespacedName, setupJob); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if setupJob.Status.Phase.IsTerminal() {
		return ctrl.Result{}, nil
	}

	now := r.now()
	before := setupJob.DeepCopy()
	setupJob.Status.ObservedGeneration = setupJob.Generation

	// Handle cancellation via deletion timestamp before terminal completion.
	if !setupJob.DeletionTimestamp.IsZero() {
		setSetupJobTerminalStatus(
			setupJob,
			workspacesv1alpha1.WorkspaceSetupJobPhaseCancelled,
			ReasonSetupJobCancelled,
			"WorkspaceSetupJob was deleted before completion",
			now,
		)
		return r.persistStatus(ctx, before, setupJob, 0)
	}

	// Step 1: Parse and validate EnvSpec JSON, deriving deterministic keys & Job name.
	parsed, buildKey, contentHash, err := ComputeSetupJobKeys(setupJob.Spec)
	if err != nil {
		setSetupJobTerminalStatus(
			setupJob,
			workspacesv1alpha1.WorkspaceSetupJobPhaseFailed,
			ReasonSetupJobInvalidSpec,
			truncateString(fmt.Sprintf("Invalid EnvSpec JSON: %v", err), 1024),
			now,
		)
		return r.persistStatus(ctx, before, setupJob, 0)
	}

	if setupJob.Status.BuildKey == "" {
		setupJob.Status.BuildKey = buildKey
	}
	if setupJob.Status.ContentHash == "" {
		setupJob.Status.ContentHash = contentHash
	}
	jobName := setupJob.Status.JobName
	if jobName == "" {
		jobName = DeriveSetupJobBatchName(setupJob.Name, setupJob.UID, buildKey)
		setupJob.Status.JobName = jobName
	}

	// Step 2: Check whether the owned batch/v1 Job already exists.
	batchJob := new(batchv1.Job)
	err = r.Get(ctx, types.NamespacedName{
		Namespace: setupJob.Namespace,
		Name:      jobName,
	}, batchJob)
	if apierrors.IsNotFound(err) {
		return r.reconcilePending(ctx, before, setupJob, parsed, jobName, buildKey, now)
	}
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("get batch Job %s/%s: %w", setupJob.Namespace, jobName, err)
	}

	// Step 3: Observe running or finished Job and its Pods.
	jobPods, err := r.listJobPods(ctx, setupJob.Namespace, batchJob.Name)
	if err != nil {
		return ctrl.Result{}, err
	}

	if isBatchJobComplete(batchJob) {
		return r.reconcileSucceeded(ctx, before, setupJob, jobPods, now)
	}
	if failed, failReason, failMsg := isBatchJobFailed(batchJob); failed {
		return r.reconcileFailed(ctx, before, setupJob, jobPods, failReason, failMsg, now)
	}

	// Still Building: check for Unschedulable slot release.
	setupJob.Status.Phase = workspacesv1alpha1.WorkspaceSetupJobPhaseBuilding
	if setupJob.Status.StartTime == nil {
		t := metav1.NewTime(now)
		setupJob.Status.StartTime = &t
	}
	cfg := r.Concurrency.Effective()
	if ShouldReleaseSlot(setupJob, jobPods, now, cfg.UnschedulableGracePeriod) {
		released := metav1.NewTime(now)
		setupJob.Status.SlotReleasedAt = &released
		setupJob.Status.Reason = ReasonSetupJobSlotReleased
		setupJob.Status.Message = "Concurrency slot released because build Pod remained Unschedulable"
		setSetupJobReadyCondition(setupJob, metav1.ConditionFalse, ReasonSetupJobSlotReleased, setupJob.Status.Message)
		log.Info("Released concurrency slot for unschedulable WorkspaceSetupJob", "name", setupJob.Name, "job", batchJob.Name)
		return r.persistStatus(ctx, before, setupJob, 0)
	}

	if setupJob.Status.Reason == "" || setupJob.Status.Reason == ReasonSetupJobPending || setupJob.Status.Reason == ReasonSetupJobQueued {
		setupJob.Status.Reason = ReasonSetupJobBuilding
		setupJob.Status.Message = fmt.Sprintf("Build Job %s is running", batchJob.Name)
	}
	setSetupJobReadyCondition(setupJob, metav1.ConditionFalse, setupJob.Status.Reason, setupJob.Status.Message)

	requeueAfter := time.Duration(0)
	if hasPendingUnschedulablePod(jobPods) {
		requeueAfter = setupJobUnschedulableRequeueAfter
	}

	return r.persistStatus(ctx, before, setupJob, requeueAfter)
}

func (r *WorkspaceSetupJobReconciler) reconcilePending(
	ctx context.Context,
	before *workspacesv1alpha1.WorkspaceSetupJob,
	setupJob *workspacesv1alpha1.WorkspaceSetupJob,
	parsed *envspec.EnvSpec,
	jobName string,
	buildKey string,
	now time.Time,
) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	// Fail closed: the setup runs as root inside the base image, so only a
	// sandboxing RuntimeClass, or an explicit development opt-in, may run it.
	if strings.TrimSpace(r.SetupRuntimeClassName) == "" && !r.AllowDefaultSetupRuntime {
		setSetupJobTerminalStatus(
			setupJob,
			workspacesv1alpha1.WorkspaceSetupJobPhaseFailed,
			ReasonSetupJobRuntimeClassRequired,
			"Root setups require a sandboxing RuntimeClass: start the controller with "+
				"--setup-runtime-class, or with --setup-allow-default-runtime on development clusters only",
			now,
		)
		return r.persistStatus(ctx, before, setupJob, 0)
	}

	// NOTICE: The controller has no BasePresets catalog, so it cannot resolve
	// a base preset to the image the setup runs in. Preset bases fail here
	// until the controller is given a catalog.
	baseImage, err := envbuilder.ResolveBaseImageRef(parsed.Base, nil)
	if err != nil {
		setSetupJobTerminalStatus(
			setupJob,
			workspacesv1alpha1.WorkspaceSetupJobPhaseFailed,
			ReasonSetupJobInvalidSpec,
			truncateString(fmt.Sprintf("Could not resolve EnvSpec base image: %v", err), 1024),
			now,
		)
		return r.persistStatus(ctx, before, setupJob, 0)
	}

	// Fail-closed opt-in Secret validation before admitting or creating the Job.
	secretNames := ReferencedSecretNames(setupJob.Spec)
	secrets := make(map[string]*corev1.Secret, len(secretNames))
	for _, secretName := range secretNames {
		sec := new(corev1.Secret)
		if err := r.Get(ctx, types.NamespacedName{
			Namespace: setupJob.Namespace,
			Name:      secretName,
		}, sec); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return ctrl.Result{}, fmt.Errorf("get referenced Secret %s/%s: %w", setupJob.Namespace, secretName, err)
		}
		secrets[secretName] = sec
	}
	if reason, msg := ValidateBuildSecretOptIn(setupJob.Spec, secrets); reason != "" {
		setSetupJobTerminalStatus(setupJob, workspacesv1alpha1.WorkspaceSetupJobPhaseFailed, reason, msg, now)
		return r.persistStatus(ctx, before, setupJob, 0)
	}

	// Enforce per-namespace and cluster-wide concurrency limits.
	// REVIEW: The list comes from the informer cache, which can lag behind a
	// status update that just moved another WorkspaceSetupJob to Building, so
	// the limits may briefly admit one build too many. Strict limits need an
	// uncached read or a reservation written before the Job is created.
	var allJobs workspacesv1alpha1.WorkspaceSetupJobList
	if err := r.List(ctx, &allJobs); err != nil {
		return ctrl.Result{}, fmt.Errorf("list WorkspaceSetupJobs for concurrency admission: %w", err)
	}
	if admitted, reason, msg := AdmitSetupJob(setupJob, allJobs.Items, r.Concurrency); !admitted {
		setupJob.Status.Phase = workspacesv1alpha1.WorkspaceSetupJobPhasePending
		setupJob.Status.Reason = reason
		setupJob.Status.Message = msg
		setSetupJobReadyCondition(setupJob, metav1.ConditionFalse, reason, msg)
		return r.persistStatus(ctx, before, setupJob, setupJobQueueRequeueAfter)
	}

	rendered, err := RenderSetupJob(RenderSetupJobInput{
		SetupJob:         setupJob,
		JobName:          jobName,
		BuildKey:         buildKey,
		EnvBuildImage:    r.effectiveEnvBuildImage(),
		BaseImage:        baseImage,
		Platform:         parsed.Platform,
		RuntimeClassName: r.SetupRuntimeClassName,
	})
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := r.ensureEnvSpecConfigMap(ctx, setupJob, jobName, buildKey); err != nil {
		return ctrl.Result{}, err
	}
	if err := ctrl.SetControllerReference(setupJob, rendered, r.Scheme); err != nil {
		return ctrl.Result{}, fmt.Errorf("set controller reference on batch Job: %w", err)
	}
	if err := r.Create(ctx, rendered); err != nil && !apierrors.IsAlreadyExists(err) {
		return ctrl.Result{}, fmt.Errorf("create batch Job %s/%s: %w", setupJob.Namespace, jobName, err)
	}
	log.Info("Created WorkspaceSetupJob batch Job", "name", setupJob.Name, "job", jobName)

	startTime := metav1.NewTime(now)
	setupJob.Status.Phase = workspacesv1alpha1.WorkspaceSetupJobPhaseBuilding
	setupJob.Status.Reason = ReasonSetupJobBuilding
	setupJob.Status.Message = fmt.Sprintf("Build Job %s is running", jobName)
	setupJob.Status.StartTime = &startTime
	setSetupJobReadyCondition(setupJob, metav1.ConditionFalse, ReasonSetupJobBuilding, setupJob.Status.Message)

	return r.persistStatus(ctx, before, setupJob, 0)
}

// ensureEnvSpecConfigMap creates the ConfigMap the build stages read the
// EnvSpec from. spec.envSpecJSON is immutable, so an existing ConfigMap is
// adopted as is. The controller reference lets garbage collection remove it
// with the WorkspaceSetupJob.
func (r *WorkspaceSetupJobReconciler) ensureEnvSpecConfigMap(
	ctx context.Context,
	setupJob *workspacesv1alpha1.WorkspaceSetupJob,
	jobName string,
	buildKey string,
) error {
	log := logf.FromContext(ctx)

	configMap := RenderSetupJobEnvSpecConfigMap(setupJob, jobName, buildKey)
	if err := ctrl.SetControllerReference(setupJob, configMap, r.Scheme); err != nil {
		return fmt.Errorf("set controller reference on EnvSpec ConfigMap: %w", err)
	}
	// NOTICE: AlreadyExists is treated as success without a Get, so the manager
	// does not start a cluster-wide ConfigMap informer just for this lookup.
	if err := r.Create(ctx, configMap); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return nil
		}
		return fmt.Errorf("create EnvSpec ConfigMap %s/%s: %w", configMap.Namespace, configMap.Name, err)
	}
	log.Info("Created EnvSpec ConfigMap", "name", setupJob.Name, "configMap", configMap.Name)

	return nil
}

func (r *WorkspaceSetupJobReconciler) reconcileSucceeded(
	ctx context.Context,
	before *workspacesv1alpha1.WorkspaceSetupJob,
	setupJob *workspacesv1alpha1.WorkspaceSetupJob,
	jobPods []corev1.Pod,
	now time.Time,
) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	res, err := DecodeBuildResultFromPods(jobPods)
	if err != nil {
		log.Error(err, "Failed to decode build termination log", "name", setupJob.Name)
	}
	if res != nil {
		ApplyBuildResultToStatus(&setupJob.Status, res)
	}

	if setupJob.Spec.PublishSetups && setupJob.Status.ResolvedEnv != nil {
		for _, overlay := range setupJob.Status.ResolvedEnv.Overlays {
			err := r.upsertWorkspaceSetup(ctx, setupJob, overlay)
			if errors.Is(err, errUnmanagedWorkspaceSetup) {
				setSetupJobTerminalStatus(
					setupJob,
					workspacesv1alpha1.WorkspaceSetupJobPhaseFailed,
					ReasonSetupJobPublishConflict,
					truncateString(err.Error(), 1024),
					now,
				)
				return r.persistStatus(ctx, before, setupJob, 0)
			}
			if err != nil {
				return ctrl.Result{}, err
			}
		}
	}

	msg := "WorkspaceSetupJob completed successfully"
	if setupJob.Status.ResolvedEnv != nil && setupJob.Status.ResolvedEnv.Image != "" {
		msg = fmt.Sprintf("Built %s", setupJob.Status.ResolvedEnv.Image)
	}
	setSetupJobTerminalStatus(
		setupJob,
		workspacesv1alpha1.WorkspaceSetupJobPhaseSucceeded,
		ReasonSetupJobSucceeded,
		truncateString(msg, 1024),
		now,
	)

	return r.persistStatus(ctx, before, setupJob, 0)
}

func (r *WorkspaceSetupJobReconciler) reconcileFailed(
	ctx context.Context,
	before *workspacesv1alpha1.WorkspaceSetupJob,
	setupJob *workspacesv1alpha1.WorkspaceSetupJob,
	jobPods []corev1.Pod,
	jobFailReason string,
	jobFailMsg string,
	now time.Time,
) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	res, err := DecodeBuildResultFromPods(jobPods)
	if err != nil {
		log.Error(err, "Failed to decode failed build termination log", "name", setupJob.Name)
	}
	if res != nil {
		ApplyBuildResultToStatus(&setupJob.Status, res)
	}

	phase := workspacesv1alpha1.WorkspaceSetupJobPhaseFailed
	reason := ReasonSetupJobFailed
	msg := "WorkspaceSetupJob failed"

	if oom, oomSource := DetectJobPodOOM(jobPods); oom {
		reason = ReasonSetupJobOutOfMemory
		msg = fmt.Sprintf("Build failed due to out-of-memory kill in %s", oomSource)
	} else if jobFailReason == "DeadlineExceeded" {
		reason = ReasonSetupJobDeadlineExceeded
		msg = "Build exceeded activeDeadlineSeconds"
	} else if res != nil && res.Phase == report.BuildPhaseCancelled {
		phase = workspacesv1alpha1.WorkspaceSetupJobPhaseCancelled
		reason = ReasonSetupJobCancelled
		msg = "Build was cancelled"
	} else if res != nil && strings.TrimSpace(res.Error) != "" {
		msg = res.Error
	} else if strings.TrimSpace(jobFailMsg) != "" {
		msg = jobFailMsg
	}

	setSetupJobTerminalStatus(setupJob, phase, reason, truncateString(msg, 1024), now)

	return r.persistStatus(ctx, before, setupJob, 0)
}

// errUnmanagedWorkspaceSetup reports a WorkspaceSetup with an overlay's name
// that no WorkspaceSetupJob published, which publishing must not replace.
var errUnmanagedWorkspaceSetup = errors.New("a WorkspaceSetup with this name exists and is not managed by WorkspaceSetupJobs")

func (r *WorkspaceSetupJobReconciler) upsertWorkspaceSetup(
	ctx context.Context,
	job *workspacesv1alpha1.WorkspaceSetupJob,
	overlay workspacesv1alpha1.WorkspaceSetupJobResolvedOverlay,
) error {
	platform, err := setupJobPlatform(job)
	if err != nil {
		return fmt.Errorf("read EnvSpec platform: %w", err)
	}
	existing := new(workspacesv1alpha1.WorkspaceSetup)
	err = r.Get(ctx, types.NamespacedName{
		Namespace: job.Namespace,
		Name:      overlay.Name,
	}, existing)
	if apierrors.IsNotFound(err) {
		desired := BuildPublishedWorkspaceSetup(job, platform, overlay, nil)
		if createErr := r.Create(ctx, desired); createErr != nil {
			return fmt.Errorf("create published WorkspaceSetup %s/%s: %w", job.Namespace, overlay.Name, createErr)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get WorkspaceSetup %s/%s: %w", job.Namespace, overlay.Name, err)
	}

	// NOTICE: Workspaces mount WorkspaceSetups by name, so publishing must
	// never replace one a person or another tool created (PublishConflict).
	// REVIEW: The managed-by label marks any WorkspaceSetupJob as owner, so two
	// WorkspaceSetupJobs in one namespace that publish an overlay with the same
	// name replace each other's WorkspaceSetup; the last to finish wins.
	if existing.Labels[SetupJobManagedByLabel] != SetupJobManagedByValue {
		return fmt.Errorf("publish overlay %s: %w", overlay.Name, errUnmanagedWorkspaceSetup)
	}
	desired := BuildPublishedWorkspaceSetup(job, platform, overlay, existing)
	if apiequality.Semantic.DeepEqual(existing.Spec, desired.Spec) {
		return nil
	}
	existing.Spec = desired.Spec
	if existing.Labels == nil {
		existing.Labels = make(map[string]string)
	}
	existing.Labels[SetupJobManagedByLabel] = SetupJobManagedByValue
	existing.Labels[SetupJobNameLabel] = job.Name
	if err := r.Update(ctx, existing); err != nil {
		return fmt.Errorf("update published WorkspaceSetup %s/%s: %w", job.Namespace, overlay.Name, err)
	}

	return nil
}

func (r *WorkspaceSetupJobReconciler) listJobPods(ctx context.Context, namespace, jobName string) ([]corev1.Pod, error) {
	var podList corev1.PodList
	if err := r.List(
		ctx,
		&podList,
		client.InNamespace(namespace),
		client.MatchingLabels{
			"job-name": jobName,
		},
	); err != nil {
		return nil, fmt.Errorf("list Pods for Job %s/%s: %w", namespace, jobName, err)
	}

	return podList.Items, nil
}

func (r *WorkspaceSetupJobReconciler) persistStatus(
	ctx context.Context,
	before *workspacesv1alpha1.WorkspaceSetupJob,
	after *workspacesv1alpha1.WorkspaceSetupJob,
	requeueAfter time.Duration,
) (ctrl.Result, error) {
	if !apiequality.Semantic.DeepEqual(before.Status, after.Status) {
		if err := r.Status().Update(ctx, after); err != nil {
			return ctrl.Result{}, fmt.Errorf("update WorkspaceSetupJob status: %w", err)
		}
	}

	return ctrl.Result{RequeueAfter: requeueAfter}, nil
}

func (r *WorkspaceSetupJobReconciler) effectiveEnvBuildImage() string {
	if strings.TrimSpace(r.EnvBuildImage) != "" {
		return r.EnvBuildImage
	}

	return version.DefaultEnvBuildImage()
}

func (r *WorkspaceSetupJobReconciler) now() time.Time {
	if r.Clock != nil {
		return r.Clock()
	}

	return time.Now().UTC()
}

func setSetupJobTerminalStatus(
	setupJob *workspacesv1alpha1.WorkspaceSetupJob,
	phase workspacesv1alpha1.WorkspaceSetupJobPhase,
	reason string,
	message string,
	now time.Time,
) {
	done := metav1.NewTime(now)
	setupJob.Status.Phase = phase
	setupJob.Status.Reason = reason
	setupJob.Status.Message = message
	setupJob.Status.CompletionTime = &done

	condStatus := metav1.ConditionFalse
	if phase == workspacesv1alpha1.WorkspaceSetupJobPhaseSucceeded {
		condStatus = metav1.ConditionTrue
	}
	setSetupJobReadyCondition(setupJob, condStatus, reason, message)
}

func setSetupJobReadyCondition(
	setupJob *workspacesv1alpha1.WorkspaceSetupJob,
	status metav1.ConditionStatus,
	reason string,
	message string,
) {
	meta.SetStatusCondition(&setupJob.Status.Conditions, metav1.Condition{
		Type:               workspacesv1alpha1.WorkspaceSetupJobConditionReady,
		Status:             status,
		ObservedGeneration: setupJob.Generation,
		Reason:             reason,
		Message:            message,
	})
}

func isBatchJobComplete(job *batchv1.Job) bool {
	for _, cond := range job.Status.Conditions {
		if cond.Type == batchv1.JobComplete && cond.Status == corev1.ConditionTrue {
			return true
		}
	}

	return job.Status.Succeeded > 0
}

func isBatchJobFailed(job *batchv1.Job) (bool, string, string) {
	for _, cond := range job.Status.Conditions {
		if cond.Type == batchv1.JobFailed && cond.Status == corev1.ConditionTrue {
			return true, cond.Reason, cond.Message
		}
	}

	return false, "", ""
}

func hasPendingUnschedulablePod(pods []corev1.Pod) bool {
	for i := range pods {
		if pods[i].Status.Phase != corev1.PodPending {
			continue
		}
		for _, cond := range pods[i].Status.Conditions {
			if cond.Type == corev1.PodScheduled &&
				cond.Status == corev1.ConditionFalse &&
				cond.Reason == corev1.PodReasonUnschedulable {
				return true
			}
		}
	}

	return false
}

// SetupWithManager sets up the controller with the Manager.
func (r *WorkspaceSetupJobReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacesv1alpha1.WorkspaceSetupJob{}).
		Owns(&batchv1.Job{}).
		Named("workspaces-workspacesetupjob").
		Complete(r)
}
