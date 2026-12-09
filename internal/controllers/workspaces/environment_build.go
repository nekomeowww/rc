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
	"cmp"
	"context"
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
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/report"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/version"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	// environmentBuildDigestAnnotation records, on a build Pod and its
	// volume claim, the envSpecDigest of the EnvSpec they build.
	environmentBuildDigestAnnotation = "workspaces.rc.ayaka.io/envspec-digest"
	// environmentBuildClaimAnnotation records the volume claim a build Pod
	// writes, which becomes the volume of the revision it builds.
	environmentBuildClaimAnnotation = "workspaces.rc.ayaka.io/build-volume-claim"
	// environmentCommitAnnotation records, on a build Pod that captures the
	// system part of a commit, the spec.commit it captures for.
	environmentCommitAnnotation = "workspaces.rc.ayaka.io/commit"
	// environmentBuildRequestAnnotation records, on a build Pod, the
	// spec.buildRequest it answers.
	environmentBuildRequestAnnotation = "workspaces.rc.ayaka.io/build-request"
	// environmentBuildAttemptAnnotation records, on a build Pod, which
	// attempt at its EnvSpec and request it is, from 1.
	environmentBuildAttemptAnnotation = "workspaces.rc.ayaka.io/build-attempt"
	// environmentBuildCaptureAnnotation records, on a build Pod, whether it
	// was started with capture enabled ("true" or "false"), so promotion
	// inspects what the Pod actually ran rather than the current spec.
	environmentBuildCaptureAnnotation = "workspaces.rc.ayaka.io/build-capture"
	// maxEnvironmentBuildAttempts bounds the attempts at a build whose
	// failures look transient.
	//
	// NOTICE: three attempts, 30 seconds then 2 minutes apart, ride out the
	// broken downloads and connection resets seen from a build Pod's egress,
	// which mostly clear within a minute, without hiding a failure that
	// stays for long; rcctl env build --retry starts over.
	maxEnvironmentBuildAttempts int32 = 3
	// environmentBuildRetryBackoff is how long after the first failed attempt
	// the second one starts; each later wait is four times longer.
	environmentBuildRetryBackoff = 30 * time.Second
	// environmentEnvSpecSourceIndex indexes WorkspaceEnvironments by the
	// ConfigMap that spec.envSpec selects.
	environmentEnvSpecSourceIndex = "workspaces.rc.ayaka.io/envspec-configmap"
	// environmentImageRepositorySuffix is the path under which enva pushes
	// environment images, see builder.RegistryConfig.Prefix.
	environmentImageRepositorySuffix = "/envs"
	// maxBuildErrorMessageLength bounds the error of a failed build that the
	// Built condition repeats.
	maxBuildErrorMessageLength = 1024
)

// Reasons of the Built condition and the DraftReady reasons of a capture,
// which the API publishes for clients.
const (
	reasonEnvSpecNotFound          = workspacesv1alpha1.EnvironmentReasonEnvSpecNotFound
	reasonInvalidEnvSpec           = workspacesv1alpha1.EnvironmentReasonInvalidEnvSpec
	reasonOverlayOutsidePrefix     = workspacesv1alpha1.EnvironmentReasonOverlayOutsidePrefix
	reasonUnsupportedRuntime       = workspacesv1alpha1.EnvironmentReasonUnsupportedRuntime
	reasonUnsupportedEnvSpecFields = workspacesv1alpha1.EnvironmentReasonUnsupportedEnvSpecFields
	reasonOverlaysNeedPrefix       = workspacesv1alpha1.EnvironmentReasonOverlaysNeedPrefix
	reasonCapturingSystem          = workspacesv1alpha1.EnvironmentReasonCapturingSystem
	reasonCaptureFailed            = workspacesv1alpha1.EnvironmentReasonCaptureFailed
	reasonEmptyPrefix              = workspacesv1alpha1.EnvironmentReasonEmptyPrefix
	reasonBuilding                 = workspacesv1alpha1.EnvironmentReasonBuilding
	reasonBuildFailed              = workspacesv1alpha1.EnvironmentReasonBuildFailed
	reasonBuildSucceeded           = workspacesv1alpha1.EnvironmentReasonBuildSucceeded
	reasonEnvSpecCurrent           = workspacesv1alpha1.EnvironmentReasonEnvSpecCurrent
)

// environmentBuildName names the build Pod and the ConfigMap of its builder
// configs. A WorkspaceEnvironment runs one build at a time.
func environmentBuildName(environment string) string {
	return environment + "-build"
}

// envToolsImageOrDefault returns the configured env-tools image, or the
// official image of this controller version.
func envToolsImageOrDefault(image string) string {
	if image != "" {
		return image
	}

	return version.DefaultEnvToolsImage()
}

// environmentCaptures reports whether builds of environment capture the
// EnvSpec into an image as well as replay it.
func environmentCaptures(environment *workspacesv1alpha1.WorkspaceEnvironment) bool {
	return environment.Spec.Distribution != nil && environment.Spec.Distribution.Image != nil &&
		(environment.Spec.OS == "" || environment.Spec.OS == corev1.Linux)
}

// changesSystem reports whether spec installs anything into the root
// filesystem, which no volume keeps.
func changesSystem(spec *envspec.EnvSpec) bool {
	return spec != nil && spec.System != nil && (len(spec.System.Packages) > 0 || len(spec.System.Layers) > 0)
}

