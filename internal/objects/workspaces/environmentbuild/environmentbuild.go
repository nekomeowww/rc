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

// Package environmentbuild models the build of a WorkspaceEnvironment: the
// Pod that replays spec.envSpec into a revision, or captures the system part
// of a commit into an image. It holds pure decisions: which EnvSpec to build,
// how to render the build Pod and its ConfigMap, how to read a finished
// Pod's result, and whether a failure is retried. It never reads or writes
// the cluster.
package environmentbuild

import (
	"cmp"
	"encoding/json"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/samber/lo"
	"golang.org/x/exp/collection/set"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/report"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
)

const (
	// DigestAnnotation records, on a build Pod and its PVC, the digest of
	// the EnvSpec the Pod builds.
	DigestAnnotation = metadata.AnnotationEnvironmentEnvSpecDigest
	// ClaimAnnotation records, on a build Pod, the PVC the Pod writes.
	ClaimAnnotation = metadata.AnnotationEnvironmentBuildVolumeClaim
	// CommitAnnotation records, on a capture Pod, the spec.commit request it
	// captures.
	CommitAnnotation = metadata.AnnotationEnvironmentCommit

	// MaxAttempts bounds automatic retries of transient build failures.
	//
	// NOTICE: three attempts, 30 seconds then 2 minutes apart, ride out the
	// broken downloads and connection resets seen from a build Pod's egress,
	// which mostly clear within a minute, without hiding a failure that stays
	// for long; rcctl env build --retry starts over.
	MaxAttempts int32 = 3
)

// routinePodWaitingReasons are the kubelet waiting reasons reported during
// normal Pod startup. Skipping them keeps normal builds quiet while surfacing
// actionable stalls such as ImagePullBackOff or CreateContainerConfigError.
//
// Source: https://github.com/kubernetes/kubernetes/blob/v1.33.0/pkg/kubelet/kubelet_pods.go
// Reference: https://kubernetes.io/docs/concepts/workloads/pods/pod-lifecycle/#container-state-waiting
var routinePodWaitingReasons = set.Of[string](
	"ContainerCreating",
	"PodInitializing",
)

// PodWaitingMessage returns a concise, single-line description of why an
// active build Pod is stuck waiting (such as PodScheduled=False / Unschedulable
// or a container in ImagePullBackOff, ErrImagePull, CreateContainerConfigError,
// or CrashLoopBackOff). It returns "" for terminal Pods and during routine
// startup (ContainerCreating, PodInitializing).
func PodWaitingMessage(pod *corev1.Pod) string {
	if pod == nil || pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
		return ""
	}

	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodScheduled && condition.Status == corev1.ConditionFalse {
			reason := strings.TrimSpace(condition.Reason)
			message := compactWaitingDetail(condition.Message)

			switch {
			case reason != "" && message != "":
				return reason + ": " + message
			case reason != "":
				return reason
			case message != "":
				return message
			}
		}
	}

	for _, statuses := range [][]corev1.ContainerStatus{
		pod.Status.InitContainerStatuses,
		pod.Status.ContainerStatuses,
	} {
		for _, status := range statuses {
			waiting := status.State.Waiting
			if waiting == nil {
				continue
			}

			reason := strings.TrimSpace(waiting.Reason)
			if reason == "" || routinePodWaitingReasons.Contains(reason) {
				continue
			}

			detail := compactWaitingDetail(waiting.Message)
			if detail == "" {
				return "container " + status.Name + " (" + reason + ")"
			}

			return "container " + status.Name + " (" + reason + "): " + detail
		}
	}

	return ""
}

func compactWaitingDetail(message string) string {
	compact := strings.Join(strings.Fields(message), " ")
	return lo.Ellipsis(compact, workspaceobj.MaxBuildErrorMessageLength)
}

// Source is an EnvSpec that is ready to build.
type Source struct {
	// Content is what the revision of the build stores.
	Content workspaceobj.EnvironmentRevisionContent
	// Spec is what the build Pod applies: Content.Spec, placed inside the
	// directory of a Prefix environment.
	Spec *envspec.EnvSpec
	// Digest is the digest of Content.EnvSpec.
	Digest string
}

