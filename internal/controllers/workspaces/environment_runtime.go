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
	"fmt"
	"maps"
	"path"
	"slices"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/internal/managerconfig"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

func (r *WorkspaceExecReconciler) resolveEnvironmentProcessTarget(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec) (*resolvedProcessTarget, string, string, error) {
	environment := new(workspacesv1alpha1.WorkspaceEnvironment)

	key := types.NamespacedName{Name: process.Spec.TargetRef.Name, Namespace: process.Namespace}

	err := r.Get(ctx, key, environment)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, "TargetNotFound", "Target WorkspaceEnvironment does not exist", nil
		}

		return nil, "", "", fmt.Errorf("get target WorkspaceEnvironment: %w", err)
	}

	if !conditions.ReadyAtGeneration(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady, environment.Generation, environment.Status.ObservedGeneration) || environment.Status.CurrentVolumeClaimName == "" {
		return nil, reasonTargetNotReady, "Target WorkspaceEnvironment current revision is not ready", nil
	}

	_, platformErr := rcplatform.Resolve(rcplatform.Target{OS: environment.Spec.OS, Placement: rcplatform.Placement{
		NodeSelector: environment.Spec.NodeSelector, Tolerations: environment.Spec.Tolerations,
	}})
	if platformErr != nil {
		reason, message := runtimePlatformCondition(platformErr)
		return nil, reason, message, nil
	}

	draftName, draft, err := volumeclaim.Resolve(ctx, r.Client, environment, volumeclaim.EnvironmentDraft, environment.Status.CurrentRevision+1, environment.Status.DraftVolumeClaimName)
	if volumeclaim.IsConflict(err) {
		return nil, "VolumeClaimConflict", err.Error(), nil
	}

	if err != nil {
		return nil, "", "", fmt.Errorf("get WorkspaceEnvironment draft PersistentVolumeClaim: %w", err)
	}

	cfg := environmentConfig(r.Config, managerconfig.RuntimeConfig{RCKubeImage: r.RCKubeImage}, environment)
	if draft == nil {
		source := environment.Status.CurrentVolumeClaimName
		mode, sourceErr := cloneSourceMode(ctx, r.kube().LiveReader(), environment, source)
		if rej, ok := asPlanRejection(sourceErr); ok {
			if rej.Retryable {
				return nil, reasonTargetNotReady, rej.Message, nil
			}

			return nil, rej.Reason, rej.Message, nil
		}
		if sourceErr != nil {
			return nil, "", "", sourceErr
		}

		draft = newEnvironmentClaim(environment, draftName, source, mode.ToValue(), cfg.StorageClass().ToValue())

		err := controllerutil.SetControllerReference(environment, draft, r.Scheme)
		if err != nil {
			return nil, "", "", fmt.Errorf("set WorkspaceEnvironment owner on draft PersistentVolumeClaim: %w", err)
		}

		err = r.Create(ctx, draft)
		if err != nil {
			return nil, "", "", fmt.Errorf("create WorkspaceEnvironment draft PersistentVolumeClaim: %w", err)
		}

		err = r.setEnvironmentDraftStatus(ctx, key, draft.Name, "", metav1.ConditionFalse, "Provisioning", "Environment draft volume is provisioning")
		if err != nil {
			return nil, "", "", err
		}

		return nil, reasonTargetNotReady, "Target WorkspaceEnvironment draft is provisioning", nil
	}

	if !environmentClaimMatches(draft, environment.Spec.Storage, environment.Status.CurrentVolumeClaimName) {
		return nil, "DraftVolumeMismatch", "Environment draft volume does not clone current", nil
	}

	if draft.Status.Phase != corev1.ClaimBound {
		failureReason, failureMessage, failureErr := persistentVolumeClaimFailure(ctx, r.Client, draft)
		if failureErr != nil {
			return nil, "", "", failureErr
		} else if failureReason != "" {
			return nil, failureReason, failureMessage, nil
		}

		return nil, reasonTargetNotReady, "Target WorkspaceEnvironment draft is provisioning", nil
	}

	err = ensureWorkspaceAccess(ctx, r.Client, environment.Namespace)
	if err != nil {
		return nil, "", "", err
	}

	editor, reason, message, err := r.ensureEnvironmentEditor(ctx, environment, draft, cfg)
	if err != nil || reason != "" {
		return nil, reason, message, err
	}
	// An editor Pod created before rc-kube was injected runs the rc-kube of
	// its image, so the process target comes from the Pod itself.
	platform, platformErr := rcplatform.FromPod(editor)
	if platformErr != nil {
		reason, message := runtimePlatformCondition(platformErr)
		return nil, reason, message, nil
	}

	environmentVariables, err := r.resolveProcessOnlyEnvironment(ctx, process)
	if err != nil {
		return nil, "", "", err
	}

	agentProfile, credentialFiles, err := r.resolveEnvironmentProcessCredentials(ctx, environment, process)
	if err != nil {
		return nil, "", "", err
	}

	credentialProjection, err := r.resolveCredentialProjections(ctx, process.Namespace, process.Spec.CredentialRefs)
	if err != nil {
		return nil, "", "", err
	}

	return &resolvedProcessTarget{
		platform: platform, runtime: platform.ProcessTarget(environment.Namespace, editor.Name, runtimeContainerName),
		podUID: string(editor.UID), workingDir: process.Spec.WorkingDirectory, defaultDirectory: rcplatform.HomeDirectory, environment: environmentVariables,
		agentProfile: agentProfile, credentials: credentialFiles, mounts: credentialProjection.mounts, credentialEnvironment: credentialProjection.environment,
		sshConfigFragments: credentialProjection.sshConfigFragments,
	}, "", "", nil
}