// checkEnvSpec returns the reason and message that reject spec for
// environment before it is built or committed, or "" when everything spec
// sets is honored: fields nothing applies, a runtime activation cannot
// honor, and overlays in a Home environment.
func checkEnvSpec(environment *workspacesv1alpha1.WorkspaceEnvironment, spec *envspec.EnvSpec) (string, string) {
	if fields := builder.FindUnsupportedFields(spec); len(fields) > 0 {
		return reasonUnsupportedEnvSpecFields, "it sets fields that rc does not apply: " + strings.Join(fields, ", ") + "; remove them"
	}

	err := validateEnvSpecRuntime(spec)
	if err != nil {
		return reasonUnsupportedRuntime, err.Error()
	}

	if environment.Spec.Scope != workspacesv1alpha1.EnvironmentScopePrefix && len(spec.Overlays) > 0 {
		names := lo.Map(spec.Overlays, func(overlay envspec.OverlayRef, _ int) string { return overlay.Name })

		return reasonOverlaysNeedPrefix, fmt.Sprintf("overlays %s install under %s, outside the home volume of Home environment %s, so a revision would lose them; "+
			"put them in a Prefix environment (a WorkspaceEnvironment with scope: Prefix) and list it in the Workspace", strings.Join(names, ", "), envspec.DefaultOverlayMountRoot, environment.Name)
	}

	return "", ""
}