// Rejection says why an EnvSpec is not built.
type Rejection struct {
	Reason  string
	Message string
}

// PrepareSource checks the EnvSpec data of spec.envSpec for env. It returns
// the Source to build, or the Rejection that stops the build. The rejection
// of a parse or validation error carries the digest, so status.build can
// name the EnvSpec it refused.
func PrepareSource(env *workspacesv1alpha1.WorkspaceEnvironment, data []byte) (Source, *Rejection) {
	content := workspaceobj.EnvironmentRevisionContent{EnvSpec: data}

	spec, err := envspec.ParseYAML(content.EnvSpec)
	if err != nil {
		return Source{Digest: content.Digest()}, &Rejection{Reason: workspacesv1alpha1.EnvironmentReasonInvalidEnvSpec, Message: err.Error()}
	}

	content.Spec = spec
	if reason, message := workspaceobj.CheckEnvSpec(env, spec); reason != "" {
		return Source{Digest: content.Digest()}, &Rejection{Reason: reason, Message: "The EnvSpec cannot be built: " + message}
	}

	buildSpec := spec
	if env.Spec.Scope == workspacesv1alpha1.EnvironmentScopePrefix {
		buildSpec, err = workspaceobj.PlacePrefixEnvSpec(env.Name, spec)
		if err != nil {
			return Source{Digest: content.Digest()}, &Rejection{Reason: workspacesv1alpha1.EnvironmentReasonOverlayOutsidePrefix, Message: "The EnvSpec cannot be built: " + err.Error()}
		}

		err = buildSpec.Validate()
		if err != nil {
			return Source{Digest: content.Digest()}, &Rejection{Reason: workspacesv1alpha1.EnvironmentReasonInvalidEnvSpec, Message: err.Error()}
		}
	}

	return Source{Content: content, Spec: buildSpec, Digest: content.Digest()}, nil
}

// NewStatus returns the status.build of a build Pod.
func NewStatus(phase workspacesv1alpha1.EnvironmentBuildPhase, podName, digest string, request int64, attempt int32) *workspacesv1alpha1.EnvironmentBuildStatus {
	return &workspacesv1alpha1.EnvironmentBuildStatus{
		Phase:         phase,
		PodName:       podName,
		BuildKey:      digest,
		EnvSpecDigest: digest,
		Request:       request,
		Attempt:       attempt,
	}
}

// Images are the images a build Pod runs.
type Images struct {
	Runner   string
	RCKube   string
	EnvTools string
}

// Pod is a rendered build Pod and the ConfigMap that holds its builder
// configuration.
type Pod struct {
	ConfigMap *corev1.ConfigMap
	Pod       *corev1.Pod
}

