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

package environmentctrl

// REVIEW: The short-lived build/capture Pod lifecycle in this file shares the
// same Observe/EnsureStarted/FailureReason/Cleanup pattern as
// workspace/archive.go and repositories/ exec/sync Jobs. Keeping it local for
// now avoids coupling this polish slice to cross-controller job abstractions;
// extract it when a dedicated pkg/k8s/jobrun slice is approved.

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"strconv"
	"time"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/report"
	"github.com/nekomeowww/rc/internal/models/environmentclaims"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	buildDigestAnnotation = metadata.AnnotationEnvironmentEnvSpecDigest
	buildClaimAnnotation  = metadata.AnnotationEnvironmentBuildVolumeClaim
	commitAnnotation      = metadata.AnnotationEnvironmentCommit

	// MaxBuildAttempts bounds automatic retries of transient build failures.
	//
	// NOTICE: three attempts, 30 seconds then 2 minutes apart, ride out the
	// broken downloads and connection resets seen from a build Pod's egress,
	// which mostly clear within a minute, without hiding a failure that stays
	// for long; rcctl env build --retry starts over.
	MaxBuildAttempts int32 = 3
)

type preparedEnvSpec struct {
	content   workspaceobj.EnvironmentRevisionContent
	buildSpec *envspec.EnvSpec
	digest    string
}

type failedBuildPlan struct {
	build      *workspacesv1alpha1.EnvironmentBuildStatus
	reason     string
	message    string
	retryNow   bool
	retryAfter time.Duration
	decodeErr  error
}

func newBuildStatus(phase workspacesv1alpha1.EnvironmentBuildPhase, podName, digest string, request int64, attempt int32) *workspacesv1alpha1.EnvironmentBuildStatus {
	return &workspacesv1alpha1.EnvironmentBuildStatus{
		Phase:         phase,
		PodName:       podName,
		BuildKey:      digest,
		EnvSpecDigest: digest,
		Request:       request,
		Attempt:       attempt,
	}
}

// stepEnvSpecBuild builds spec.envSpec into a revision and reports Ready for an
// Environment whose EnvSpec has not produced a revision yet.
func (r *WorkspaceEnvironmentReconciler) stepEnvSpecBuild(ctx *environmentContext) error {
	env := ctx.Object()
	if env.Spec.EnvSpec == nil {
		return nil
	}

	err := r.syncEnvSpecBuild(ctx)
	if err != nil {
		return err
	}

	env = ctx.Object()
	built := meta.FindStatusCondition(env.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt)
	failed := built != nil && built.Status == metav1.ConditionFalse && built.Reason != workspacesv1alpha1.EnvironmentReasonBuilding

	// An Environment defined by an EnvSpec starts from its first build rather
	// than a blank volume; the blank revision of an Environment created before
	// spec.envSpec was added is not Ready until a build succeeds.
	unbuilt := env.Status.CurrentVolumeClaimName == ""
	blank := !unbuilt && workspaceobj.CurrentRevisionIsBlank(env.Status)
	if !unbuilt && !blank {
		return nil
	}

	reason := workspacesv1alpha1.EnvironmentReasonAwaitingBuild
	message := "The first revision is being built from the EnvSpec"
	if blank {
		message = "The first revision of the EnvSpec is being built; the current revision is the blank one"
	}

	if failed {
		reason, message = built.Reason, built.Message
	}

	rev, image, claim := env.Status.CurrentRevision, env.Status.CurrentImage, env.Status.CurrentVolumeClaimName
	if unbuilt {
		rev, image, claim = 0, "", ""
	}

	workspaceobj.ApplyEnvironmentStatus(env, rev, image, claim, metav1.ConditionFalse, reason, message, nil)

	return reconcilex.Stop()
}