// placePrefixEnvSpec returns a copy of spec whose overlays are inside the
// directory of the Prefix environment name, DefaultOverlayMountRoot/<name>,
// where its build Pod and its Workspaces mount the environment's volume. An
// overlay without mountPath goes into its own subdirectory,
// DefaultOverlayMountRoot/<name>/<overlay>, so activation paths stay the same
// wherever the volume is mounted. An overlay mounted outside the directory is
// an error, because nothing that holds the environment would hold it.
func placePrefixEnvSpec(name string, spec *envspec.EnvSpec) (*envspec.EnvSpec, error) {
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

// newEnvironmentBuildConfigs renders the builder configs of a build of spec:
// apply replays everything a volume keeps, and, when the build captures,
// build captures the system part into an image.
//
// NOTICE: apply never replays the system part. What it installs lives in the
// root filesystem, which the revision's volume does not keep, and a build Pod
// does not run as root. A capture keeps it in the image; without one,
// Workspaces refuse the revision (the SystemChangesNeedImage condition).
func newEnvironmentBuildConfigs(environment *workspacesv1alpha1.WorkspaceEnvironment, spec *envspec.EnvSpec, runtime rcplatform.Runtime) (builder.Config, *builder.Config) {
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

	if !environmentCaptures(environment) {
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

// newEnvironmentActivation converts the activation that `rc-kube env
// apply` derived.
func newEnvironmentActivation(activation builder.Activation) *workspacesv1alpha1.EnvironmentActivation {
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

// environmentBuildResult is what the termination logs of a finished build
// Pod report.
type environmentBuildResult struct {
	apply   *report.ApplyResult
	capture *report.BuildResult
	// activationInLog reports that the apply result's activation did not fit
	// its termination log and ends the apply container's log instead.
	activationInLog bool
	// unreadable is what a container that wrote no result reported instead:
	// the end of its log, which FallbackToLogsOnError puts in its
	// termination message, or how it exited.
	unreadable string
}

// decodeEnvironmentBuildResult decodes the termination logs of pod. A
// container that has not terminated, or wrote no log, reports nothing. A
// container whose termination message is not a result, such as one that
// failed before writing it, reports the message or how it exited in
// unreadable.
func decodeEnvironmentBuildResult(pod *corev1.Pod) (environmentBuildResult, error) {
	terminated := func(statuses []corev1.ContainerStatus, name string) *corev1.ContainerStateTerminated {
		status, found := lo.Find(statuses, func(status corev1.ContainerStatus) bool { return status.Name == name })
		if !found {
			return nil
		}

		return status.State.Terminated
	}

	var (
		result environmentBuildResult
		errs   []error
	)

	decode := func(state *corev1.ContainerStateTerminated, name string, into any) bool {
		if state == nil {
			return false
		}

		message := strings.TrimSpace(state.Message)
		if message != "" && json.Unmarshal([]byte(message), into) == nil {
			return true
		}

		if state.ExitCode != 0 || message != "" {
			detail := fmt.Sprintf("the %s container exited with code %d", name, state.ExitCode)
			if state.Reason != "" {
				detail += " (" + state.Reason + ")"
			}

			if message != "" {
				detail += ": " + message
			}

			result.unreadable = detail
		}

		if message != "" {
			errs = append(errs, fmt.Errorf("decode the %s termination log: %s", name, lo.Ellipsis(message, maxBuildErrorMessageLength)))
		}

		return false
	}

	capture := new(report.BuildResult)
	if decode(terminated(pod.Status.InitContainerStatuses, rcplatform.BuildPublishContainerName), rcplatform.BuildPublishContainerName, capture) {
		result.capture = capture
	}

	apply := new(report.ApplyTerminationLog)
	if decode(terminated(pod.Status.ContainerStatuses, rcplatform.BuildApplyContainerName), rcplatform.BuildApplyContainerName, apply) {
		result.apply = &apply.ApplyResult
		result.activationInLog = apply.ActivationInLog
	}

	return result, errors.Join(errs...)
}

// errorMessage returns the error that ended the build outside a step, at most
// maxBuildErrorMessageLength bytes, or "" without one.
func (result environmentBuildResult) errorMessage() string {
	var message string
	if result.capture != nil {
		message = result.capture.Error
	}

	if result.apply != nil && result.apply.Error != "" {
		message = result.apply.Error
	}

	if message == "" && result.unreadable != "" {
		// The end of a log is where its error is.
		message = result.unreadable
		if len(message) > maxBuildErrorMessageLength {
			message = "..." + strings.ToValidUTF8(message[len(message)-maxBuildErrorMessageLength:], "")
		}
	}

	return lo.Ellipsis(message, maxBuildErrorMessageLength)
}

// failedStepMessage says which step failed with the end of its log, at most
// maxBuildErrorMessageLength bytes of it, or its error without a log. It
// returns "" when no step failed.
func (result environmentBuildResult) failedStepMessage() string {
	var failed *report.FailedStep
	if result.capture != nil && result.capture.FailedStep != nil {
		failed = result.capture.FailedStep
	}

	if result.apply != nil && result.apply.FailedStep != nil {
		failed = result.apply.FailedStep
	}

	if failed == nil {
		return ""
	}

	detail := strings.TrimSpace(lo.CoalesceOrEmpty(failed.LogTail, failed.Error))
	if detail == "" {
		return fmt.Sprintf("Step %s failed", failed.Name)
	}

	if len(detail) > maxBuildErrorMessageLength {
		detail = "..." + strings.ToValidUTF8(detail[len(detail)-maxBuildErrorMessageLength:], "")
	}

	return fmt.Sprintf("Step %s failed: %s", failed.Name, detail)
}

// applyStatus writes the result into build: its steps, the latest
// workspacesv1alpha1 allows, the step that failed, and the build key of a
// capture.
func (result environmentBuildResult) applyStatus(build *workspacesv1alpha1.EnvironmentBuildStatus) {
	var summaries []report.BuildStepSummary
	if result.capture != nil {
		summaries = append(summaries, result.capture.Steps...)
		if result.capture.ResolvedEnv != nil && result.capture.ResolvedEnv.BuildKey != "" {
			build.BuildKey = result.capture.ResolvedEnv.BuildKey
		}

		if result.capture.FailedStep != nil {
			build.FailedStep = result.capture.FailedStep.Name
		}
	}

	if result.apply != nil {
		summaries = append(summaries, result.apply.Steps...)
		if result.apply.FailedStep != nil {
			build.FailedStep = result.apply.FailedStep.Name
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

// reconcileEnvironmentBuild turns spec.envSpec into a revision: whenever the
// EnvSpec's digest differs from the current revision's envSpecDigest, it
// replays the EnvSpec into a blank volume in a build Pod, captures it into an
// image as well when spec.distribution.image is set on Linux, and records the
// result as the next revision. A failed build is not retried until the
// EnvSpec changes or the build Pod is deleted.
func (r *WorkspaceEnvironmentReconciler) reconcileEnvironmentBuild(ctx context.Context, key types.NamespacedName) (time.Duration, error) {
	environment := new(workspacesv1alpha1.WorkspaceEnvironment)

	err := r.Get(ctx, key, environment)
	if err != nil {
		return 0, client.IgnoreNotFound(err)
	}

	if environment.Spec.EnvSpec == nil {
		return 0, nil
	}

	reference := environment.Spec.EnvSpec.ConfigMapRef
	source := new(corev1.ConfigMap)

	err = r.Get(ctx, types.NamespacedName{Name: reference.Name, Namespace: environment.Namespace}, source)
	if err != nil && !apierrors.IsNotFound(err) {
		return 0, fmt.Errorf("get EnvSpec ConfigMap: %w", err)
	}

	data := lo.CoalesceOrEmpty(source.Data[reference.Key], string(source.BinaryData[reference.Key]))
	if data == "" {
		message := fmt.Sprintf("ConfigMap %s has no key %s", reference.Name, reference.Key)
		return 0, r.setEnvironmentBuildStatus(ctx, key, nil, metav1.ConditionFalse, reasonEnvSpecNotFound, message)
	}

	content := environmentRevisionContent{envSpec: []byte(data)}

	digest := content.digest()
	if current := findEnvironmentRevision(environment.Status, environment.Status.CurrentRevision); current != nil && current.EnvSpecDigest == digest {
		return 0, r.setEnvironmentBuildStatus(ctx, key, nil, metav1.ConditionTrue, reasonEnvSpecCurrent, "The current revision has this EnvSpec")
	}

	spec, err := envspec.ParseYAML(content.envSpec)
	if err != nil {
		build := &workspacesv1alpha1.EnvironmentBuildStatus{Phase: workspacesv1alpha1.EnvironmentBuildPhaseFailed, BuildKey: digest, EnvSpecDigest: digest, Request: environment.Spec.BuildRequest}
		return 0, r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonInvalidEnvSpec, err.Error())
	}

	content.spec = spec
	if reason, message := checkEnvSpec(environment, spec); reason != "" {
		build := &workspacesv1alpha1.EnvironmentBuildStatus{Phase: workspacesv1alpha1.EnvironmentBuildPhaseFailed, BuildKey: digest, EnvSpecDigest: digest, Request: environment.Spec.BuildRequest}
		return 0, r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reason, "The EnvSpec cannot be built: "+message)
	}

	if environment.Spec.Scope == workspacesv1alpha1.EnvironmentScopePrefix {
		spec, err = placePrefixEnvSpec(environment.Name, spec)
		if err != nil {
			build := &workspacesv1alpha1.EnvironmentBuildStatus{Phase: workspacesv1alpha1.EnvironmentBuildPhaseFailed, BuildKey: digest, EnvSpecDigest: digest, Request: environment.Spec.BuildRequest}
			return 0, r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonOverlayOutsidePrefix, "The EnvSpec cannot be built: "+err.Error())
		}

		err := spec.Validate()
		if err != nil {
			build := &workspacesv1alpha1.EnvironmentBuildStatus{Phase: workspacesv1alpha1.EnvironmentBuildPhaseFailed, BuildKey: digest, EnvSpecDigest: digest, Request: environment.Spec.BuildRequest}
			return 0, r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonInvalidEnvSpec, err.Error())
		}
	}

	pod := new(corev1.Pod)
	podKey := types.NamespacedName{Name: environmentBuildName(environment.Name), Namespace: environment.Namespace}

	err = r.Get(ctx, podKey, pod)
	if err != nil && !apierrors.IsNotFound(err) {
		return 0, fmt.Errorf("get WorkspaceEnvironment build Pod: %w", err)
	}

	if err == nil && pod.Annotations[environmentBuildDigestAnnotation] != digest {
		// The EnvSpec changed under a build; the next reconcile starts over
		// once the Pod is gone.
		return 0, r.deleteEnvironmentBuild(ctx, environment, pod)
	}

	if apierrors.IsNotFound(err) {
		return 0, r.startEnvironmentBuild(ctx, environment, spec, digest, nextEnvironmentBuildAttempt(environment, digest))
	}

	build := environment.Status.Build.DeepCopy()
	if build == nil || build.PodName != pod.Name {
		build = &workspacesv1alpha1.EnvironmentBuildStatus{PodName: pod.Name, BuildKey: digest, EnvSpecDigest: digest}
	}

	build.Request, build.Attempt = environmentBuildPodRequest(pod), environmentBuildPodAttempt(pod)
	if pod.Status.Phase == corev1.PodFailed && build.Request < environment.Spec.BuildRequest {
		// A retry of the same EnvSpec replaces the failed build.
		retry := &workspacesv1alpha1.EnvironmentBuildStatus{
			Phase: workspacesv1alpha1.EnvironmentBuildPhasePending, BuildKey: digest, EnvSpecDigest: digest,
			Request: environment.Spec.BuildRequest, Attempt: 1,
		}

		message := fmt.Sprintf("Retrying the failed build of this EnvSpec for build request %d", environment.Spec.BuildRequest)

		err := r.setEnvironmentBuildStatus(ctx, key, retry, metav1.ConditionFalse, reasonBuilding, message)
		if err != nil {
			return 0, err
		}

		return 0, r.deleteEnvironmentBuild(ctx, environment, pod)
	}

	switch pod.Status.Phase {
	case corev1.PodSucceeded:
		return 0, r.promoteEnvironmentBuild(ctx, environment, pod, content, build)
	case corev1.PodFailed:
		return r.reportFailedEnvironmentBuild(ctx, environment, pod, build)
	case corev1.PodRunning:
		build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseRunning
	default:
		build.Phase = workspacesv1alpha1.EnvironmentBuildPhasePending
	}

	return 0, r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonBuilding, buildingMessage(environment, pod.Name))
}

// startEnvironmentBuild creates the blank volume claim, the builder configs,
// and the Pod of a build of spec.
func (r *WorkspaceEnvironmentReconciler) startEnvironmentBuild(
	ctx context.Context,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	spec *envspec.EnvSpec,
	digest string,
	attempt int32,
) error {
	log := logf.FromContext(ctx)

	runtime, err := rcplatform.Resolve(rcplatform.Target{OS: environment.Spec.OS, Placement: rcplatform.Placement{
		NodeSelector: environment.Spec.NodeSelector, Tolerations: environment.Spec.Tolerations,
	}})
	if err != nil {
		return err
	}

	// A replay starts from blank storage, so the revision holds what the
	// EnvSpec makes and nothing an earlier revision left behind.
	claimName := volumeclaim.Name(volumeclaim.EnvironmentBuild, environment.Name, environment.Status.CurrentRevision+1)
	claim := new(corev1.PersistentVolumeClaim)

	err = r.Get(ctx, types.NamespacedName{Name: claimName, Namespace: environment.Namespace}, claim)
	if err == nil {
		// What an interrupted build left must not leak into this one. The
		// claim of a recorded revision is never reused, as revisions only
		// take numbers above the current one.
		err := volumeclaim.CheckOwner(claim, environment)
		if err != nil {
			return r.setEnvironmentBuildStatus(ctx, client.ObjectKeyFromObject(environment), nil, metav1.ConditionFalse, workspacesv1alpha1.ReasonVolumeClaimConflict, err.Error())
		}

		err = r.Delete(ctx, claim)
		if client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete stale build PersistentVolumeClaim: %w", err)
		}

		return nil
	}

	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get build PersistentVolumeClaim: %w", err)
	}

	claim = environmentVolumeClaim(environment, claimName, "")

	claim.Annotations = map[string]string{environmentBuildDigestAnnotation: digest}

	err = controllerutil.SetControllerReference(environment, claim, r.Scheme)
	if err != nil {
		return fmt.Errorf("set WorkspaceEnvironment owner on build PersistentVolumeClaim: %w", err)
	}

	err = r.Create(ctx, claim)
	if err != nil {
		return fmt.Errorf("create build PersistentVolumeClaim: %w", err)
	}

	apply, build := newEnvironmentBuildConfigs(environment, spec, runtime)

	pod, err := r.createEnvironmentBuildPod(ctx, environment, runtime, apply, build, claimName, map[string]string{
		environmentBuildDigestAnnotation:  digest,
		environmentBuildClaimAnnotation:   claimName,
		environmentBuildRequestAnnotation: strconv.FormatInt(environment.Spec.BuildRequest, 10),
		environmentBuildAttemptAnnotation: strconv.FormatInt(int64(attempt), 10),
	})
	if err != nil {
		return err
	}

	log.Info("Created WorkspaceEnvironment build Pod", "name", pod.Name, "envSpecDigest", digest, "capture", build != nil)

	status := &workspacesv1alpha1.EnvironmentBuildStatus{
		Phase:         workspacesv1alpha1.EnvironmentBuildPhasePending,
		PodName:       pod.Name,
		BuildKey:      digest,
		EnvSpecDigest: digest,
		Request:       environment.Spec.BuildRequest,
		Attempt:       attempt,
	}

	return r.setEnvironmentBuildStatus(ctx, client.ObjectKeyFromObject(environment), status, metav1.ConditionFalse, reasonBuilding, buildingMessage(environment, pod.Name))
}

