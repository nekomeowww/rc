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

import (
	"errors"
	"fmt"
	"maps"
	"strconv"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/report"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/models/environmentpvcs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/environmentbuild"
	"github.com/nekomeowww/rc/internal/objects/workspaces/environmentrevision"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	reasonNoEnvSpec        = "NoEnvSpec"
	reasonBuildPodConflict = "BuildPodConflict"
)

// BuiltPhase owns Built: it replays spec.envSpec in the build Pod and promotes
// the result into a revision.
type BuiltPhase struct{}

// NewBuiltPhaseParams are the dependencies of BuiltPhase: it has none.
type NewBuiltPhaseParams struct{}

// NewBuiltPhase returns the constructor of BuiltPhase.
func NewBuiltPhase() func(params NewBuiltPhaseParams) (*BuiltPhase, error) {
	return func(params NewBuiltPhaseParams) (*BuiltPhase, error) {
		return &BuiltPhase{}, nil
	}
}

// Observe reports the latest build as status records it. The build Pod
// is observed by Act, which runs in every pass that is not blocked.
func (p *BuiltPhase) Observe(pass *environmentPass) (reconcilex.Observation, error) {
	if pass.Object().Spec.EnvSpec == nil {
		return pass.keep(condBuilt, noEnvSpec()), nil
	}

	return pass.keep(condBuilt, reconcilex.Unknown(workspacesv1alpha1.EnvironmentReasonBuilding, "No build of the EnvSpec has run yet")), nil
}

func noEnvSpec() reconcilex.Observation {
	return reconcilex.Healthy(reasonNoEnvSpec, "spec.envSpec is not set, so nothing is built")
}

// Act builds spec.envSpec into a revision when the current revision
// does not hold it: it starts the build Pod, follows it, retries a transient
// failure after a backoff, and promotes a finished build. The finished Pod
// stays, so its logs can be read, until the next build replaces it.
func (p *BuiltPhase) Act(pass *environmentPass) (reconcilex.Observation, error) {
	env := pass.Object()
	if pass.commitPending() {
		// The commit uses the build Pod to capture its system part, and the
		// next revision number.
		return reconcilex.Observation{}, nil
	}

	if env.Spec.EnvSpec == nil {
		return noEnvSpec(), nil
	}

	ref := env.Spec.EnvSpec.ConfigMapRef

	source, err := pass.Get[corev1.ConfigMap](pass.key(ref.Name))
	if err != nil {
		return reconcilex.Observation{}, err
	}

	var data string
	if source != nil {
		data = lo.CoalesceOrEmpty(source.Data[ref.Key], string(source.BinaryData[ref.Key]))
	}

	if data == "" {
		return reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonEnvSpecNotFound, "ConfigMap %s has no key %s", ref.Name, ref.Key), nil
	}

	digest := workspacesv1alpha1.ComputeEnvSpecDigest([]byte(data))
	if current := workspaceobj.FindEnvironmentRevision(env.Status, env.Status.CurrentRevision); current != nil && current.EnvSpecDigest == digest {
		return reconcilex.Healthy(workspacesv1alpha1.EnvironmentReasonEnvSpecCurrent, "The current revision has this EnvSpec"), nil
	}

	prepared, rejection := environmentbuild.PrepareSource(env, []byte(data))
	if rejection != nil {
		env.Status.Build = environmentbuild.NewStatus(workspacesv1alpha1.EnvironmentBuildPhaseFailed, "", digest, env.Spec.BuildRequest, 0)
		return reconcilex.Unhealthy(rejection.Reason, "%s", rejection.Message), nil
	}

	pod := pass.buildPod

	switch {
	case pod == nil:
		return startBuild(pass, prepared)
	case !metav1.IsControlledBy(pod, env):
		return reconcilex.Unhealthy(reasonBuildPodConflict, "Pod %s is not owned by WorkspaceEnvironment %s", pod.Name, env.Name), nil
	case !pod.DeletionTimestamp.IsZero():
		return reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonBuilding, "Waiting for the earlier build Pod %s to stop", pod.Name), nil
	case pod.Annotations[environmentbuild.DigestAnnotation] != digest:
		// The EnvSpec changed under a build; a pass after the Pod is gone
		// starts over.
		return reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonBuilding, "Stopping build Pod %s, which builds an earlier EnvSpec", pod.Name), deleteBuild(pass, pod)
	}

	build := env.Status.Build.DeepCopy()
	if build == nil || build.PodName != pod.Name {
		build = environmentbuild.NewStatus("", pod.Name, digest, 0, 0)
	}

	build.Request = workspaceobj.EnvironmentBuildPodRequest(pod)
	build.Attempt = workspaceobj.EnvironmentBuildPodAttempt(pod)

	finished := pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded
	if finished && build.Request < env.Spec.BuildRequest {
		// A retry of the same EnvSpec replaces the finished build. A
		// promoted build makes its digest current, so a Succeeded Pod here
		// left a result that could not be promoted, or finished after the
		// newer request; either way that request asks for a new build.
		env.Status.Build = environmentbuild.NewStatus(workspacesv1alpha1.EnvironmentBuildPhasePending, "", digest, env.Spec.BuildRequest, 1)

		return reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonBuilding, "Retrying the failed build of this EnvSpec for build request %d", env.Spec.BuildRequest), deleteBuild(pass, pod)
	}

	switch pod.Status.Phase {
	case corev1.PodSucceeded:
		return promoteBuild(pass, pod, prepared, build)
	case corev1.PodFailed:
		return failBuild(pass, pod, build)
	case corev1.PodRunning:
		build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseRunning
	default:
		build.Phase = workspacesv1alpha1.EnvironmentBuildPhasePending
	}

	env.Status.Build = build

	if waiting := environmentbuild.PodWaitingMessage(pod); waiting != "" {
		return reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonBuildPodWaiting, "Build Pod %s is waiting: %s", pod.Name, waiting), nil
	}

	return reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonBuilding, "%s", workspaceobj.BuildingMessage(env, pod.Name)), nil
}