func (r *WorkspaceEnvironmentReconciler) syncEnvSpecBuild(ctx *environmentContext) error {
	env := ctx.Object()

	prepared, err := planEnvSpecBuild(ctx, env)
	if err != nil || prepared == nil {
		return err
	}

	pod, err := ctx.GetCachedOne[*corev1.Pod](envKey(env.Namespace, workspaceobj.EnvironmentBuildName(env.Name)))
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("get WorkspaceEnvironment build Pod: %w", err)
	}

	if err == nil && pod.Annotations[buildDigestAnnotation] != prepared.digest {
		// The EnvSpec changed under a build; the next reconcile starts over
		// once the Pod is gone.
		return deleteBuild(ctx, env, pod)
	}

	if apierrors.IsNotFound(err) {
		attempt := workspaceobj.NextEnvironmentBuildAttempt(env, prepared.digest)

		created, startErr := r.startBuild(ctx, env, prepared.buildSpec, prepared.digest, attempt)
		if startErr != nil || created == nil {
			return startErr
		}

		applyBuildStatus(env, newBuildStatus(workspacesv1alpha1.EnvironmentBuildPhasePending, created.Name, prepared.digest, env.Spec.BuildRequest, attempt), metav1.ConditionFalse, workspacesv1alpha1.EnvironmentReasonBuilding, workspaceobj.BuildingMessage(env, created.Name))

		return nil
	}

	build := env.Status.Build.DeepCopy()
	if build == nil || build.PodName != pod.Name {
		build = newBuildStatus("", pod.Name, prepared.digest, 0, 0)
	}

	build.Request = workspaceobj.EnvironmentBuildPodRequest(pod)
	build.Attempt = workspaceobj.EnvironmentBuildPodAttempt(pod)

	if pod.Status.Phase == corev1.PodFailed && build.Request < env.Spec.BuildRequest {
		// A retry of the same EnvSpec replaces the failed build.
		retry := newBuildStatus(workspacesv1alpha1.EnvironmentBuildPhasePending, "", prepared.digest, env.Spec.BuildRequest, 1)
		return restartBuild(ctx, env, pod, retry, workspacesv1alpha1.EnvironmentReasonBuilding, fmt.Sprintf("Retrying the failed build of this EnvSpec for build request %d", env.Spec.BuildRequest))
	}

	switch pod.Status.Phase {
	case corev1.PodSucceeded:
		return r.promoteBuild(ctx, env, pod, prepared.content, build)
	case corev1.PodFailed:
		plan := planFailedBuild(env, pod, build, ctx.Now())
		if plan.decodeErr != nil {
			logf.FromContext(ctx).Error(plan.decodeErr, "Could not read the build Pod's result", "pod", pod.Name)
		}

		if plan.retryNow {
			return restartBuild(ctx, env, pod, plan.build, plan.reason, plan.message)
		}

		applyBuildStatus(env, plan.build, metav1.ConditionFalse, plan.reason, plan.message)

		if plan.retryAfter > 0 {
			ctx.RequeueAfter(plan.retryAfter)
		}

		return nil
	case corev1.PodRunning:
		build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseRunning
	default:
		build.Phase = workspacesv1alpha1.EnvironmentBuildPhasePending
	}

	applyBuildStatus(env, build, metav1.ConditionFalse, workspacesv1alpha1.EnvironmentReasonBuilding, workspaceobj.BuildingMessage(env, pod.Name))

	return nil
}

func restartBuild(ctx *environmentContext, env *workspacesv1alpha1.WorkspaceEnvironment, pod *corev1.Pod, build *workspacesv1alpha1.EnvironmentBuildStatus, reason, message string) error {
	applyBuildStatus(env, build, metav1.ConditionFalse, reason, message)

	err := ctx.Checkpoint()
	if err != nil {
		return err
	}

	return deleteBuild(ctx, env, pod)
}