// createEnvironmentBuildPod writes the builder configs apply and, when not
// nil, build into the build ConfigMap and creates the build Pod of
// environment, which writes the volume claim claimName.
func (r *WorkspaceEnvironmentReconciler) createEnvironmentBuildPod(
	ctx context.Context,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	runtime rcplatform.Runtime,
	apply builder.Config,
	build *builder.Config,
	claimName string,
	annotations map[string]string,
) (*corev1.Pod, error) {
	name := environmentBuildName(environment.Name)

	configs := map[string]any{rcplatform.BuildApplyConfigKey: apply}
	if build != nil {
		configs[rcplatform.BuildCaptureConfigKey] = build
	}

	configMap := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: environment.Namespace}}

	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, configMap, func() error {
		configMap.Labels = map[string]string{environmentManagedByLabel: environment.Name}

		configMap.Data = make(map[string]string, len(configs))
		for key, config := range configs {
			data, err := json.Marshal(config)
			if err != nil {
				return fmt.Errorf("encode %s: %w", key, err)
			}

			configMap.Data[key] = string(data)
		}

		return controllerutil.SetControllerReference(environment, configMap, r.Scheme)
	})
	if err != nil {
		return nil, fmt.Errorf("write build ConfigMap: %w", err)
	}

	podAnnotations := maps.Clone(annotations)
	if podAnnotations == nil {
		podAnnotations = make(map[string]string, 1)
	}

	podAnnotations[environmentBuildCaptureAnnotation] = strconv.FormatBool(build != nil)

	intent := rcplatform.BuildPodIntent{
		Metadata: metav1.ObjectMeta{
			Name:        name,
			Namespace:   environment.Namespace,
			Labels:      map[string]string{environmentManagedByLabel: environment.Name},
			Annotations: podAnnotations,
		},
		Image:         r.environmentImage(environment),
		RCKubeImage:   rcKubeImageOrDefault(r.RCKubeImage),
		EnvToolsImage: envToolsImageOrDefault(r.EnvToolsImage),
		VolumeClaim:   claimName,
		ConfigMap:     name,
		Resources:     environment.Spec.Resources,
		Secrets: lo.Map(environment.Spec.BuildSecretRefs, func(secret workspacesv1alpha1.EnvironmentBuildSecretReference, _ int) rcplatform.BuildSecret {
			return rcplatform.BuildSecret{
				ID:         secret.ID,
				SecretName: secret.SecretName,
				Key:        secret.Key,
			}
		}),
	}
	if environment.Spec.Scope == workspacesv1alpha1.EnvironmentScopePrefix {
		intent.MountPath = path.Join(envspec.DefaultOverlayMountRoot, environment.Name)
	}

	if build != nil {
		intent.Capture = &rcplatform.BuildCapture{}
		if reference := environment.Spec.Distribution.Image.PushSecretRef; reference != nil {
			intent.Capture.PushSecret = reference.Name
		}
	}

	pod, err := runtime.EnvironmentBuildPod(intent)
	if err != nil {
		return nil, fmt.Errorf("build WorkspaceEnvironment build Pod: %w", err)
	}

	err = controllerutil.SetControllerReference(environment, pod, r.Scheme)
	if err != nil {
		return nil, fmt.Errorf("set WorkspaceEnvironment owner on build Pod: %w", err)
	}

	err = r.Create(ctx, pod)
	if err != nil {
		return nil, fmt.Errorf("create WorkspaceEnvironment build Pod: %w", err)
	}

	return pod, nil
}