// startBuild creates the PVC and the Pod of a build of prepared. A replay
// starts from blank storage, so the revision holds what the EnvSpec makes and
// nothing an earlier revision left behind.
func startBuild(pass *environmentPass, prepared environmentbuild.Source) (reconcilex.Observation, error) {
	env := pass.Object()
	attempt := workspaceobj.NextEnvironmentBuildAttempt(env, prepared.Digest)
	claimName := volumeclaim.Name(volumeclaim.EnvironmentBuild, env.Name, env.Status.CurrentRevision+1)

	existing, err := pass.Get[corev1.PersistentVolumeClaim](pass.key(claimName))
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if existing != nil {
		// What an interrupted build left must not leak into this one. The
		// claim of a recorded revision is never reused, as revisions only
		// take numbers above the current one.
		err = volumeclaim.CheckOwner(existing, env)

		switch {
		case volumeclaim.IsTerminating(err):
			return reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonBuilding, "Waiting for PVC %s, which an interrupted build left, to be deleted", claimName), nil
		case err != nil:
			return reconcilex.Unhealthy(workspacesv1alpha1.ReasonVolumeClaimConflict, "%s", err.Error()), nil
		}

		return reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonBuilding, "Deleting PVC %s, which an interrupted build left", claimName), pass.Delete(existing)
	}

	claim := environmentpvcs.New(env, environmentpvcs.Inputs{
		Name:             claimName,
		VolumeMode:       pass.cfg.VolumeMode().ToValue(),
		StorageClassName: pass.cfg.StorageClass().ToValue(),
		Annotations:      map[string]string{environmentbuild.DigestAnnotation: prepared.Digest},
	})

	err = pass.Create(claim)
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("create build PersistentVolumeClaim: %w", err)
	}

	applyCfg, buildCfg := workspaceobj.NewEnvironmentBuildConfigs(env, prepared.Spec, pass.platform)

	pod, err := createBuildPod(pass, applyCfg, buildCfg, claim, map[string]string{
		environmentbuild.DigestAnnotation:              prepared.Digest,
		environmentbuild.ClaimAnnotation:               claimName,
		workspaceobj.EnvironmentBuildRequestAnnotation: strconv.FormatInt(env.Spec.BuildRequest, 10),
		workspaceobj.EnvironmentBuildAttemptAnnotation: strconv.FormatInt(int64(attempt), 10),
	})
	if err != nil {
		return reconcilex.Observation{}, err
	}

	logf.FromContext(pass).Info("Created WorkspaceEnvironment build Pod", "name", pod.Name, "envSpecDigest", prepared.Digest, "capture", buildCfg != nil)

	env.Status.Build = environmentbuild.NewStatus(workspacesv1alpha1.EnvironmentBuildPhasePending, pod.Name, prepared.Digest, env.Spec.BuildRequest, attempt)

	return reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonBuilding, "%s", workspaceobj.BuildingMessage(env, pod.Name)), nil
}