// RenderPod renders the build Pod of env on platform, which applies applyCfg
// to claim and, when buildCfg is set, captures the result into an image.
// annotations are added to the Pod's own.
func RenderPod(
	env *workspacesv1alpha1.WorkspaceEnvironment,
	platform podspec.Runtime,
	images Images,
	applyCfg builder.Config,
	buildCfg *builder.Config,
	claim *corev1.PersistentVolumeClaim,
	annotations map[string]string,
) (Pod, error) {
	name := workspaceobj.EnvironmentBuildName(env.Name)
	labels := map[string]string{workspaceobj.EnvironmentManagedByLabel: env.Name}

	applyData, err := json.Marshal(applyCfg)
	if err != nil {
		return Pod{}, fmt.Errorf("encode %s: %w", podspec.BuildApplyConfigKey, err)
	}

	configData := map[string]string{podspec.BuildApplyConfigKey: string(applyData)}
	if buildCfg != nil {
		captureData, marshalErr := json.Marshal(buildCfg)
		if marshalErr != nil {
			return Pod{}, fmt.Errorf("encode %s: %w", podspec.BuildCaptureConfigKey, marshalErr)
		}

		configData[podspec.BuildCaptureConfigKey] = string(captureData)
	}

	podAnnotations := lo.Assign(annotations, map[string]string{
		workspaceobj.EnvironmentBuildCaptureAnnotation: strconv.FormatBool(buildCfg != nil),
	})

	intent := podspec.BuildPodIntent{
		Metadata: metav1.ObjectMeta{
			Name:        name,
			Namespace:   env.Namespace,
			Labels:      labels,
			Annotations: podAnnotations,
		},
		Image:         images.Runner,
		RCKubeImage:   images.RCKube,
		EnvToolsImage: images.EnvTools,
		VolumeClaim:   claim.Name,
		BlockVolume:   ptrVolumeMode(claim) == corev1.PersistentVolumeBlock,
		ConfigMap:     name,
		Resources:     env.Spec.Resources,
		Secrets: lo.Map(env.Spec.BuildSecretRefs, func(secret workspacesv1alpha1.EnvironmentBuildSecretReference, _ int) podspec.BuildSecret {
			return podspec.BuildSecret{
				ID:         secret.ID,
				SecretName: secret.SecretName,
				Key:        secret.Key,
			}
		}),
	}
	if env.Spec.Scope == workspacesv1alpha1.EnvironmentScopePrefix {
		intent.MountPath = path.Join(envspec.DefaultOverlayMountRoot, env.Name)
	}

	if buildCfg != nil {
		intent.Capture = &podspec.BuildCapture{}
		if reference := env.Spec.Distribution.Image.PushSecretRef; reference != nil {
			intent.Capture.PushSecret = reference.Name
		}
	}

	pod, err := platform.EnvironmentBuildPod(intent)
	if err != nil {
		return Pod{}, fmt.Errorf("render WorkspaceEnvironment build Pod: %w", err)
	}

	return Pod{
		ConfigMap: &corev1.ConfigMap{
			Name:      name,
			Namespace: env.Namespace,
			Labels:    labels,
			Data:      configData,
		},
		Pod: pod,
	}, nil
}

func ptrVolumeMode(claim *corev1.PersistentVolumeClaim) corev1.PersistentVolumeMode {
	if claim == nil || claim.Spec.VolumeMode == nil {
		return corev1.PersistentVolumeFilesystem
	}

	return *claim.Spec.VolumeMode
}

// Mode is what a build Pod was started for.
type Mode int

const (
	// ModeBuild replays an EnvSpec into a revision.
	ModeBuild Mode = iota
	// ModeCapture captures the system part of a commit into an image.
	ModeCapture
)

// DecodeResult reads the result a finished build Pod reported. It returns a
// failure message instead when the Pod did not report what mode needs: the
// apply result of a build, and the image of a capture or of a build that was
// started with capture enabled.
func DecodeResult(pod *corev1.Pod, mode Mode) (workspaceobj.EnvironmentBuildResult, string) {
	result, err := workspaceobj.DecodeEnvironmentBuildResult(pod)
	if err != nil {
		return workspaceobj.EnvironmentBuildResult{}, err.Error()
	}

	if mode == ModeBuild && result.Apply == nil {
		return workspaceobj.EnvironmentBuildResult{}, "the " + podspec.BuildApplyContainerName + " container wrote no result"
	}

	if (mode == ModeCapture || workspaceobj.EnvironmentBuildPodCaptures(pod)) && CapturedImage(result) == "" {
		return workspaceobj.EnvironmentBuildResult{}, "the " + podspec.BuildPublishContainerName + " container reported no image"
	}

	return result, ""
}

// CapturedImage returns the image a build captured, or "".
func CapturedImage(result workspaceobj.EnvironmentBuildResult) string {
	if result.Capture != nil && result.Capture.ResolvedEnv != nil {
		return result.Capture.ResolvedEnv.Image
	}

	return ""
}

// CaptureFailureMessage describes a failed capture Pod.
func CaptureFailureMessage(pod *corev1.Pod, result workspaceobj.EnvironmentBuildResult) string {
	message := "The capture of the system part failed in Pod " + pod.Name
	if detail := cmp.Or(result.FailedStepMessage(), result.ErrorMessage()); detail != "" {
		message += ": " + detail
	}

	return message
}

// Failure is what to do about a failed build Pod.
type Failure struct {
	// Build is the status.build to report.
	Build *workspacesv1alpha1.EnvironmentBuildStatus
	// Reason and Message describe the failure on the Built condition.
	Reason  string
	Message string
	// RetryNow asks to replace the Pod with the next attempt, which Build
	// announces.
	RetryNow bool
	// RetryAt is when a transient failure is retried; zero when it is not.
	RetryAt time.Time
	// DecodeErr is why the Pod's result could not be read, for logs.
	DecodeErr error
}