// captureCommittedSystem captures the system part of the EnvSpec that a
// commit carries into an image, in a build Pod whose apply stage replays
// nothing into the draft, so the revision the commit records holds the
// draft as its volume and the image that carries its system changes. It
// returns the image once the capture succeeded, and "" while it runs or
// after it failed, which DraftReady reports; committing again retries.
func (r *WorkspaceEnvironmentReconciler) captureCommittedSystem(
	ctx context.Context,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	draft string,
	content environmentRevisionContent,
) (string, error) {
	key := client.ObjectKeyFromObject(environment)
	request := strconv.FormatInt(environment.Spec.Commit, 10)
	digest := content.digest()
	pod := new(corev1.Pod)

	err := r.Get(ctx, types.NamespacedName{Name: environmentBuildName(environment.Name), Namespace: environment.Namespace}, pod)
	switch {
	case err == nil && pod.Annotations[environmentCommitAnnotation] != request:
		// The kept Pod of an earlier build or capture makes room.
		err := r.deleteEnvironmentBuild(ctx, environment, pod)
		if err != nil {
			return "", err
		}

		return "", r.setEnvironmentDraftCondition(ctx, key, reasonCapturingSystem, "Replacing the earlier build Pod before capturing the system part")
	case apierrors.IsNotFound(err):
		runtime, err := rcplatform.Resolve(rcplatform.Target{OS: environment.Spec.OS, Placement: rcplatform.Placement{
			NodeSelector: environment.Spec.NodeSelector, Tolerations: environment.Spec.Tolerations,
		}})
		if err != nil {
			return "", err
		}

		apply, build := newEnvironmentBuildConfigs(environment, content.spec, runtime)
		// The draft already holds everything but the system part.
		apply.EnvSpec = &envspec.EnvSpec{
			SchemaVersion: content.spec.SchemaVersion,
			Platform:      content.spec.Platform,
			Base:          content.spec.Base,
		}

		pod, err = r.createEnvironmentBuildPod(ctx, environment, runtime, apply, build, draft, map[string]string{
			environmentBuildDigestAnnotation: digest,
			environmentCommitAnnotation:      request,
		})
		if err != nil {
			return "", err
		}

		logf.FromContext(ctx).Info("Created WorkspaceEnvironment capture Pod for a commit", "name", pod.Name, "commit", request)
	case err != nil:
		return "", fmt.Errorf("get WorkspaceEnvironment build Pod: %w", err)
	}

	build := &workspacesv1alpha1.EnvironmentBuildStatus{PodName: pod.Name, BuildKey: digest, EnvSpecDigest: digest, Phase: workspacesv1alpha1.EnvironmentBuildPhasePending}
	switch pod.Status.Phase {
	case corev1.PodSucceeded:
		result, err := decodeEnvironmentBuildResult(pod)
		if err == nil && (result.capture == nil || result.capture.ResolvedEnv == nil || result.capture.ResolvedEnv.Image == "") {
			err = fmt.Errorf("the %s container reported no image", rcplatform.BuildPublishContainerName)
		}

		if err != nil {
			return "", r.setEnvironmentDraftCondition(ctx, key, reasonCaptureFailed, "The capture of the system part failed: "+err.Error())
		}

		result.applyStatus(build)

		build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseSucceeded

		err = r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionTrue, reasonBuildSucceeded, "Captured the system part of commit "+request)
		if err != nil {
			return "", err
		}

		return result.capture.ResolvedEnv.Image, nil
	case corev1.PodFailed:
		result, _ := decodeEnvironmentBuildResult(pod)
		result.applyStatus(build)
		build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseFailed

		message := "The capture of the system part failed in Pod " + pod.Name
		if detail := cmp.Or(result.failedStepMessage(), result.errorMessage()); detail != "" {
			message += ": " + detail
		}

		err := r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonBuildFailed, message)
		if err != nil {
			return "", err
		}

		return "", r.setEnvironmentDraftCondition(ctx, key, reasonCaptureFailed, message+"; commit again to retry")
	case corev1.PodRunning:
		build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseRunning
	default:
	}

	err = r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonBuilding, "Capturing the system part of commit "+request+" in Pod "+pod.Name)
	if err != nil {
		return "", err
	}

	return "", r.setEnvironmentDraftCondition(ctx, key, reasonCapturingSystem, "Capturing the system part into an image in Pod "+pod.Name+" before the revision becomes current")
}