func (r *WorkspaceExecReconciler) ensureEnvironmentEditor(ctx context.Context, environment *workspacesv1alpha1.WorkspaceEnvironment, draft *corev1.PersistentVolumeClaim, cfg managerconfig.ResolvedEnvironmentConfig) (*corev1.Pod, string, string, error) {
	editorName := environment.Name + "-editor"
	editor := new(corev1.Pod)
	key := types.NamespacedName{Name: editorName, Namespace: environment.Namespace}

	err := r.Get(ctx, key, editor)
	if apierrors.IsNotFound(err) {
		editor, err = newEditorPod(environment, draft.Name, cfg.EditorImage().ToValue(), rcKubeImageOrDefault(cfg.RCKubeImage().ToValue()))
		if err != nil {
			return nil, "", "", fmt.Errorf("build WorkspaceEnvironment editor Pod: %w", err)
		}

		err := controllerutil.SetControllerReference(environment, editor, r.Scheme)
		if err != nil {
			return nil, "", "", fmt.Errorf("set WorkspaceEnvironment owner on editor Pod: %w", err)
		}

		err = r.Create(ctx, editor)
		if err != nil {
			return nil, "", "", fmt.Errorf("create WorkspaceEnvironment editor Pod: %w", err)
		}

		environmentKey := types.NamespacedName{Name: environment.Name, Namespace: environment.Namespace}

		err = r.setEnvironmentDraftStatus(ctx, environmentKey, draft.Name, editor.Name, metav1.ConditionFalse, "Starting", "Environment editor Pod is starting")
		if err != nil {
			return nil, "", "", err
		}

		return nil, reasonTargetNotReady, "Target WorkspaceEnvironment editor is starting", nil
	}

	if err != nil {
		return nil, "", "", fmt.Errorf("get WorkspaceEnvironment editor Pod: %w", err)
	}

	if !conditions.IsPodReady(editor) {
		return nil, reasonTargetNotReady, "Target WorkspaceEnvironment editor is starting", nil
	}

	environmentKey := types.NamespacedName{Name: environment.Name, Namespace: environment.Namespace}

	err = r.setEnvironmentDraftStatus(ctx, environmentKey, draft.Name, editor.Name, metav1.ConditionTrue, "DraftReady", "Environment draft editor is ready")
	if err != nil {
		return nil, "", "", err
	}

	return editor, "", "", nil
}

