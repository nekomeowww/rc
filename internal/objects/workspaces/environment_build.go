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
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/report"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

const (
	// EnvironmentBuildRequestAnnotation records, on a build Pod, the
	// spec.buildRequest it answers.
	EnvironmentBuildRequestAnnotation = metadata.AnnotationEnvironmentBuildRequest
	// EnvironmentBuildAttemptAnnotation records, on a build Pod, which
	// attempt at its EnvSpec and request it is, from 1.
	EnvironmentBuildAttemptAnnotation = metadata.AnnotationEnvironmentBuildAttempt
	// EnvironmentBuildCaptureAnnotation records, on a build Pod, whether it
	// was started with capture enabled ("true" or "false"), so promotion
	// inspects what the Pod actually ran rather than the current spec.
	EnvironmentBuildCaptureAnnotation = metadata.AnnotationEnvironmentBuildCapture
	// environmentBuildRetryBackoff is how long after the first failed attempt
	// the second one starts; each later wait is four times longer.
	environmentBuildRetryBackoff = 30 * time.Second
	// environmentImageRepositorySuffix is the path under which enva pushes
	// environment images, see builder.RegistryConfig.Prefix.
	environmentImageRepositorySuffix = "/envs"
	// environmentReplayHome is the scratch home of a replay, so steps that
	// write outside the prefix write nothing that the Workspace keeps.
	//
	// NOTICE: it is under /tmp because the runtime container's /tmp is its
	// own and is not a volume, so what a replay leaves there is gone with the
	// container; one directory per environment below it keeps replays apart.
	environmentReplayHome = "/tmp/rc-env"
	// MaxBuildErrorMessageLength bounds the error of a failed build that the
	// Built condition repeats.
	MaxBuildErrorMessageLength = 1024
)

// Reasons of the Built condition and the DraftReady reasons of a capture,
// which the API publishes for clients.
const (
	ReasonUnsupportedRuntime       = workspacesv1alpha1.EnvironmentReasonUnsupportedRuntime
	ReasonUnsupportedEnvSpecFields = workspacesv1alpha1.EnvironmentReasonUnsupportedEnvSpecFields
	ReasonOverlaysNeedPrefix       = workspacesv1alpha1.EnvironmentReasonOverlaysNeedPrefix
)

// EnvironmentBuildName names the build Pod and the ConfigMap of its builder
// configs. A WorkspaceEnvironment runs one build at a time.
func EnvironmentBuildName(environment string) string {
	return environment + "-build"
}

// EnvironmentCaptures reports whether builds of environment capture the
// EnvSpec into an image as well as replay it.
func EnvironmentCaptures(environment *workspacesv1alpha1.WorkspaceEnvironment) bool {
	return environment.Spec.Distribution != nil && environment.Spec.Distribution.Image != nil &&
		(environment.Spec.OS == "" || environment.Spec.OS == corev1.Linux)
}

// ChangesSystem reports whether spec installs anything into the root
// filesystem, which no volume keeps.
func ChangesSystem(spec *envspec.EnvSpec) bool {
	return spec != nil && spec.System != nil && (len(spec.System.Packages) > 0 || len(spec.System.Layers) > 0)
}

// NeedsCapturedSystemImage reports whether revision of environment changes the
// Linux system root filesystem without a captured image carrying those changes.
func NeedsCapturedSystemImage(
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	revision *workspacesv1alpha1.EnvironmentRevision,
	spec *envspec.EnvSpec,
) bool {
	linux := environment.Spec.OS == "" || environment.Spec.OS == corev1.Linux
	home := environment.Spec.Scope != workspacesv1alpha1.EnvironmentScopePrefix
	hasImage := revision != nil && revision.Image != ""

	return linux && home && !hasImage && ChangesSystem(spec)
}

// CheckEnvSpec returns the reason and message that reject spec for
// environment before it is built or committed, or "" when everything spec
// sets is honored: fields nothing applies, a runtime activation cannot
// honor, and overlays in a Home environment.
func CheckEnvSpec(environment *workspacesv1alpha1.WorkspaceEnvironment, spec *envspec.EnvSpec) (string, string) {
	if fields := builder.FindUnsupportedFields(spec); len(fields) > 0 {
		return ReasonUnsupportedEnvSpecFields, "it sets fields that rc does not apply: " + strings.Join(fields, ", ") + "; remove them"
	}

	err := validateEnvSpecRuntime(spec)
	if err != nil {
		return ReasonUnsupportedRuntime, err.Error()
	}

	if environment.Spec.Scope != workspacesv1alpha1.EnvironmentScopePrefix && len(spec.Overlays) > 0 {
		names := lo.Map(spec.Overlays, func(overlay envspec.OverlayRef, _ int) string { return overlay.Name })

		return ReasonOverlaysNeedPrefix, fmt.Sprintf("overlays %s install under %s, outside the home volume of Home environment %s, so a revision would lose them; "+
			"put them in a Prefix environment (a WorkspaceEnvironment with scope: Prefix) and list it in the Workspace", strings.Join(names, ", "), envspec.DefaultOverlayMountRoot, environment.Name)
	}

	return "", ""
}

