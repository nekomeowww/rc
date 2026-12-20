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
	"strconv"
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
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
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
	// maxEnvironmentBuildAttempts bounds the attempts at a build whose
	// failures look transient.
	//
	// NOTICE: three attempts, 30 seconds then 2 minutes apart, ride out the
	// broken downloads and connection resets seen from a build Pod's egress,
	// which mostly clear within a minute, without hiding a failure that
	// stays for long; rcctl env build --retry starts over.
	maxEnvironmentBuildAttempts int32 = 3
	// environmentEnvSpecSourceIndex indexes WorkspaceEnvironments by the
	// ConfigMap that spec.envSpec selects.
	environmentEnvSpecSourceIndex = "workspaces.rc.ayaka.io/envspec-configmap"
)

const (
	reasonEnvSpecNotFound      = workspacesv1alpha1.EnvironmentReasonEnvSpecNotFound
	reasonInvalidEnvSpec       = workspacesv1alpha1.EnvironmentReasonInvalidEnvSpec
	reasonOverlayOutsidePrefix = workspacesv1alpha1.EnvironmentReasonOverlayOutsidePrefix
	reasonCapturingSystem      = workspacesv1alpha1.EnvironmentReasonCapturingSystem
	reasonCaptureFailed        = workspacesv1alpha1.EnvironmentReasonCaptureFailed
	reasonEmptyPrefix          = workspacesv1alpha1.EnvironmentReasonEmptyPrefix
	reasonBuilding             = workspacesv1alpha1.EnvironmentReasonBuilding
	reasonBuildFailed          = workspacesv1alpha1.EnvironmentReasonBuildFailed
	reasonBuildSucceeded       = workspacesv1alpha1.EnvironmentReasonBuildSucceeded
	reasonEnvSpecCurrent       = workspacesv1alpha1.EnvironmentReasonEnvSpecCurrent
)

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

	content := workspaceobj.EnvironmentRevisionContent{EnvSpec: []byte(data)}

	digest := content.Digest()
	if current := workspaceobj.FindEnvironmentRevision(environment.Status, environment.Status.CurrentRevision); current != nil && current.EnvSpecDigest == digest {
		return 0, r.setEnvironmentBuildStatus(ctx, key, nil, metav1.ConditionTrue, reasonEnvSpecCurrent, "The current revision has this EnvSpec")
	}

	spec, err := envspec.ParseYAML(content.EnvSpec)
	if err != nil {
		build := &workspacesv1alpha1.EnvironmentBuildStatus{Phase: workspacesv1alpha1.EnvironmentBuildPhaseFailed, BuildKey: digest, EnvSpecDigest: digest, Request: environment.Spec.BuildRequest}
		return 0, r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonInvalidEnvSpec, err.Error())
	}

	content.Spec = spec
	if reason, message := workspaceobj.CheckEnvSpec(environment, spec); reason != "" {
		build := &workspacesv1alpha1.EnvironmentBuildStatus{Phase: workspacesv1alpha1.EnvironmentBuildPhaseFailed, BuildKey: digest, EnvSpecDigest: digest, Request: environment.Spec.BuildRequest}
		return 0, r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reason, "The EnvSpec cannot be built: "+message)
	}

	if environment.Spec.Scope == workspacesv1alpha1.EnvironmentScopePrefix {
		spec, err = workspaceobj.PlacePrefixEnvSpec(environment.Name, spec)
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
	podKey := types.NamespacedName{Name: workspaceobj.EnvironmentBuildName(environment.Name), Namespace: environment.Namespace}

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
		return 0, r.startEnvironmentBuild(ctx, environment, spec, digest, workspaceobj.NextEnvironmentBuildAttempt(environment, digest))
	}

	build := environment.Status.Build.DeepCopy()
	if build == nil || build.PodName != pod.Name {
		build = &workspacesv1alpha1.EnvironmentBuildStatus{PodName: pod.Name, BuildKey: digest, EnvSpecDigest: digest}
	}

	build.Request, build.Attempt = workspaceobj.EnvironmentBuildPodRequest(pod), workspaceobj.EnvironmentBuildPodAttempt(pod)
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

	return 0, r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonBuilding, workspaceobj.BuildingMessage(environment, pod.Name))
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

	cfg := r.environmentConfig(ctx, environment)
	claim = workspaceobj.NewEnvironmentClaim(environment, claimName, "", cfg.VolumeMode().ToValue(), cfg.StorageClass().ToValue())

	claim.Annotations = map[string]string{environmentBuildDigestAnnotation: digest}

	err = controllerutil.SetControllerReference(environment, claim, r.Scheme)
	if err != nil {
		return fmt.Errorf("set WorkspaceEnvironment owner on build PersistentVolumeClaim: %w", err)
	}

	err = r.Create(ctx, claim)
	if err != nil {
		return fmt.Errorf("create build PersistentVolumeClaim: %w", err)
	}

	apply, build := workspaceobj.NewEnvironmentBuildConfigs(environment, spec, runtime)

	pod, err := r.createEnvironmentBuildPod(ctx, environment, runtime, apply, build, claimName, map[string]string{
		environmentBuildDigestAnnotation:               digest,
		environmentBuildClaimAnnotation:                claimName,
		workspaceobj.EnvironmentBuildRequestAnnotation: strconv.FormatInt(environment.Spec.BuildRequest, 10),
		workspaceobj.EnvironmentBuildAttemptAnnotation: strconv.FormatInt(int64(attempt), 10),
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

	return r.setEnvironmentBuildStatus(ctx, client.ObjectKeyFromObject(environment), status, metav1.ConditionFalse, reasonBuilding, workspaceobj.BuildingMessage(environment, pod.Name))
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
	name := workspaceobj.EnvironmentBuildName(environment.Name)

	configs := map[string]any{rcplatform.BuildApplyConfigKey: apply}
	if build != nil {
		configs[rcplatform.BuildCaptureConfigKey] = build
	}

	configMap := &corev1.ConfigMap{Name: name, Namespace: environment.Namespace}

	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, configMap, func() error {
		configMap.Labels = map[string]string{workspaceobj.EnvironmentManagedByLabel: environment.Name}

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

	podAnnotations[workspaceobj.EnvironmentBuildCaptureAnnotation] = strconv.FormatBool(build != nil)

	cfg := r.environmentConfig(ctx, environment)
	intent := rcplatform.BuildPodIntent{
		Metadata: metav1.ObjectMeta{
			Name:        name,
			Namespace:   environment.Namespace,
			Labels:      map[string]string{workspaceobj.EnvironmentManagedByLabel: environment.Name},
			Annotations: podAnnotations,
		},
		Image:         cfg.RunnerImage().ToValue(),
		RCKubeImage:   cfg.RCKubeImage().ToValue(),
		EnvToolsImage: cfg.EnvToolsImage().ToValue(),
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
	content workspaceobj.EnvironmentRevisionContent,
) (string, error) {
	key := client.ObjectKeyFromObject(environment)
	request := strconv.FormatInt(environment.Spec.Commit, 10)
	digest := content.Digest()
	pod := new(corev1.Pod)

	err := r.Get(ctx, types.NamespacedName{Name: workspaceobj.EnvironmentBuildName(environment.Name), Namespace: environment.Namespace}, pod)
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

		apply, build := workspaceobj.NewEnvironmentBuildConfigs(environment, content.Spec, runtime)
		// The draft already holds everything but the system part.
		apply.EnvSpec = &envspec.EnvSpec{
			SchemaVersion: content.Spec.SchemaVersion,
			Platform:      content.Spec.Platform,
			Base:          content.Spec.Base,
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
		result, err := workspaceobj.DecodeEnvironmentBuildResult(pod)
		if err == nil && (result.Capture == nil || result.Capture.ResolvedEnv == nil || result.Capture.ResolvedEnv.Image == "") {
			err = fmt.Errorf("the %s container reported no image", rcplatform.BuildPublishContainerName)
		}

		if err != nil {
			return "", r.setEnvironmentDraftCondition(ctx, key, reasonCaptureFailed, "The capture of the system part failed: "+err.Error())
		}

		result.ApplyStatus(build)

		build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseSucceeded

		err = r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionTrue, reasonBuildSucceeded, "Captured the system part of commit "+request)
		if err != nil {
			return "", err
		}

		return result.Capture.ResolvedEnv.Image, nil
	case corev1.PodFailed:
		result, _ := workspaceobj.DecodeEnvironmentBuildResult(pod)
		result.ApplyStatus(build)
		build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseFailed

		message := "The capture of the system part failed in Pod " + pod.Name
		if detail := cmp.Or(result.FailedStepMessage(), result.ErrorMessage()); detail != "" {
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

// promoteEnvironmentBuild records what a succeeded build Pod built as the
// next revision.
func (r *WorkspaceEnvironmentReconciler) promoteEnvironmentBuild(
	ctx context.Context,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	pod *corev1.Pod,
	content workspaceobj.EnvironmentRevisionContent,
	build *workspacesv1alpha1.EnvironmentBuildStatus,
) error {
	key := client.ObjectKeyFromObject(environment)

	result, err := workspaceobj.DecodeEnvironmentBuildResult(pod)
	if err == nil && result.Apply == nil {
		err = fmt.Errorf("the %s container wrote no result", rcplatform.BuildApplyContainerName)
	}

	if err == nil && workspaceobj.EnvironmentBuildPodCaptures(pod) && (result.Capture == nil || result.Capture.ResolvedEnv == nil || result.Capture.ResolvedEnv.Image == "") {
		err = fmt.Errorf("the %s container reported no image", rcplatform.BuildPublishContainerName)
	}

	if err != nil {
		build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseFailed
		return r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonBuildFailed, err.Error())
	}

	if result.ActivationInLog {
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

		result.Apply.Activation = activation
	}

	result.ApplyStatus(build)
	build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseSucceeded
	content.Activation = workspaceobj.NewEnvironmentActivation(result.Apply.Activation)

	current := new(workspacesv1alpha1.WorkspaceEnvironment)

	err = r.Get(ctx, key, current)
	if err != nil {
		return fmt.Errorf("re-fetch WorkspaceEnvironment before build promotion: %w", err)
	}

	workspaceobj.EnsureCurrentEnvironmentRevision(current)
	revision := current.Status.CurrentRevision + 1

	entry, err := r.createEnvironmentRevision(ctx, current, revision, pod.Annotations[environmentBuildClaimAnnotation], content)
	if err != nil {
		return err
	}

	if result.Capture != nil && result.Capture.ResolvedEnv != nil {
		entry.Image = result.Capture.ResolvedEnv.Image
	}

	current.Status.ObservedGeneration = current.Generation
	current.Status.CurrentRevision = revision
	current.Status.CurrentImage = cmp.Or(entry.Image, r.environmentConfig(ctx, current).RunnerImage().ToValue())
	current.Status.CurrentVolumeClaimName = entry.VolumeClaimName
	workspaceobj.RecordEnvironmentRevision(&current.Status, entry)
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
	configMap := &corev1.ConfigMap{Name: workspaceobj.EnvironmentBuildName(environment.Name), Namespace: environment.Namespace}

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

// applySystemImageCondition reports SystemChangesNeedImage: True when
// the current revision's EnvSpec changes the system of a Linux Home
// environment and the revision has no captured image that carries those
// changes, which Workspaces then refuse.
func (r *WorkspaceEnvironmentReconciler) applySystemImageCondition(ctx context.Context, environment *workspacesv1alpha1.WorkspaceEnvironment) error {
	entry := workspaceobj.FindEnvironmentRevision(environment.Status, environment.Status.CurrentRevision)

	content, err := r.fetchEnvironmentRevisionContent(ctx, environment.Namespace, entry)
	if err != nil {
		return err
	}

	var spec *envspec.EnvSpec
	if len(content.EnvSpec) > 0 {
		spec, err = envspec.ParseYAML(content.EnvSpec)
		if err != nil {
			return err
		}
	}

	condition := metav1.Condition{
		Type:               workspacesv1alpha1.WorkspaceEnvironmentConditionSystemChangesNeedImage,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: environment.Generation,
		Reason:             "NoUncapturedSystemChanges",
		Message:            "Workspaces can use the current revision: it changes no system files that an image would have to carry",
	}
	linux := environment.Spec.OS == "" || environment.Spec.OS == corev1.Linux

	home := environment.Spec.Scope != workspacesv1alpha1.EnvironmentScopePrefix
	if linux && home && workspaceobj.ChangesSystem(spec) && entry.Image == "" {
		condition.Status = metav1.ConditionTrue
		condition.Reason = "SystemNotCaptured"
		condition.Message = "The current revision changes the system (system packages or layers) but has no captured image, and Workspaces cannot use system changes without one, so they refuse this revision; " +
			"set spec.distribution.image so the next commit or build captures the system part into an image, or remove the system part from the EnvSpec"
	}

	meta.SetStatusCondition(&environment.Status.Conditions, condition)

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

	attempt := workspaceobj.EnvironmentBuildPodAttempt(pod)
	if attempt >= maxEnvironmentBuildAttempts {
		return 0, r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonBuildFailed, fmt.Sprintf(
			"%s; it looked transient but failed after %d attempts; rcctl env build %s --retry builds it again", message, attempt, environment.Name))
	}

	wait := workspaceobj.EnvironmentBuildRetryDelay(attempt) - time.Since(workspaceobj.EnvironmentBuildPodFinishedAt(pod))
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

// reportFailedEnvironmentBuild reports why the build in pod failed, and
// retries a failure that looks transient.
func (r *WorkspaceEnvironmentReconciler) reportFailedEnvironmentBuild(
	ctx context.Context,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	pod *corev1.Pod,
	build *workspacesv1alpha1.EnvironmentBuildStatus,
) (time.Duration, error) {
	key := client.ObjectKeyFromObject(environment)

	result, err := workspaceobj.DecodeEnvironmentBuildResult(pod)
	if err != nil {
		logf.FromContext(ctx).Error(err, "Could not read the build Pod's result", "pod", pod.Name)
	}

	result.ApplyStatus(build)
	build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseFailed
	message := "The build Pod failed"
	reason := reasonBuildFailed

	switch {
	case result.Apply != nil && result.Apply.FailureReason == report.ApplyFailureReasonEmptyPrefix:
		reason = reasonEmptyPrefix
		message = "The build succeeded but " + result.Apply.Error + "; a Prefix environment keeps everything under its directory, see RC_ENV_PREFIX"
	case result.FailedStepMessage() != "":
		message = result.FailedStepMessage()
	case build.FailedStep != "":
		message = fmt.Sprintf("Step %s failed; see the logs of Pod %s", build.FailedStep, pod.Name)
	case result.ErrorMessage() != "":
		message += ": " + result.ErrorMessage()
	}

	if reason == reasonBuildFailed && result.Transient() {
		return r.retryTransientEnvironmentBuild(ctx, environment, pod, build, message)
	}

	return 0, r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reason, message)
}