func planEnvSpecBuild(ctx *environmentContext, env *workspacesv1alpha1.WorkspaceEnvironment) (*preparedEnvSpec, error) {
	ref := env.Spec.EnvSpec.ConfigMapRef

	source, err := ctx.GetCachedOne[*corev1.ConfigMap](envKey(env.Namespace, ref.Name))
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("get EnvSpec ConfigMap: %w", err)
	}

	var data string
	if err == nil {
		data = lo.CoalesceOrEmpty(source.Data[ref.Key], string(source.BinaryData[ref.Key]))
	}

	if data == "" {
		applyBuildStatus(env, nil, metav1.ConditionFalse, workspacesv1alpha1.EnvironmentReasonEnvSpecNotFound, fmt.Sprintf("ConfigMap %s has no key %s", ref.Name, ref.Key))
		return nil, nil
	}

	content := workspaceobj.EnvironmentRevisionContent{EnvSpec: []byte(data)}
	digest := content.Digest()

	current := workspaceobj.FindEnvironmentRevision(env.Status, env.Status.CurrentRevision)
	if current != nil && current.EnvSpecDigest == digest {
		applyBuildStatus(env, nil, metav1.ConditionTrue, workspacesv1alpha1.EnvironmentReasonEnvSpecCurrent, "The current revision has this EnvSpec")
		return nil, nil
	}

	failBuild := func(reason, message string) (*preparedEnvSpec, error) {
		applyBuildStatus(env, newBuildStatus(workspacesv1alpha1.EnvironmentBuildPhaseFailed, "", digest, env.Spec.BuildRequest, 0), metav1.ConditionFalse, reason, message)
		return nil, nil
	}

	spec, err := envspec.ParseYAML(content.EnvSpec)
	if err != nil {
		return failBuild(workspacesv1alpha1.EnvironmentReasonInvalidEnvSpec, err.Error())
	}

	content.Spec = spec
	if reason, message := workspaceobj.CheckEnvSpec(env, spec); reason != "" {
		return failBuild(reason, "The EnvSpec cannot be built: "+message)
	}

	buildSpec := spec
	if env.Spec.Scope == workspacesv1alpha1.EnvironmentScopePrefix {
		buildSpec, err = workspaceobj.PlacePrefixEnvSpec(env.Name, spec)
		if err != nil {
			return failBuild(workspacesv1alpha1.EnvironmentReasonOverlayOutsidePrefix, "The EnvSpec cannot be built: "+err.Error())
		}

		err = buildSpec.Validate()
		if err != nil {
			return failBuild(workspacesv1alpha1.EnvironmentReasonInvalidEnvSpec, err.Error())
		}
	}

	return &preparedEnvSpec{content: content, buildSpec: buildSpec, digest: digest}, nil
}

func (r *WorkspaceEnvironmentReconciler) startBuild(ctx *environmentContext, env *workspacesv1alpha1.WorkspaceEnvironment, spec *envspec.EnvSpec, digest string, attempt int32) (*corev1.Pod, error) {
	platform, err := resolveTargetPlatform(env)
	if err != nil {
		return nil, err
	}

	// A replay starts from blank storage, so the revision holds what the
	// EnvSpec makes and nothing an earlier revision left behind.
	claimName := volumeclaim.Name(volumeclaim.EnvironmentBuild, env.Name, env.Status.CurrentRevision+1)

	existing, err := ctx.GetCachedOne[*corev1.PersistentVolumeClaim](envKey(env.Namespace, claimName))
	if err == nil {
		// What an interrupted build left must not leak into this one. The claim
		// of a recorded revision is never reused, as revisions only take
		// numbers above the current one.
		err = volumeclaim.CheckOwner(existing, env)
		if err != nil {
			applyBuildStatus(env, nil, metav1.ConditionFalse, workspacesv1alpha1.ReasonVolumeClaimConflict, err.Error())
			return nil, nil
		}

		_, err = ctx.DeleteOne(existing)
		if err != nil {
			return nil, fmt.Errorf("delete stale build PersistentVolumeClaim: %w", err)
		}

		return nil, nil
	}

	if !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("get build PersistentVolumeClaim: %w", err)
	}

	cfg := r.environmentConfig(ctx, env)
	volumeMode := cfg.VolumeMode().ToValue()
	claim := environmentclaims.New(env, environmentclaims.Inputs{
		Name:             claimName,
		VolumeMode:       volumeMode,
		StorageClassName: cfg.StorageClass().ToValue(),
		Annotations:      map[string]string{buildDigestAnnotation: digest},
	})

	err = environmentclaims.Create(ctx, env, claim)
	if err != nil {
		return nil, fmt.Errorf("create build PersistentVolumeClaim: %w", err)
	}

	applyCfg, buildCfg := workspaceobj.NewEnvironmentBuildConfigs(env, spec, platform)

	pod, err := r.createBuildPod(ctx, env, platform, applyCfg, buildCfg, claim, map[string]string{
		buildDigestAnnotation:                          digest,
		buildClaimAnnotation:                           claimName,
		workspaceobj.EnvironmentBuildRequestAnnotation: strconv.FormatInt(env.Spec.BuildRequest, 10),
		workspaceobj.EnvironmentBuildAttemptAnnotation: strconv.FormatInt(int64(attempt), 10),
	})
	if err != nil {
		return nil, err
	}

	logf.FromContext(ctx).Info("Created WorkspaceEnvironment build Pod", "name", pod.Name, "envSpecDigest", digest, "capture", buildCfg != nil)

	return pod, nil
}