// failBuild reports a failed build Pod, and replaces it with the next
// attempt once the backoff of a transient failure has passed.
func failBuild(pass *environmentPass, pod *corev1.Pod, build *workspacesv1alpha1.EnvironmentBuildStatus) (reconcilex.Observation, error) {
	env := pass.Object()

	failure := environmentbuild.PlanFailure(env, pod, build, pass.Now())
	if failure.DecodeErr != nil {
		logf.FromContext(pass).Error(failure.DecodeErr, "Could not read the build Pod's result", "pod", pod.Name)
	}

	env.Status.Build = failure.Build
	observation := reconcilex.Unhealthy(failure.Reason, "%s", failure.Message)

	if !failure.RetryNow {
		// NOTICE: the backoff of a transient build failure is a deadline;
		// nothing in the cluster changes when it ends.
		pass.RequeueAt(failure.RetryAt)

		return observation, nil
	}

	// NOTICE: once the failed Pod is gone, status.build is the only record
	// of the attempt number. A crash between deleting the Pod and the end of
	// the pass would start the retry as attempt 1 again, and the automatic
	// retries would no longer be bounded.
	err := pass.WriteAhead("announced build attempt")
	if err != nil {
		return observation, err
	}

	return observation, deleteBuild(pass, pod)
}

// promoteBuild records what a succeeded build Pod built as the next
// revision, and makes it current.
func promoteBuild(pass *environmentPass, pod *corev1.Pod, prepared environmentbuild.Source, build *workspacesv1alpha1.EnvironmentBuildStatus) (reconcilex.Observation, error) {
	env := pass.Object()

	result, failure := environmentbuild.DecodeResult(pod, environmentbuild.ModeBuild)
	if failure != "" {
		build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseFailed
		env.Status.Build = build

		return reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonBuildFailed, "%s", failure), nil
	}

	if result.ActivationInLog {
		activation, err := readApplyActivation(pass, pod)
		if err != nil {
			build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseFailed
			env.Status.Build = build

			return reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonBuildFailed,
					"Pod %s built the EnvSpec, but its activation, too large for a termination log, could not be read from the end of the %s container's log: %v",
					pod.Name, podspec.BuildApplyContainerName, err),
				fmt.Errorf("read the activation of build Pod %s: %w", pod.Name, err)
		}

		result.Apply.Activation = activation
	}

	result.ApplyStatus(build)
	build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseSucceeded

	content := prepared.Content
	content.Activation = workspaceobj.NewEnvironmentActivation(result.Apply.Activation)

	workspaceobj.EnsureCurrentEnvironmentRevision(env)
	revision := env.Status.CurrentRevision + 1

	entry, err := createRevision(pass, revision, pod.Annotations[environmentbuild.ClaimAnnotation], content)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	entry.Image = environmentbuild.CapturedImage(result)
	environmentrevision.Promote(env, entry, pass.cfg.RunnerImage().ToValue())
	env.Status.Build = build

	logf.FromContext(pass).Info("Recorded built WorkspaceEnvironment revision", "revision", revision, "envSpecDigest", entry.EnvSpecDigest, "image", entry.Image)

	err = deleteOwned[corev1.ConfigMap](pass, workspaceobj.EnvironmentBuildName(env.Name))
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("delete build ConfigMap: %w", err)
	}

	return reconcilex.Healthy(workspacesv1alpha1.EnvironmentReasonBuildSucceeded, "Revision %d was built from the EnvSpec", revision), nil
}