// PlacePrefixEnvSpec returns a copy of spec whose overlays are inside the
// directory of the Prefix environment name, DefaultOverlayMountRoot/<name>,
// where its build Pod and its Workspaces mount the environment's volume. An
// overlay without mountPath goes into its own subdirectory,
// DefaultOverlayMountRoot/<name>/<overlay>, so activation paths stay the same
// wherever the volume is mounted. An overlay mounted outside the directory is
// an error, because nothing that holds the environment would hold it.
func PlacePrefixEnvSpec(name string, spec *envspec.EnvSpec) (*envspec.EnvSpec, error) {
	prefix := path.Join(envspec.DefaultOverlayMountRoot, name)
	placed := *spec

	placed.Overlays = slices.Clone(spec.Overlays)
	for index := range placed.Overlays {
		overlay := &placed.Overlays[index]
		if overlay.MountPath == "" {
			overlay.MountPath = path.Join(prefix, overlay.Name)
			continue
		}

		mountPath := path.Clean(overlay.MountPath)
		if mountPath != prefix && !strings.HasPrefix(mountPath, prefix+"/") {
			return nil, fmt.Errorf("overlay %s is mounted at %s, outside %s, where the Prefix environment %s is mounted; leave its mountPath unset or put it under %s", overlay.Name, mountPath, prefix, name, prefix)
		}
	}

	return &placed, nil
}

// NewEnvironmentBuildConfigs renders the builder configs of a build of spec:
// apply replays everything a volume keeps, and, when the build captures,
// build captures the system part into an image.
//
// NOTICE: apply never replays the system part. What it installs lives in the
// root filesystem, which the revision's volume does not keep, and a build Pod
// does not run as root. A capture keeps it in the image; without one,
// Workspaces refuse the revision (the SystemChangesNeedImage condition).
func NewEnvironmentBuildConfigs(environment *workspacesv1alpha1.WorkspaceEnvironment, spec *envspec.EnvSpec, runtime rcplatform.Runtime) (builder.Config, *builder.Config) {
	paths := runtime.BuildPaths()
	platform := spec.Platform
	platform.OS = envspec.OS(lo.CoalesceOrEmpty(environment.Spec.OS, corev1.Linux))
	secrets := lo.SliceToMap(environment.Spec.BuildSecretRefs, func(secret workspacesv1alpha1.EnvironmentBuildSecretReference) (string, string) {
		return secret.ID, runtime.BuildSecretFile(secret.ID)
	})

	replayed := *spec
	replayed.System = nil
	apply := builder.Config{
		EnvSpec:          &replayed,
		Platform:         platform,
		HomeDir:          paths.Home,
		ToolsDir:         paths.Tools,
		BuildSecretFiles: secrets,
	}
	// A Prefix environment keeps nothing in the home, so its tools are
	// installed into the prefix.
	if environment.Spec.Scope == workspacesv1alpha1.EnvironmentScopePrefix {
		apply.ToolDataDir = runtime.MountPath(path.Join(envspec.DefaultOverlayMountRoot, environment.Name, builder.ToolDataDirName))
	}

	if !EnvironmentCaptures(environment) {
		return apply, nil
	}

	// NOTICE: enva pushes an environment image to <prefix>/envs/<repoName>,
	// so a repository that ends in /envs/<name> maps onto it exactly; any
	// other repository gets /envs inserted before its last element.
	// TODO: pass distribution.image.repository through unchanged once
	// builder.RegistryConfig takes a whole repository.
	repository := environment.Spec.Distribution.Image.Repository
	prefix, name := path.Split(repository)
	captured := *spec
	captured.Overlays = nil
	captured.UserSpace = nil

	build := &builder.Config{
		EnvSpec:  &captured,
		Platform: platform,
		HomeDir:  paths.Home,
		ToolsDir: paths.Tools,
		Registry: &builder.RegistryConfig{
			Prefix:   strings.TrimSuffix(strings.TrimSuffix(prefix, "/"), environmentImageRepositorySuffix),
			RepoName: name,
		},
		BuildSecretFiles: secrets,
		PreparedDir:      paths.Prepared,
		OutputDir:        paths.Output,
	}
	if environment.Spec.Distribution.Image.PushSecretRef != nil {
		build.Registry.PushCredentialsFile = paths.PushCredentials
	}

	return apply, build
}