// PlanFailure decides what to do about pod, a failed build of env, at now.
// build is the status.build that describes pod.
func PlanFailure(env *workspacesv1alpha1.WorkspaceEnvironment, pod *corev1.Pod, build *workspacesv1alpha1.EnvironmentBuildStatus, now time.Time) Failure {
	result, decodeErr := workspaceobj.DecodeEnvironmentBuildResult(pod)
	result.ApplyStatus(build)
	build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseFailed

	failure := Failure{
		Build:     build,
		Reason:    workspacesv1alpha1.EnvironmentReasonBuildFailed,
		Message:   "The build Pod failed",
		DecodeErr: decodeErr,
	}

	switch {
	case result.Apply != nil && result.Apply.FailureReason == report.ApplyFailureReasonEmptyPrefix:
		failure.Reason = workspacesv1alpha1.EnvironmentReasonEmptyPrefix
		failure.Message = "The build succeeded but " + result.Apply.Error + "; a Prefix environment keeps everything under its directory, see RC_ENV_PREFIX"
	case result.FailedStepMessage() != "":
		failure.Message = result.FailedStepMessage()
	case build.FailedStep != "":
		failure.Message = "Step " + build.FailedStep + " failed; see the logs of Pod " + pod.Name
	case result.ErrorMessage() != "":
		failure.Message += ": " + result.ErrorMessage()
	}

	if failure.Reason != workspacesv1alpha1.EnvironmentReasonBuildFailed || !result.Transient() {
		return failure
	}

	attempt := workspaceobj.EnvironmentBuildPodAttempt(pod)
	if attempt >= MaxAttempts {
		failure.Message = fmt.Sprintf("%s; it looked transient but failed after %d attempts; rcctl env build %s --retry builds it again", failure.Message, attempt, env.Name)
		return failure
	}

	retryAt := workspaceobj.EnvironmentBuildPodFinishedAt(pod).Add(workspaceobj.EnvironmentBuildRetryDelay(attempt))
	if wait := retryAt.Sub(now); wait > 0 {
		// Only the attempt failed. Publishing Failed here would stop rcctl
		// --wait before the controller starts the next attempt.
		build.Phase = workspacesv1alpha1.EnvironmentBuildPhasePending
		failure.Reason = workspacesv1alpha1.EnvironmentReasonBuilding
		failure.Message = fmt.Sprintf("%s; this looks transient, so the build is retried automatically in %s (attempt %d of %d)", failure.Message, wait.Round(time.Second), attempt+1, MaxAttempts)
		failure.RetryAt = retryAt

		return failure
	}

	failure.Build = NewStatus(workspacesv1alpha1.EnvironmentBuildPhasePending, "", build.EnvSpecDigest, build.Request, attempt+1)
	failure.Build.BuildKey = build.BuildKey
	failure.Reason = workspacesv1alpha1.EnvironmentReasonBuilding
	failure.Message = fmt.Sprintf("%s; this looks transient, so the build is retried automatically (attempt %d of %d)", failure.Message, attempt+1, MaxAttempts)
	failure.RetryNow = true

	return failure
}

// CaptureSpec returns the EnvSpec a capture Pod applies to a committed draft:
// the draft already holds everything but the system part, so the capture
// applies only the platform and the base image.
func CaptureSpec(spec *envspec.EnvSpec) *envspec.EnvSpec {
	return &envspec.EnvSpec{
		SchemaVersion: spec.SchemaVersion,
		Platform:      spec.Platform,
		Base:          spec.Base,
	}
}

// NeedsCommitCapture reports whether a commit of spec into env must capture
// its system part into an image first: a Linux Home environment that
// distributes an image keeps system changes only in that image.
func NeedsCommitCapture(env *workspacesv1alpha1.WorkspaceEnvironment, spec *envspec.EnvSpec) bool {
	return workspaceobj.EnvironmentCaptures(env) &&
		env.Spec.Scope != workspacesv1alpha1.EnvironmentScopePrefix &&
		workspaceobj.ChangesSystem(spec)
}