func (r *WorkspaceEnvironmentReconciler) promoteBuild(ctx *environmentContext, env *workspacesv1alpha1.WorkspaceEnvironment, pod *corev1.Pod, content workspaceobj.EnvironmentRevisionContent, build *workspacesv1alpha1.EnvironmentBuildStatus) error {
	result, failure := decodeBuildResult(pod, "build")
	if failure != "" {
		build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseFailed
		applyBuildStatus(env, build, metav1.ConditionFalse, workspacesv1alpha1.EnvironmentReasonBuildFailed, failure)

		return nil
	}

	if result.ActivationInLog {
		activation, logErr := r.readApplyActivation(ctx, pod)
		if logErr != nil {
			build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseFailed
			message := fmt.Sprintf("Pod %s built the EnvSpec, but its activation, too large for a termination log, could not be read from the end of the %s container's log: %v", pod.Name, rcplatform.BuildApplyContainerName, logErr)
			applyBuildStatus(env, build, metav1.ConditionFalse, workspacesv1alpha1.EnvironmentReasonBuildFailed, message)

			return fmt.Errorf("read the activation of build Pod %s: %w", pod.Name, logErr)
		}

		result.Apply.Activation = activation
	}

	result.ApplyStatus(build)
	build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseSucceeded
	content.Activation = workspaceobj.NewEnvironmentActivation(result.Apply.Activation)

	workspaceobj.EnsureCurrentEnvironmentRevision(env)
	revision := env.Status.CurrentRevision + 1

	entry, err := createRevision(ctx, env, revision, pod.Annotations[buildClaimAnnotation], content)
	if err != nil {
		return err
	}

	entry.Image = capturedImage(result)
	recordCurrentRevision(env, entry, r.environmentConfig(ctx, env).RunnerImage().ToValue())
	applyBuildStatus(env, build, metav1.ConditionTrue, workspacesv1alpha1.EnvironmentReasonBuildSucceeded, fmt.Sprintf("Revision %d was built from the EnvSpec", revision))

	err = ctx.Checkpoint()
	if err != nil {
		return fmt.Errorf("record built WorkspaceEnvironment revision: %w", err)
	}

	logf.FromContext(ctx).Info("Recorded built WorkspaceEnvironment revision", "revision", revision, "envSpecDigest", entry.EnvSpecDigest, "image", entry.Image)

	// The finished build Pod stays, so its logs can be read, until the next
	// build replaces it.
	err = deleteOwned[*corev1.ConfigMap](ctx, env, envKey(env.Namespace, workspaceobj.EnvironmentBuildName(env.Name)))
	if err != nil {
		return fmt.Errorf("delete build ConfigMap: %w", err)
	}

	return pruneRevisions(ctx, ctx.Object())
}

func capturedImage(result workspaceobj.EnvironmentBuildResult) string {
	if result.Capture != nil && result.Capture.ResolvedEnv != nil {
		return result.Capture.ResolvedEnv.Image
	}

	return ""
}

func decodeBuildResult(pod *corev1.Pod, mode string) (workspaceobj.EnvironmentBuildResult, string) {
	result, err := workspaceobj.DecodeEnvironmentBuildResult(pod)
	if err != nil {
		return workspaceobj.EnvironmentBuildResult{}, err.Error()
	}

	if mode == "build" && result.Apply == nil {
		return workspaceobj.EnvironmentBuildResult{}, fmt.Sprintf("the %s container wrote no result", rcplatform.BuildApplyContainerName)
	}

	if (mode == "capture" || workspaceobj.EnvironmentBuildPodCaptures(pod)) && capturedImage(result) == "" {
		return workspaceobj.EnvironmentBuildResult{}, fmt.Sprintf("the %s container reported no image", rcplatform.BuildPublishContainerName)
	}

	return result, ""
}