// NewEnvironmentReplayConfig renders the builder.Config used to replay a
// Prefix environment inside a Workspace runtime Pod.
func NewEnvironmentReplayConfig(prefix PrefixEnvironment, runtime rcplatform.Runtime) builder.Config {
	// TODO: replayed steps cannot read spec.buildSecretRefs, which would
	// have to be mounted into the replay initializer only, not into the
	// runtime it shares mounts with. Mount them once an initializer
	// can have mounts of its own.
	// TODO: Windows replay takes the overlay tools from PATH until a
	// Windows tools bundle exists (environments design, section 3).
	var arch envspec.Arch
	if prefix.EnvSpec != nil {
		arch = prefix.EnvSpec.Platform.Arch
	}

	return builder.Config{
		EnvSpec: prefix.EnvSpec,
		Platform: envspec.PlatformSpec{
			OS:   envspec.OS(runtime.OS()),
			Arch: arch,
		},
		Only:        builder.ApplyPartUser,
		HomeDir:     runtime.MountPath(path.Join(environmentReplayHome, prefix.Pinned.Name)),
		ToolDataDir: runtime.MountPath(path.Join(rcplatform.EnvironmentRoot, prefix.Pinned.Name, builder.ToolDataDirName)),
	}
}

// NewEnvironmentActivation converts the activation that `rc-kube env
// apply` derived.
func NewEnvironmentActivation(activation builder.Activation) *workspacesv1alpha1.EnvironmentActivation {
	if len(activation.Env) == 0 && len(activation.PathPrepend) == 0 && len(activation.ShellHooks) == 0 {
		return nil
	}

	return &workspacesv1alpha1.EnvironmentActivation{
		Env: lo.Map(slices.Sorted(maps.Keys(activation.Env)), func(name string, _ int) workspacesv1alpha1.EnvironmentVariable {
			return workspacesv1alpha1.EnvironmentVariable{
				Name:  name,
				Value: activation.Env[name],
			}
		}),
		PathPrepend: slices.Clone(activation.PathPrepend),
		ShellHooks: lo.Map(activation.ShellHooks, func(hook string, _ int) workspacesv1alpha1.EnvironmentActivationShellHook {
			return workspacesv1alpha1.EnvironmentActivationShellHook{Path: hook}
		}),
	}
}

// environmentBuildStepStatuses maps the step statuses of enva onto the API.
var environmentBuildStepStatuses = map[report.StepStatus]workspacesv1alpha1.EnvironmentBuildStepStatus{
	report.StepStatusStarted:   workspacesv1alpha1.EnvironmentBuildStepStatusStarted,
	report.StepStatusRunning:   workspacesv1alpha1.EnvironmentBuildStepStatusStarted,
	report.StepStatusCached:    workspacesv1alpha1.EnvironmentBuildStepStatusCached,
	report.StepStatusCompleted: workspacesv1alpha1.EnvironmentBuildStepStatusCompleted,
	report.StepStatusFailed:    workspacesv1alpha1.EnvironmentBuildStepStatusFailed,
	report.StepStatusSkipped:   workspacesv1alpha1.EnvironmentBuildStepStatusSkipped,
}

// EnvironmentBuildResult is what the termination logs of a finished build
// Pod report.
type EnvironmentBuildResult struct {
	Apply   *report.ApplyResult
	Capture *report.BuildResult
	// ActivationInLog reports that the apply result's activation did not fit
	// its termination log and ends the apply container's log instead.
	ActivationInLog bool
	// Unreadable summarizes a container exit without including its raw output.
	Unreadable        string
	transientFallback bool
}