// buildingMessage says which Pod builds environment and, when the current
// revision has a volume, that the build does not carry it over: a replay
// starts from blank storage, so what a committed draft holds and the EnvSpec
// does not recreate is not in the next revision.
func buildingMessage(environment *workspacesv1alpha1.WorkspaceEnvironment, pod string) string {
	message := "Building the EnvSpec in Pod " + pod
	if current := findEnvironmentRevision(environment.Status, environment.Status.CurrentRevision); current != nil && current.VolumeClaimName != "" {
		message += fmt.Sprintf("; it starts from blank storage, so files that only revision %d holds are not in the new revision", current.Revision)
	}

	return message
}

// promoteEnvironmentBuild records what a succeeded build Pod built as the
// next revision.
func (r *WorkspaceEnvironmentReconciler) promoteEnvironmentBuild(
	ctx context.Context,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	pod *corev1.Pod,
	content environmentRevisionContent,
	build *workspacesv1alpha1.EnvironmentBuildStatus,
) error {
	key := client.ObjectKeyFromObject(environment)

	result, err := decodeEnvironmentBuildResult(pod)
	if err == nil && result.apply == nil {
		err = fmt.Errorf("the %s container wrote no result", rcplatform.BuildApplyContainerName)
	}

	if err == nil && environmentBuildPodCaptures(pod) && (result.capture == nil || result.capture.ResolvedEnv == nil || result.capture.ResolvedEnv.Image == "") {
		err = fmt.Errorf("the %s container reported no image", rcplatform.BuildPublishContainerName)
	}

	if err != nil {
		build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseFailed
		return r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonBuildFailed, err.Error())
	}

	if result.activationInLog {
		activation, err := r.readApplyActivation(ctx, pod)
		if err != nil {
			build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseFailed

			message := fmt.Sprintf("Pod %s built the EnvSpec, but its activation, too large for a termination log, could not be read from the end of the %s container's log: %v",
				pod.Name, rcplatform.BuildApplyContainerName, err)

			statusErr := r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonBuildFailed, message)
			if statusErr != nil {
				return statusErr
			}

			return fmt.Errorf("read the activation of build Pod %s: %w", pod.Name, err)
		}

		result.apply.Activation = activation
	}

	result.applyStatus(build)
	build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseSucceeded
	content.activation = newEnvironmentActivation(result.apply.Activation)

	current := new(workspacesv1alpha1.WorkspaceEnvironment)

	err = r.Get(ctx, key, current)
	if err != nil {
		return fmt.Errorf("re-fetch WorkspaceEnvironment before build promotion: %w", err)
	}

	ensureCurrentEnvironmentRevision(current)
	revision := current.Status.CurrentRevision + 1

	entry, err := r.createEnvironmentRevision(ctx, current, revision, pod.Annotations[environmentBuildClaimAnnotation], content)
	if err != nil {
		return err
	}

	if result.capture != nil && result.capture.ResolvedEnv != nil {
		entry.Image = result.capture.ResolvedEnv.Image
	}

	current.Status.ObservedGeneration = current.Generation
	current.Status.CurrentRevision = revision
	current.Status.CurrentImage = r.environmentImage(current)
	current.Status.CurrentVolumeClaimName = entry.VolumeClaimName
	recordEnvironmentRevision(&current.Status, entry)
	current.Status.Activation = entry.Activation.DeepCopy()
	current.Status.Build = build
	meta.SetStatusCondition(&current.Status.Conditions, metav1.Condition{
		Type: workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt, Status: metav1.ConditionTrue,
		ObservedGeneration: current.Generation, Reason: reasonBuildSucceeded, Message: fmt.Sprintf("Revision %d was built from the EnvSpec", revision),
	})

	err = r.Status().Update(ctx, current)
	if err != nil {
		return fmt.Errorf("record built WorkspaceEnvironment revision: %w", err)
	}

	logf.FromContext(ctx).Info("Recorded built WorkspaceEnvironment revision", "revision", revision, "envSpecDigest", entry.EnvSpecDigest, "image", entry.Image)

	// The finished build Pod stays, so its logs can be read, until the
	// next build replaces it.
	configMap := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: environmentBuildName(environment.Name), Namespace: environment.Namespace}}

	err = r.deleteOwned(ctx, current, configMap)
	if err != nil {
		return fmt.Errorf("delete build ConfigMap: %w", err)
	}

	return r.collectEnvironmentRevisions(ctx, key)
}