// planFailedBuild evaluates a failed build Pod and determines the status
// message and whether a transient failure should be retried now or after a
// backoff delay.
func planFailedBuild(env *workspacesv1alpha1.WorkspaceEnvironment, pod *corev1.Pod, build *workspacesv1alpha1.EnvironmentBuildStatus, now time.Time) failedBuildPlan {
	result, decodeErr := workspaceobj.DecodeEnvironmentBuildResult(pod)
	result.ApplyStatus(build)
	build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseFailed

	plan := failedBuildPlan{
		build:     build,
		reason:    workspacesv1alpha1.EnvironmentReasonBuildFailed,
		message:   "The build Pod failed",
		decodeErr: decodeErr,
	}

	switch {
	case result.Apply != nil && result.Apply.FailureReason == report.ApplyFailureReasonEmptyPrefix:
		plan.reason = workspacesv1alpha1.EnvironmentReasonEmptyPrefix
		plan.message = "The build succeeded but " + result.Apply.Error + "; a Prefix environment keeps everything under its directory, see RC_ENV_PREFIX"
	case result.FailedStepMessage() != "":
		plan.message = result.FailedStepMessage()
	case build.FailedStep != "":
		plan.message = fmt.Sprintf("Step %s failed; see the logs of Pod %s", build.FailedStep, pod.Name)
	case result.ErrorMessage() != "":
		plan.message += ": " + result.ErrorMessage()
	}

	if plan.reason != workspacesv1alpha1.EnvironmentReasonBuildFailed || !result.Transient() {
		return plan
	}

	attempt := workspaceobj.EnvironmentBuildPodAttempt(pod)
	if attempt >= MaxBuildAttempts {
		plan.message = fmt.Sprintf("%s; it looked transient but failed after %d attempts; rcctl env build %s --retry builds it again", plan.message, attempt, env.Name)
		return plan
	}

	wait := workspaceobj.EnvironmentBuildRetryDelay(attempt) - now.Sub(workspaceobj.EnvironmentBuildPodFinishedAt(pod))
	if wait > 0 {
		plan.message = fmt.Sprintf("%s; this looks transient, so the build is retried automatically in %s (attempt %d of %d)", plan.message, wait.Round(time.Second), attempt+1, MaxBuildAttempts)
		plan.retryAfter = wait

		return plan
	}

	plan.build = newBuildStatus(workspacesv1alpha1.EnvironmentBuildPhasePending, "", build.EnvSpecDigest, build.Request, attempt+1)
	plan.build.BuildKey = build.BuildKey
	plan.reason = workspacesv1alpha1.EnvironmentReasonBuilding
	plan.message = fmt.Sprintf("%s; this looks transient, so the build is retried automatically (attempt %d of %d)", plan.message, attempt+1, MaxBuildAttempts)
	plan.retryNow = true

	return plan
}