// createBuildPod writes the builder configuration of a build Pod and creates
// the Pod, which applies applyCfg to claim and, when buildCfg is set,
// captures the result into an image.
func createBuildPod(pass *environmentPass, applyCfg builder.Config, buildCfg *builder.Config, claim *corev1.PersistentVolumeClaim, annotations map[string]string) (*corev1.Pod, error) {
	rendered, err := environmentbuild.RenderPod(pass.Object(), pass.platform, environmentbuild.Images{
		Runner:   pass.cfg.RunnerImage().ToValue(),
		RCKube:   pass.cfg.RCKubeImage().ToValue(),
		EnvTools: pass.cfg.EnvToolsImage().ToValue(),
	}, applyCfg, buildCfg, claim, annotations)
	if err != nil {
		return nil, err
	}

	err = writeBuildConfigMap(pass, rendered.ConfigMap)
	if err != nil {
		return nil, err
	}

	err = pass.Create(rendered.Pod)
	if err != nil {
		return nil, fmt.Errorf("create WorkspaceEnvironment build Pod: %w", err)
	}

	return rendered.Pod, nil
}

// writeBuildConfigMap creates desired, or updates the data of the build
// ConfigMap an earlier build left.
func writeBuildConfigMap(pass *environmentPass, desired *corev1.ConfigMap) error {
	existing, err := pass.Get[corev1.ConfigMap](client.ObjectKeyFromObject(desired))
	if err != nil {
		return err
	}

	if existing == nil {
		return pass.Create(desired)
	}

	if !metav1.IsControlledBy(existing, pass.Object()) {
		return fmt.Errorf("build ConfigMap %s is not owned by WorkspaceEnvironment %s", existing.Name, pass.Object().Name)
	}

	if maps.Equal(existing.Data, desired.Data) {
		return nil
	}

	next := existing.DeepCopy()
	next.Data = desired.Data

	err = pass.Kube().Client().Patch(pass, next, client.MergeFromWithOptions(existing, client.MergeFromWithOptimisticLock{}))
	if err != nil {
		return fmt.Errorf("write build ConfigMap: %w", err)
	}

	return nil
}

// deleteBuild deletes a build Pod this Environment controls, and the PVC it
// wrote unless a revision records that PVC.
func deleteBuild(pass *environmentPass, pod *corev1.Pod) error {
	err := pass.Delete(pod)
	if err != nil {
		return fmt.Errorf("delete build Pod: %w", err)
	}

	claimName := pod.Annotations[environmentbuild.ClaimAnnotation]
	if claimName == "" || lo.ContainsBy(pass.Object().Status.Revisions, func(entry workspacesv1alpha1.EnvironmentRevision) bool { return entry.VolumeClaimName == claimName }) {
		return nil
	}

	return deleteOwned[corev1.PersistentVolumeClaim](pass, claimName)
}

// readApplyActivation reads the activation that the apply container of pod
// printed at the end of its log, being too large for its termination log.
func readApplyActivation(pass *environmentPass, pod *corev1.Pod) (builder.Activation, error) {
	if pass.podLogs == nil {
		return builder.Activation{}, errors.New("the controller reads no Pod logs")
	}

	logStream, err := pass.podLogs.OpenContainerLog(pass, pod.Namespace, pod.Name, podspec.BuildApplyContainerName)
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