// DecodeEnvironmentBuildResult decodes the termination reports of a build Pod.
// An unreadable report yields a safe exit summary and preserves retry hints.
func DecodeEnvironmentBuildResult(pod *corev1.Pod) (EnvironmentBuildResult, error) {
	terminated := func(statuses []corev1.ContainerStatus, name string) *corev1.ContainerStateTerminated {
		status, found := lo.Find(statuses, func(status corev1.ContainerStatus) bool { return status.Name == name })
		if !found {
			return nil
		}

		return status.State.Terminated
	}

	var (
		result EnvironmentBuildResult
		errs   []error
	)

	decode := func(state *corev1.ContainerStateTerminated, name string, into any) bool {
		if state == nil {
			return false
		}

		message := strings.TrimSpace(state.Message)
		if message != "" {
			// FallbackToLogsOnError can supply an arbitrary log line, including
			// JSON with an "error" field. Check for the required enva report
			// fields before trusting the decoded diagnostics.
			data := []byte(message)

			var header struct {
				Phase      report.Outcome     `json:"phase"`
				Activation *report.Activation `json:"activation"`
			}

			if json.Unmarshal(data, &header) == nil {
				publish := name == rcplatform.BuildPublishContainerName && (header.Phase == report.OutcomeSucceeded || header.Phase == report.OutcomeFailed || header.Phase == report.OutcomeCancelled)
				apply := name == rcplatform.BuildApplyContainerName && header.Activation != nil
				if (publish || apply) && json.Unmarshal(data, into) == nil {
					return true
				}
			}

			result.transientFallback = result.transientFallback || transientBuildFailure(message)

			errs = append(errs, fmt.Errorf("decode the %s termination log: invalid build report (exit code %d)", name, state.ExitCode))
		}

		if state.ExitCode != 0 || message != "" {
			result.Unreadable = fmt.Sprintf("the %s container exited with code %d", name, state.ExitCode)
			if state.Reason == "OOMKilled" {
				result.Unreadable += " (OOMKilled)"
			}
		}

		return false
	}

	capture := new(report.BuildResult)
	if decode(terminated(pod.Status.InitContainerStatuses, rcplatform.BuildPublishContainerName), rcplatform.BuildPublishContainerName, capture) {
		result.Capture = capture
	}

	apply := new(report.ApplyTerminationLog)
	if decode(terminated(pod.Status.ContainerStatuses, rcplatform.BuildApplyContainerName), rcplatform.BuildApplyContainerName, apply) {
		result.Apply = &apply.ApplyResult
		result.ActivationInLog = apply.ActivationInLog
	}

	return result, errors.Join(errs...)
}

// ErrorMessage returns the error that ended the build outside a step, at most
// maxBuildErrorMessageLength bytes, or "" without one.
func (result EnvironmentBuildResult) ErrorMessage() string {
	var message string
	if result.Capture != nil {
		message = result.Capture.Error
	}

	if result.Apply != nil && result.Apply.Error != "" {
		message = result.Apply.Error
	}

	if message == "" {
		message = result.Unreadable
	}

	return lo.Ellipsis(message, MaxBuildErrorMessageLength)
}

// FailedStepMessage says which step failed with the end of its log, at most
// maxBuildErrorMessageLength bytes of it, or its error without a log. It
// returns "" when no step failed.
func (result EnvironmentBuildResult) FailedStepMessage() string {
	var failed *report.FailedStep
	if result.Capture != nil && result.Capture.FailedStep != nil {
		failed = result.Capture.FailedStep
	}

	if result.Apply != nil && result.Apply.FailedStep != nil {
		failed = result.Apply.FailedStep
	}

	if failed == nil {
		return ""
	}

	detail := strings.TrimSpace(lo.CoalesceOrEmpty(failed.LogTail, failed.Error))
	if detail == "" {
		return fmt.Sprintf("Step %s failed", failed.Name)
	}

	if len(detail) > MaxBuildErrorMessageLength {
		detail = "..." + strings.ToValidUTF8(detail[len(detail)-MaxBuildErrorMessageLength:], "")
	}

	return fmt.Sprintf("Step %s failed: %s", failed.Name, detail)
}

// ApplyStatus writes the result into build: its steps, the latest
// workspacesv1alpha1 allows, the step that failed, and the build key of a
// capture.
func (result EnvironmentBuildResult) ApplyStatus(build *workspacesv1alpha1.EnvironmentBuildStatus) {
	var summaries []report.BuildStepSummary
	if result.Capture != nil {
		summaries = append(summaries, result.Capture.Steps...)
		if result.Capture.ResolvedEnv != nil && result.Capture.ResolvedEnv.BuildKey != "" {
			build.BuildKey = result.Capture.ResolvedEnv.BuildKey
		}

		if result.Capture.FailedStep != nil {
			build.FailedStep = result.Capture.FailedStep.Name
		}
	}

	if result.Apply != nil {
		summaries = append(summaries, result.Apply.Steps...)
		if result.Apply.FailedStep != nil {
			build.FailedStep = result.Apply.FailedStep.Name
		}
	}

	build.Steps = nil

	for _, summary := range summaries {
		if status, known := environmentBuildStepStatuses[summary.Status]; known {
			build.Steps = append(build.Steps, workspacesv1alpha1.EnvironmentBuildStep{
				Name:   summary.Name,
				Status: status,
			})
		}
	}

	if len(build.Steps) > report.MaxBuildResultSteps {
		build.Steps = build.Steps[len(build.Steps)-report.MaxBuildResultSteps:]
	}
}