// syncCommitSystemCapture creates or observes the build Pod that captures the
// system part of a committed Home EnvSpec into an image. It returns a non-empty
// image reference once the capture succeeds.
func (r *WorkspaceEnvironmentReconciler) syncCommitSystemCapture(ctx *environmentContext, env *workspacesv1alpha1.WorkspaceEnvironment, draft string, content workspaceobj.EnvironmentRevisionContent) (string, error) {
	request := strconv.FormatInt(env.Spec.Commit, 10)
	digest := content.Digest()

	pod, err := ctx.GetCachedOne[*corev1.Pod](envKey(env.Namespace, workspaceobj.EnvironmentBuildName(env.Name)))
	switch {
	case err == nil && pod.Annotations[commitAnnotation] != request:
		// The kept Pod of an earlier build or capture makes room.
		err = deleteBuild(ctx, env, pod)
		if err != nil {
			return "", err
		}

		workspaceobj.ApplyEnvironmentDraftCondition(env, workspacesv1alpha1.EnvironmentReasonCapturingSystem, "Replacing the earlier build Pod before capturing the system part")

		return "", nil
	case apierrors.IsNotFound(err):
		platform, resolveErr := resolveTargetPlatform(env)
		if resolveErr != nil {
			return "", resolveErr
		}

		applyCfg, buildCfg := workspaceobj.NewEnvironmentBuildConfigs(env, content.Spec, platform)
		// The draft already holds everything but the system part.
		applyCfg.EnvSpec = &envspec.EnvSpec{
			SchemaVersion: content.Spec.SchemaVersion,
			Platform:      content.Spec.Platform,
			Base:          content.Spec.Base,
		}

		draftClaim, findErr := environmentclaims.FindOneLive(ctx, env.Namespace, draft)
		if findErr != nil {
			return "", fmt.Errorf("get WorkspaceEnvironment draft PersistentVolumeClaim: %w", findErr)
		}

		if draftClaim == nil {
			draftClaim = &corev1.PersistentVolumeClaim{Name: draft}
		}

		pod, err = r.createBuildPod(ctx, env, platform, applyCfg, buildCfg, draftClaim, map[string]string{
			buildDigestAnnotation: digest,
			commitAnnotation:      request,
		})
		if err != nil {
			return "", err
		}

		logf.FromContext(ctx).Info("Created WorkspaceEnvironment capture Pod for a commit", "name", pod.Name, "commit", request)
	case err != nil:
		return "", fmt.Errorf("get WorkspaceEnvironment build Pod: %w", err)
	}

	build := newBuildStatus(workspacesv1alpha1.EnvironmentBuildPhasePending, pod.Name, digest, 0, 0)

	switch pod.Status.Phase {
	case corev1.PodSucceeded:
		result, failure := decodeBuildResult(pod, "capture")
		if failure != "" {
			workspaceobj.ApplyEnvironmentDraftCondition(env, workspacesv1alpha1.EnvironmentReasonCaptureFailed, "The capture of the system part failed: "+failure)
			return "", nil
		}

		result.ApplyStatus(build)
		build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseSucceeded
		applyBuildStatus(env, build, metav1.ConditionTrue, workspacesv1alpha1.EnvironmentReasonBuildSucceeded, "Captured the system part of commit "+request)

		return capturedImage(result), nil
	case corev1.PodFailed:
		result, _ := workspaceobj.DecodeEnvironmentBuildResult(pod)
		result.ApplyStatus(build)
		build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseFailed

		message := "The capture of the system part failed in Pod " + pod.Name
		if detail := cmp.Or(result.FailedStepMessage(), result.ErrorMessage()); detail != "" {
			message += ": " + detail
		}

		applyBuildStatus(env, build, metav1.ConditionFalse, workspacesv1alpha1.EnvironmentReasonBuildFailed, message)
		workspaceobj.ApplyEnvironmentDraftCondition(env, workspacesv1alpha1.EnvironmentReasonCaptureFailed, message+"; commit again to retry")

		return "", nil
	case corev1.PodRunning:
		build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseRunning
	default:
	}

	applyBuildStatus(env, build, metav1.ConditionFalse, workspacesv1alpha1.EnvironmentReasonBuilding, "Capturing the system part of commit "+request+" in Pod "+pod.Name)
	workspaceobj.ApplyEnvironmentDraftCondition(env, workspacesv1alpha1.EnvironmentReasonCapturingSystem, "Capturing the system part into an image in Pod "+pod.Name+" before the revision becomes current")

	return "", nil
}

func deleteBuild(ctx *environmentContext, env *workspacesv1alpha1.WorkspaceEnvironment, pod *corev1.Pod) error {
	if !metav1.IsControlledBy(pod, env) {
		return fmt.Errorf("build Pod %s is not owned by WorkspaceEnvironment %s", pod.Name, env.Name)
	}

	_, err := ctx.DeleteOne(pod)
	if err != nil {
		return fmt.Errorf("delete outdated build Pod: %w", err)
	}

	claimName := pod.Annotations[buildClaimAnnotation]
	if claimName == "" || lo.ContainsBy(env.Status.Revisions, func(entry workspacesv1alpha1.EnvironmentRevision) bool { return entry.VolumeClaimName == claimName }) {
		return nil
	}

	return deleteOwned[*corev1.PersistentVolumeClaim](ctx, env, envKey(env.Namespace, claimName))
}