func newEditorPod(environment *workspacesv1alpha1.WorkspaceEnvironment, draftClaimName, image, rcKubeImage string) (*corev1.Pod, error) {
	platform, err := rcplatform.Resolve(rcplatform.Target{OS: environment.Spec.OS, Placement: rcplatform.Placement{
		NodeSelector: environment.Spec.NodeSelector, Tolerations: environment.Spec.Tolerations,
	}})
	if err != nil {
		return nil, err
	}

	topology, err := environmentEditorTopologyHash(environment)
	if err != nil {
		return nil, err
	}

	intent := rcplatform.EditorPodIntent{
		Metadata: metav1.ObjectMeta{
			Name:      environment.Name + "-editor",
			Namespace: environment.Namespace,
			Labels:    map[string]string{environmentManagedByLabel: environment.Name},
			Annotations: map[string]string{
				environmentEditorTopologyAnnotation: topology,
			},
		},
		Image:           image,
		HomeClaim:       draftClaimName,
		ServiceAccount:  defaultWorkspaceServiceAccount,
		TranscriptScope: "environment/" + string(environment.UID) + "/" + draftClaimName,
		RCKubeImage:     rcKubeImage,
		Resources:       environment.Spec.Resources,
		ResizePolicy:    environment.Spec.ResizePolicy,
	}
	// A Prefix environment is edited where its build and Workspaces mount
	// it, so what an edit session installs keeps its paths. The home is
	// scratch space, so tool managers install into the prefix too.
	if environment.Spec.Scope == workspacesv1alpha1.EnvironmentScopePrefix {
		prefixPath := path.Join(envspec.DefaultOverlayMountRoot, environment.Name)
		intent.PrefixPath = prefixPath

		toolEnv := builder.ToolDataDirEnv(platform.MountPath(path.Join(prefixPath, builder.ToolDataDirName)))

		for _, name := range slices.Sorted(maps.Keys(toolEnv)) {
			intent.Env = append(intent.Env, corev1.EnvVar{
				Name:  name,
				Value: toolEnv[name],
			})
		}
	}

	return platform.EnvironmentEditorPod(intent)
}

func (r *WorkspaceExecReconciler) setEnvironmentDraftStatus(ctx context.Context, key types.NamespacedName, draftName string, editorName string, status metav1.ConditionStatus, reason string, message string) error {
	current := new(workspacesv1alpha1.WorkspaceEnvironment)

	err := r.Get(ctx, key, current)
	if err != nil {
		return fmt.Errorf("re-fetch WorkspaceEnvironment before draft status update: %w", err)
	}

	current.Status.DraftVolumeClaimName = draftName
	current.Status.EditorPodName = editorName
	meta.SetStatusCondition(&current.Status.Conditions, metav1.Condition{
		Type: workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady, Status: status,
		ObservedGeneration: current.Generation, Reason: reason, Message: message,
	})

	err = r.Status().Update(ctx, current)
	if err != nil {
		return fmt.Errorf("update WorkspaceEnvironment draft status: %w", err)
	}

	return nil
}

func (r *WorkspaceExecReconciler) resolveProcessOnlyEnvironment(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec) (map[string]string, error) {
	values := make(map[string]string, len(process.Spec.Env))
	if process.Spec.EnvSecretRef == nil {
		return values, nil
	}

	secret := new(corev1.Secret)

	key := types.NamespacedName{Name: process.Spec.EnvSecretRef.Name, Namespace: process.Namespace}

	err := r.Get(ctx, key, secret)
	if err != nil {
		return nil, fmt.Errorf("get process environment Secret: %w", err)
	}

	for _, variable := range process.Spec.Env {
		secretKey := variable.Key
		if secretKey == "" {
			secretKey = variable.Name
		}

		value, ok := secret.Data[secretKey]
		if !ok {
			return nil, fmt.Errorf("process environment Secret %s has no key %s", secret.Name, secretKey)
		}

		values[variable.Name] = string(value)
	}

	return values, nil
}

func (r *WorkspaceExecReconciler) resolveEnvironmentProcessCredentials(ctx context.Context, environment *workspacesv1alpha1.WorkspaceEnvironment, process *workspacesv1alpha1.WorkspaceExec) (*rcplatform.AgentProfile, map[string][]byte, error) {
	files := make(map[string][]byte)

	var agentProfile *rcplatform.AgentProfile

	if process.Spec.AgentType != "" {
		credentialName := defaultCredentialName
		if process.Spec.AgentCredentialRef != nil {
			credentialName = process.Spec.AgentCredentialRef.Name
		}

		agentProfile = &rcplatform.AgentProfile{Type: process.Spec.AgentType, Credential: credentialName}
	}

	if process.Spec.AgentCredentialRef != nil {
		workspace := &workspacesv1alpha1.Workspace{
			Name: environment.Name, Namespace: environment.Namespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS: environment.Spec.OS, AgentCredentialRefs: []workspacesv1alpha1.LocalReference{*process.Spec.AgentCredentialRef},
				CredentialRefs: append([]workspacesv1alpha1.LocalReference(nil), process.Spec.CredentialRefs...),
			},
		}
		_, files, err := r.resolveProcessCredentials(ctx, workspace, process)

		return agentProfile, files, err
	}

	for _, reference := range process.Spec.CredentialRefs {
		credentialFiles, err := r.resolveGenericCredential(ctx, environment.Namespace, reference.Name)
		if err != nil {
			return nil, nil, err
		}

		for name, data := range credentialFiles {
			files[path.Join("credentials", reference.Name, name)] = data
		}
	}

	return agentProfile, files, nil
}