// BuildingMessage says which Pod builds environment and, when the current
// revision has a volume, that the build does not carry it over: a replay
// starts from blank storage, so what a committed draft holds and the EnvSpec
// does not recreate is not in the next revision.
func BuildingMessage(environment *workspacesv1alpha1.WorkspaceEnvironment, pod string) string {
	message := "Building the EnvSpec in Pod " + pod
	if current := FindEnvironmentRevision(environment.Status, environment.Status.CurrentRevision); current != nil && current.VolumeClaimName != "" {
		message += fmt.Sprintf("; it starts from blank storage, so files that only revision %d holds are not in the new revision", current.Revision)
	}

	return message
}

// transientBuildFailures are what the logs of failures that a later attempt
// can pass say, lowercased: name resolution, connections, TLS, and downloads
// that broke or met a busy server.
var transientBuildFailures = []string{
	"temporary failure in name resolution",
	"could not resolve host",
	"no such host",
	"connection reset",
	"connection refused",
	"connection timed out",
	"network is unreachable",
	"i/o timeout",
	"tls handshake timeout",
	"unexpected eof",
	"early eof",
	"gnutls recv error",
	"curl: (6)",
	"curl: (7)",
	"curl: (18)",
	"curl: (28)",
	"curl: (35)",
	"curl: (52)",
	"curl: (56)",
	"failed to download",
	"429 too many requests",
	"502 bad gateway",
	"503 service unavailable",
	"504 gateway timeout",
}

// Transient reports whether the failure looks like one that a later attempt
// can pass, such as a broken download, rather than one of the EnvSpec.
func (result EnvironmentBuildResult) Transient() bool {
	return result.transientFallback || transientBuildFailure(result.FailedStepMessage()) || transientBuildFailure(result.ErrorMessage())
}

func transientBuildFailure(message string) bool {
	text := strings.ToLower(message)

	return lo.SomeBy(transientBuildFailures, func(pattern string) bool { return strings.Contains(text, pattern) })
}

// EnvironmentBuildRetryDelay is how long after attempt failed the next
// attempt starts.
func EnvironmentBuildRetryDelay(attempt int32) time.Duration {
	return environmentBuildRetryBackoff << (2 * (max(attempt, 1) - 1))
}

// NextEnvironmentBuildAttempt returns the attempt a new build of digest is:
// the one status.build announced for a retry of the same EnvSpec and
// request, or 1.
func NextEnvironmentBuildAttempt(environment *workspacesv1alpha1.WorkspaceEnvironment, digest string) int32 {
	build := environment.Status.Build
	if build != nil && build.EnvSpecDigest == digest && build.Request == environment.Spec.BuildRequest && build.Attempt > 0 {
		return build.Attempt
	}

	return 1
}

// EnvironmentBuildPodRequest returns the spec.buildRequest pod answers.
func EnvironmentBuildPodRequest(pod *corev1.Pod) int64 {
	request, _ := strconv.ParseInt(pod.Annotations[EnvironmentBuildRequestAnnotation], 10, 64)

	return request
}

// EnvironmentBuildPodCaptures reports whether pod was started with capture
// enabled, reading the annotation recorded at creation (or checking for the
// publish init container on Pods created before the annotation existed).
func EnvironmentBuildPodCaptures(pod *corev1.Pod) bool {
	if value, ok := pod.Annotations[EnvironmentBuildCaptureAnnotation]; ok {
		return value == "true"
	}

	return lo.ContainsBy(pod.Spec.InitContainers, func(container corev1.Container) bool {
		return container.Name == rcplatform.BuildPublishContainerName
	})
}

// EnvironmentBuildPodAttempt returns which attempt pod is, from 1.
func EnvironmentBuildPodAttempt(pod *corev1.Pod) int32 {
	attempt, err := strconv.ParseInt(pod.Annotations[EnvironmentBuildAttemptAnnotation], 10, 32)
	if err != nil || attempt < 1 {
		return 1
	}

	return int32(attempt)
}

// EnvironmentBuildPodFinishedAt returns when the last container of pod
// that terminated finished, or when pod was created without one.
func EnvironmentBuildPodFinishedAt(pod *corev1.Pod) time.Time {
	var finished time.Time
	for _, status := range append(slices.Clone(pod.Status.InitContainerStatuses), pod.Status.ContainerStatuses...) {
		if terminated := status.State.Terminated; terminated != nil && terminated.FinishedAt.After(finished) {
			finished = terminated.FinishedAt.Time
		}
	}

	if finished.IsZero() {
		return pod.CreationTimestamp.Time
	}

	return finished
}