func (r *WorkspaceEnvironmentReconciler) createBuildPod(ctx *environmentContext, env *workspacesv1alpha1.WorkspaceEnvironment, platform rcplatform.Runtime, applyCfg builder.Config, buildCfg *builder.Config, claim *corev1.PersistentVolumeClaim, annotations map[string]string) (*corev1.Pod, error) {
	name := workspaceobj.EnvironmentBuildName(env.Name)

	applyData, err := json.Marshal(applyCfg)
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", rcplatform.BuildApplyConfigKey, err)
	}

	configData := map[string]string{rcplatform.BuildApplyConfigKey: string(applyData)}
	if buildCfg != nil {
		captureData, marshalErr := json.Marshal(buildCfg)
		if marshalErr != nil {
			return nil, fmt.Errorf("encode %s: %w", rcplatform.BuildCaptureConfigKey, marshalErr)
		}

		configData[rcplatform.BuildCaptureConfigKey] = string(captureData)
	}

	configMap := &corev1.ConfigMap{Name: name, Namespace: env.Namespace}

	_, err = ctx.EnsureOwnedOne(configMap, func(target *corev1.ConfigMap) error {
		target.Labels = map[string]string{workspaceobj.EnvironmentManagedByLabel: env.Name}
		target.Data = maps.Clone(configData)

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("write build ConfigMap: %w", err)
	}

	podAnnotations := maps.Clone(annotations)
	podAnnotations[workspaceobj.EnvironmentBuildCaptureAnnotation] = strconv.FormatBool(buildCfg != nil)

	cfg := r.environmentConfig(ctx, env)
	intent := rcplatform.BuildPodIntent{
		Metadata: metav1.ObjectMeta{
			Name:        name,
			Namespace:   env.Namespace,
			Labels:      map[string]string{workspaceobj.EnvironmentManagedByLabel: env.Name},
			Annotations: podAnnotations,
		},
		Image:         cfg.RunnerImage().ToValue(),
		RCKubeImage:   cfg.RCKubeImage().ToValue(),
		EnvToolsImage: cfg.EnvToolsImage().ToValue(),
		VolumeClaim:   claim.Name,
		BlockVolume:   environmentclaims.VolumeMode(claim) == corev1.PersistentVolumeBlock,
		ConfigMap:     name,
		Resources:     env.Spec.Resources,
		Secrets: lo.Map(env.Spec.BuildSecretRefs, func(secret workspacesv1alpha1.EnvironmentBuildSecretReference, _ int) rcplatform.BuildSecret {
			return rcplatform.BuildSecret{ID: secret.ID, SecretName: secret.SecretName, Key: secret.Key}
		}),
	}
	if env.Spec.Scope == workspacesv1alpha1.EnvironmentScopePrefix {
		intent.MountPath = path.Join(envspec.DefaultOverlayMountRoot, env.Name)
	}

	if buildCfg != nil {
		intent.Capture = &rcplatform.BuildCapture{}
		if reference := env.Spec.Distribution.Image.PushSecretRef; reference != nil {
			intent.Capture.PushSecret = reference.Name
		}
	}

	pod, err := platform.EnvironmentBuildPod(intent)
	if err != nil {
		return nil, fmt.Errorf("build WorkspaceEnvironment build Pod: %w", err)
	}

	err = createOwned(ctx, env, pod, "build Pod")
	if err != nil {
		return nil, err
	}

	return pod, nil
}

func (r *WorkspaceEnvironmentReconciler) readApplyActivation(ctx *environmentContext, pod *corev1.Pod) (builder.Activation, error) {
	if r.PodLogs == nil {
		return builder.Activation{}, errors.New("the controller reads no Pod logs")
	}

	logStream, err := r.PodLogs.OpenContainerLog(ctx, pod.Namespace, pod.Name, rcplatform.BuildApplyContainerName)
	if err != nil {
		return builder.Activation{}, err
	}

	defer func() { _ = logStream.Close() }()

	result, err := report.ReadApplyResultRecord(logStream)
	if err != nil {
		return builder.Activation{}, err
	}

	return result.Activation, nil
}

func applyBuildStatus(env *workspacesv1alpha1.WorkspaceEnvironment, build *workspacesv1alpha1.EnvironmentBuildStatus, conditionStatus metav1.ConditionStatus, reason, message string) {
	if build != nil {
		env.Status.Build = build
	}

	setEnvCondition(env, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt, conditionStatus, reason, message)
}