// deleteEnvironmentBuild deletes a build Pod and, unless a revision recorded
// it, the volume claim it wrote.
func (r *WorkspaceEnvironmentReconciler) deleteEnvironmentBuild(ctx context.Context, environment *workspacesv1alpha1.WorkspaceEnvironment, pod *corev1.Pod) error {
	if !metav1.IsControlledBy(pod, environment) {
		return fmt.Errorf("build Pod %s is not owned by WorkspaceEnvironment %s", pod.Name, environment.Name)
	}

	err := client.IgnoreNotFound(r.Delete(ctx, pod))
	if err != nil {
		return fmt.Errorf("delete outdated build Pod: %w", err)
	}

	claimName := pod.Annotations[environmentBuildClaimAnnotation]
	if claimName == "" || lo.ContainsBy(environment.Status.Revisions, func(entry workspacesv1alpha1.EnvironmentRevision) bool { return entry.VolumeClaimName == claimName }) {
		return nil
	}

	claim := new(corev1.PersistentVolumeClaim)

	err = r.Get(ctx, types.NamespacedName{Name: claimName, Namespace: environment.Namespace}, claim)
	if err != nil {
		return client.IgnoreNotFound(err)
	}

	if volumeclaim.CheckOwner(claim, environment) != nil {
		return nil //nolint:nilerr // never delete a PVC not owned by this environment
	}

	return client.IgnoreNotFound(r.Delete(ctx, claim))
}

// setEnvironmentBuildStatus sets the Built condition and, when build is not
// nil, status.build. It writes nothing when neither changed.
func (r *WorkspaceEnvironmentReconciler) setEnvironmentBuildStatus(
	ctx context.Context,
	key types.NamespacedName,
	build *workspacesv1alpha1.EnvironmentBuildStatus,
	conditionStatus metav1.ConditionStatus,
	reason string,
	message string,
) error {
	current := new(workspacesv1alpha1.WorkspaceEnvironment)

	err := r.Get(ctx, key, current)
	if err != nil {
		return fmt.Errorf("re-fetch WorkspaceEnvironment before build status update: %w", err)
	}

	updated := current.DeepCopy()
	if build != nil {
		updated.Status.Build = build
	}

	meta.SetStatusCondition(&updated.Status.Conditions, metav1.Condition{
		Type: workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt, Status: conditionStatus,
		ObservedGeneration: updated.Generation, Reason: reason, Message: message,
	})

	if equality.Semantic.DeepEqual(current.Status, updated.Status) {
		return nil
	}

	err = r.Status().Update(ctx, updated)
	if err != nil {
		return fmt.Errorf("update WorkspaceEnvironment build status: %w", err)
	}

	return nil
}

// reconcileSystemImageCondition reports SystemChangesNeedImage: True when
// the current revision's EnvSpec changes the system of a Linux Home
// environment and the revision has no captured image that carries those
// changes, which Workspaces then refuse.
func (r *WorkspaceEnvironmentReconciler) reconcileSystemImageCondition(ctx context.Context, key types.NamespacedName) error {
	environment := new(workspacesv1alpha1.WorkspaceEnvironment)

	err := r.Get(ctx, key, environment)
	if err != nil {
		return client.IgnoreNotFound(err)
	}

	entry := findEnvironmentRevision(environment.Status, environment.Status.CurrentRevision)

	content, err := r.fetchEnvironmentRevisionContent(ctx, environment.Namespace, entry)
	if err != nil {
		return err
	}

	var spec *envspec.EnvSpec
	if len(content.envSpec) > 0 {
		spec, err = envspec.ParseYAML(content.envSpec)
		if err != nil {
			return err
		}
	}

	condition := metav1.Condition{
		Type: workspacesv1alpha1.WorkspaceEnvironmentConditionSystemChangesNeedImage, Status: metav1.ConditionFalse,
		ObservedGeneration: environment.Generation, Reason: "NoUncapturedSystemChanges", Message: "Workspaces can use the current revision: it changes no system files that an image would have to carry",
	}
	linux := environment.Spec.OS == "" || environment.Spec.OS == corev1.Linux

	home := environment.Spec.Scope != workspacesv1alpha1.EnvironmentScopePrefix
	if linux && home && changesSystem(spec) && entry.Image == "" {
		condition.Status = metav1.ConditionTrue
		condition.Reason = "SystemNotCaptured"
		condition.Message = "The current revision changes the system (system packages or layers) but has no captured image, and Workspaces cannot use system changes without one, so they refuse this revision; " +
			"set spec.distribution.image so the next commit or build captures the system part into an image, or remove the system part from the EnvSpec"
	}

	updated := environment.DeepCopy()
	meta.SetStatusCondition(&updated.Status.Conditions, condition)

	if equality.Semantic.DeepEqual(environment.Status, updated.Status) {
		return nil
	}

	err = r.Status().Update(ctx, updated)
	if err != nil {
		return fmt.Errorf("update WorkspaceEnvironment SystemChangesNeedImage condition: %w", err)
	}

	return nil
}

// environmentEnvSpecSourceNames indexes a WorkspaceEnvironment by the
// ConfigMap that spec.envSpec selects.
func environmentEnvSpecSourceNames(object client.Object) []string {
	environment, ok := object.(*workspacesv1alpha1.WorkspaceEnvironment)
	if !ok || environment.Spec.EnvSpec == nil {
		return nil
	}

	return []string{environment.Spec.EnvSpec.ConfigMapRef.Name}
}

