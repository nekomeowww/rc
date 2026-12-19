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
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"strconv"

	"github.com/nekomeowww/rc/internal/managerconfig"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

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

func (r *WorkspaceEnvironmentReconciler) writeEnvironmentBuildConfigMap(
	ctx context.Context,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	apply builder.Config,
	build *builder.Config,
) error {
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
		return fmt.Errorf("write build ConfigMap: %w", err)
	}

	return nil
}
func (r *WorkspaceEnvironmentReconciler) createEnvironmentBuildPod(
	ctx context.Context,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	runtime rcplatform.Runtime,
	cfg managerconfig.ResolvedEnvironmentConfig,
	build *builder.Config,
	claimName string,
	annotations map[string]string,
) (*corev1.Pod, error) {
	name := workspaceobj.EnvironmentBuildName(environment.Name)

	podAnnotations := maps.Clone(annotations)
	if podAnnotations == nil {
		podAnnotations = make(map[string]string, 1)
	}

	podAnnotations[workspaceobj.EnvironmentBuildCaptureAnnotation] = strconv.FormatBool(build != nil)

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

func (r *WorkspaceEnvironmentReconciler) unpublishedBuildClaim(ctx context.Context, environment *workspacesv1alpha1.WorkspaceEnvironment, pod *corev1.Pod) (*corev1.PersistentVolumeClaim, error) {
	claimName := pod.Annotations[environmentBuildClaimAnnotation]
	if claimName == "" || lo.ContainsBy(environment.Status.Revisions, func(entry workspacesv1alpha1.EnvironmentRevision) bool { return entry.VolumeClaimName == claimName }) {
		return nil, nil
	}

	claim := new(corev1.PersistentVolumeClaim)

	err := r.apiReader().Get(ctx, types.NamespacedName{Name: claimName, Namespace: environment.Namespace}, claim)
	if err != nil {
		return nil, client.IgnoreNotFound(err)
	}

	if volumeclaim.CheckOwner(claim, environment) != nil {
		return nil, nil //nolint:nilerr // never delete a PVC not owned by this environment
	}

	return claim, nil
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

	err := r.apiReader().Get(ctx, key, current)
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