// readApplyActivation reads the activation of the build that pod ran from the
// report.ApplyResultRecord that ends the log of its apply container.
func (r *WorkspaceEnvironmentReconciler) readApplyActivation(ctx context.Context, pod *corev1.Pod) (builder.Activation, error) {
	if r.PodLogs == nil {
		return builder.Activation{}, errors.New("the controller reads no Pod logs")
	}

	log, err := r.PodLogs.OpenContainerLog(ctx, pod.Namespace, pod.Name, rcplatform.BuildApplyContainerName)
	if err != nil {
		return builder.Activation{}, err
	}

	defer func() { _ = log.Close() }()

	result, err := report.ReadApplyResultRecord(log)
	if err != nil {
		return builder.Activation{}, err
	}

	return result.Activation, nil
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

// transient reports whether the failure looks like one that a later attempt
// can pass, such as a broken download, rather than one of the EnvSpec.
func (result environmentBuildResult) transient() bool {
	text := strings.ToLower(strings.Join([]string{result.failedStepMessage(), result.errorMessage(), result.unreadable}, "\n"))

	return lo.SomeBy(transientBuildFailures, func(pattern string) bool { return strings.Contains(text, pattern) })
}

// environmentBuildRetryDelay is how long after attempt failed the next
// attempt starts.
func environmentBuildRetryDelay(attempt int32) time.Duration {
	return environmentBuildRetryBackoff << (2 * (max(attempt, 1) - 1))
}

// retryTransientEnvironmentBuild reports the failure of pod, whose message
// looks transient, and retries the build once its backoff passed, a bounded
// number of times. It returns how long until the retry.
func (r *WorkspaceEnvironmentReconciler) retryTransientEnvironmentBuild(
	ctx context.Context,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	pod *corev1.Pod,
	build *workspacesv1alpha1.EnvironmentBuildStatus,
	message string,
) (time.Duration, error) {
	key := client.ObjectKeyFromObject(environment)

	attempt := environmentBuildPodAttempt(pod)
	if attempt >= maxEnvironmentBuildAttempts {
		return 0, r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonBuildFailed, fmt.Sprintf(
			"%s; it looked transient but failed after %d attempts; rcctl env build %s --retry builds it again", message, attempt, environment.Name))
	}

	wait := environmentBuildRetryDelay(attempt) - time.Since(environmentBuildPodFinishedAt(pod))
	if wait > 0 {
		return wait, r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonBuildFailed, fmt.Sprintf(
			"%s; this looks transient, so the build is retried automatically in %s (attempt %d of %d)",
			message, wait.Round(time.Second), attempt+1, maxEnvironmentBuildAttempts))
	}

	retry := &workspacesv1alpha1.EnvironmentBuildStatus{
		Phase: workspacesv1alpha1.EnvironmentBuildPhasePending, BuildKey: build.BuildKey, EnvSpecDigest: build.EnvSpecDigest,
		Request: build.Request, Attempt: attempt + 1,
	}

	err := r.setEnvironmentBuildStatus(ctx, key, retry, metav1.ConditionFalse, reasonBuilding, fmt.Sprintf(
		"%s; this looks transient, so the build is retried automatically (attempt %d of %d)", message, attempt+1, maxEnvironmentBuildAttempts))
	if err != nil {
		return 0, err
	}

	return 0, r.deleteEnvironmentBuild(ctx, environment, pod)
}

// nextEnvironmentBuildAttempt returns the attempt a new build of digest is:
// the one status.build announced for a retry of the same EnvSpec and
// request, or 1.
func nextEnvironmentBuildAttempt(environment *workspacesv1alpha1.WorkspaceEnvironment, digest string) int32 {
	build := environment.Status.Build
	if build != nil && build.EnvSpecDigest == digest && build.Request == environment.Spec.BuildRequest && build.Attempt > 0 {
		return build.Attempt
	}

	return 1
}

// environmentBuildPodRequest returns the spec.buildRequest pod answers.
func environmentBuildPodRequest(pod *corev1.Pod) int64 {
	request, _ := strconv.ParseInt(pod.Annotations[environmentBuildRequestAnnotation], 10, 64)

	return request
}

// environmentBuildPodCaptures reports whether pod was started with capture
// enabled, reading the annotation recorded at creation (or checking for the
// publish init container on Pods created before the annotation existed).
func environmentBuildPodCaptures(pod *corev1.Pod) bool {
	if value, ok := pod.Annotations[environmentBuildCaptureAnnotation]; ok {
		return value == "true"
	}

	return lo.ContainsBy(pod.Spec.InitContainers, func(container corev1.Container) bool {
		return container.Name == rcplatform.BuildPublishContainerName
	})
}

// environmentBuildPodAttempt returns which attempt pod is, from 1.
func environmentBuildPodAttempt(pod *corev1.Pod) int32 {
	attempt, err := strconv.ParseInt(pod.Annotations[environmentBuildAttemptAnnotation], 10, 32)
	if err != nil || attempt < 1 {
		return 1
	}

	return int32(attempt)
}

// environmentBuildPodFinishedAt returns when the last container of pod
// that terminated finished, or when pod was created without one.
func environmentBuildPodFinishedAt(pod *corev1.Pod) time.Time {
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

// reportFailedEnvironmentBuild reports why the build in pod failed, and
// retries a failure that looks transient.
func (r *WorkspaceEnvironmentReconciler) reportFailedEnvironmentBuild(
	ctx context.Context,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	pod *corev1.Pod,
	build *workspacesv1alpha1.EnvironmentBuildStatus,
) (time.Duration, error) {
	key := client.ObjectKeyFromObject(environment)

	result, err := decodeEnvironmentBuildResult(pod)
	if err != nil {
		logf.FromContext(ctx).Error(err, "Could not read the build Pod's result", "pod", pod.Name)
	}

	result.applyStatus(build)
	build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseFailed
	message := "The build Pod failed"
	reason := reasonBuildFailed

	switch {
	case result.apply != nil && result.apply.FailureReason == report.ApplyFailureReasonEmptyPrefix:
		reason = reasonEmptyPrefix
		message = "The build succeeded but " + result.apply.Error + "; a Prefix environment keeps everything under its directory, see RC_ENV_PREFIX"
	case result.failedStepMessage() != "":
		message = result.failedStepMessage()
	case build.FailedStep != "":
		message = fmt.Sprintf("Step %s failed; see the logs of Pod %s", build.FailedStep, pod.Name)
	case result.errorMessage() != "":
		message += ": " + result.errorMessage()
	}

	if reason == reasonBuildFailed && result.transient() {
		return r.retryTransientEnvironmentBuild(ctx, environment, pod, build, message)
	}

	return 0, r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reason, message)
}
