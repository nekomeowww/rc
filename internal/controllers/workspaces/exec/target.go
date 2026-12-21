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

package execctrl

import (
	"context"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// Target holds the resolved runtime Pod, environment, and credentials needed
// to start, inspect, or stop a WorkspaceExec.
type Target = workspaceobj.ResolvedProcessTarget

type runtimeLostError struct {
	reason  string
	message string
}

func (e *runtimeLostError) Error() string {
	return e.reason + ": " + e.message
}

func errRuntimeReplaced() error {
	return &runtimeLostError{reason: reasonRuntimeReplaced, message: messageRuntimeReplaced}
}

func errTargetNotReady(message string) error {
	return reconcilex.RetryableRejection(ReasonTargetNotReady, message, workspaceobj.DefaultDependencyRequeue)
}

type readyPod struct {
	workspace *workspacesv1alpha1.Workspace
	pod       *corev1.Pod
	platform  rcplatform.Runtime
}

// ResolveTarget resolves the target Pod, platform, environment variables, and
// projected credentials for starting process. It performs read-only queries and
// returns *reconcilex.ConditionError when the target is missing or not ready.
func ResolveTarget(session reconcilex.Session, process *workspacesv1alpha1.WorkspaceExec) (*Target, error) {
	var (
		resolved   readyPod
		workingDir = process.Spec.WorkingDirectory
		defaultDir rcplatform.DefaultDirectory
		err        error
	)

	switch process.Spec.TargetRef.Kind {
	case workspacesv1alpha1.WorkspaceExecTargetWorkspace:
		resolved, err = findReadyWorkspacePod(session, process)
		defaultDir = rcplatform.WorkspaceDirectory
	case workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment:
		resolved, err = findReadyEnvironmentPod(session, process)
		defaultDir = rcplatform.HomeDirectory
	default:
		return nil, reconcilex.RetryableRejection(reasonInvalidTarget, "process target kind is not supported", workspaceobj.DefaultDependencyRequeue)
	}

	if err != nil {
		return nil, err
	}

	if workingDir == "" && resolved.workspace != nil {
		workingDir = resolved.workspace.Spec.DefaultWorkingDirectory
	}

	envVars, err := resolveEnvironmentVars(session, resolved.workspace, process)
	if err != nil {
		return nil, err
	}

	creds, err := resolveCredentials(session, process.Namespace, process, resolved.workspace)
	if err != nil {
		return nil, err
	}

	return &Target{
		Workspace:             resolved.workspace,
		Platform:              resolved.platform,
		Runtime:               resolved.platform.ProcessTarget(process.Namespace, resolved.pod.Name, workspaceobj.RuntimeContainerName),
		PodUID:                string(resolved.pod.UID),
		WorkingDir:            workingDir,
		DefaultDirectory:      defaultDir,
		Environment:           envVars,
		AgentProfile:          creds.agentProfile,
		Credentials:           creds.files,
		Mounts:                creds.mounts,
		CredentialEnvironment: creds.environment,
		SSHConfigFragments:    creds.sshConfigFragments,
	}, nil
}

// BuildStartRequest renders the rc-kube StartRequest from process and target.
func BuildStartRequest(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec, target *Target) (processruntime.StartRequest, error) {
	intent := workspaceobj.NewProcessIntent(process, target)

	if target.AgentProfile != nil {
		log := logf.FromContext(ctx)
		if _, exists := intent.Environment["RC_AGENT_HOME"]; exists {
			log.Info("WorkspaceExec environment overrides automatic Agent home", "name", process.Name, "variable", "RC_AGENT_HOME")
		}

		if process.Spec.AgentType == string(configsv1alpha1.AgentTypeCodex) {
			if _, exists := intent.Environment["CODEX_HOME"]; exists {
				log.Info("WorkspaceExec environment overrides automatic Agent home", "name", process.Name, "variable", "CODEX_HOME")
			}
		}
	}

	if ctx.Err() != nil {
		return processruntime.StartRequest{}, fmt.Errorf("prepare start request: %w", ctx.Err())
	}

	return target.Platform.Process(intent), nil
}

func findOriginalRuntimePod(session reconcilex.Session, process *workspacesv1alpha1.WorkspaceExec) (*corev1.Pod, error) {
	if process.Status.RuntimePodName == "" || process.Status.RuntimePodUID == "" {
		return nil, errRuntimeReplaced()
	}

	pod, err := session.Kube().GetOne[*corev1.Pod](session, client.ObjectKey{Namespace: process.Namespace, Name: process.Status.RuntimePodName})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, errRuntimeReplaced()
		}

		return nil, fmt.Errorf("get original process runtime Pod: %w", err)
	}

	if string(pod.UID) != process.Status.RuntimePodUID {
		return nil, errRuntimeReplaced()
	}

	if conditions.IsPodTerminal(pod) {
		return nil, &runtimeLostError{reason: "RuntimeTerminated", message: workspaceobj.RuntimePodDiagnosis(pod)}
	}

	return pod, nil
}

func buildRuntimeTarget(process *workspacesv1alpha1.WorkspaceExec, pod *corev1.Pod) (*Target, error) {
	if pod == nil {
		return nil, errRuntimeReplaced()
	}

	platform, err := rcplatform.FromPod(pod)
	if err != nil {
		return nil, fmt.Errorf("resolve original process runtime platform: %w", err)
	}

	return &Target{
		Platform: platform,
		Runtime:  platform.ProcessTarget(process.Namespace, pod.Name, workspaceobj.RuntimeContainerName),
		PodUID:   string(pod.UID),
	}, nil
}

func findReadyWorkspacePod(session reconcilex.Session, process *workspacesv1alpha1.WorkspaceExec) (readyPod, error) {
	key := client.ObjectKey{Name: process.Spec.TargetRef.Name, Namespace: process.Namespace}

	workspace, err := session.Kube().RequireCached[*workspacesv1alpha1.Workspace](session, key, reasonTargetNotFound, "Target Workspace does not exist", workspaceobj.DefaultDependencyRequeue)
	if err != nil {
		return readyPod{}, err
	}

	if !meta.IsStatusConditionTrue(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady) || workspace.Status.RuntimePodName == "" {
		return readyPod{}, errTargetNotReady("Target Workspace is not ready")
	}

	podKey := client.ObjectKey{Name: workspace.Status.RuntimePodName, Namespace: workspace.Namespace}

	pod, err := session.Kube().RequireCached[*corev1.Pod](session, podKey, ReasonTargetNotReady, "Target Workspace runtime Pod does not exist", workspaceobj.DefaultDependencyRequeue)
	if err != nil {
		return readyPod{}, err
	}

	if conditions.IsPodTerminal(pod) || !pod.DeletionTimestamp.IsZero() {
		return readyPod{}, errTargetNotReady("Target Workspace runtime Pod has stopped")
	}

	platform, err := rcplatform.FromPod(pod)
	if err != nil {
		return readyPod{}, fmt.Errorf("resolve Workspace runtime platform: %w", err)
	}

	return readyPod{workspace: workspace, pod: pod, platform: platform}, nil
}

func findReadyEnvironmentPod(session reconcilex.Session, process *workspacesv1alpha1.WorkspaceExec) (readyPod, error) {
	key := client.ObjectKey{Name: process.Spec.TargetRef.Name, Namespace: process.Namespace}

	environment, err := session.Kube().RequireCached[*workspacesv1alpha1.WorkspaceEnvironment](session, key, reasonTargetNotFound, "Target WorkspaceEnvironment does not exist", workspaceobj.DefaultDependencyRequeue)
	if err != nil {
		return readyPod{}, err
	}

	if !conditions.ReadyAtGeneration(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady, environment.Generation, environment.Status.ObservedGeneration) ||
		environment.Status.CurrentVolumeClaimName == "" {
		return readyPod{}, errTargetNotReady("Target WorkspaceEnvironment current revision is not ready")
	}

	if !conditions.ReadyAtGeneration(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady, environment.Generation, environment.Status.ObservedGeneration) ||
		environment.Status.EditorPodName == "" {
		message := "Target WorkspaceEnvironment draft editor is not ready"

		draftCond := meta.FindStatusCondition(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady)
		if draftCond != nil && draftCond.ObservedGeneration == environment.Generation && draftCond.Status == metav1.ConditionFalse && draftCond.Message != "" {
			message = draftCond.Message
		}

		return readyPod{}, errTargetNotReady(message)
	}

	editorKey := client.ObjectKey{Name: environment.Status.EditorPodName, Namespace: environment.Namespace}

	editor, err := session.Kube().RequireCached[*corev1.Pod](session, editorKey, ReasonTargetNotReady, "Target WorkspaceEnvironment editor Pod does not exist", workspaceobj.DefaultDependencyRequeue)
	if err != nil {
		return readyPod{}, err
	}

	switch {
	case !metav1.IsControlledBy(editor, environment):
		return readyPod{}, errTargetNotReady("Target WorkspaceEnvironment editor Pod is not owned by the Environment")
	case conditions.IsPodTerminal(editor) || !editor.DeletionTimestamp.IsZero():
		return readyPod{}, errTargetNotReady("Target WorkspaceEnvironment editor Pod has stopped")
	case !conditions.IsPodReady(editor):
		return readyPod{}, errTargetNotReady("Target WorkspaceEnvironment editor Pod is not ready")
	}

	// An editor Pod created before rc-kube was injected runs the rc-kube of
	// its image, so the process target comes from the Pod itself.
	platform, platformErr := rcplatform.FromPod(editor)
	if platformErr != nil {
		reason, message := workspaceobj.RuntimePlatformCondition(platformErr)
		return readyPod{}, reconcilex.RetryableRejection(reason, message, workspaceobj.DefaultDependencyRequeue)
	}

	return readyPod{pod: editor, platform: platform}, nil
}

func resolveEnvironmentVars(session reconcilex.Session, workspace *workspacesv1alpha1.Workspace, process *workspacesv1alpha1.WorkspaceExec) (map[string]string, error) {
	capacity := len(process.Spec.Env)
	if workspace != nil {
		capacity += len(workspace.Spec.Env) + 2
	}

	values := make(map[string]string, capacity)
	kube := session.Kube()

	if workspace != nil {
		for _, variable := range workspace.Spec.Env {
			switch {
			case variable.ValueFrom == nil:
				values[variable.Name] = variable.Value
			case variable.ValueFrom.SecretKeyRef != nil:
				data, _, err := kube.ReadSecretKey(session, workspace.Namespace, variable.ValueFrom.SecretKeyRef)
				if err != nil {
					return nil, fmt.Errorf("resolve Workspace environment variable %s: %w", variable.Name, err)
				}

				values[variable.Name] = string(data)
			case variable.ValueFrom.ConfigMapKeyRef != nil:
				val, _, err := kube.ReadConfigMapKey(session, workspace.Namespace, variable.ValueFrom.ConfigMapKeyRef)
				if err != nil {
					return nil, fmt.Errorf("resolve Workspace environment variable %s: %w", variable.Name, err)
				}

				values[variable.Name] = val
			default:
				return nil, fmt.Errorf("resolve Workspace environment variable %s: %w", variable.Name, errors.New("fieldRef and resourceFieldRef are not supported for process environment"))
			}
		}
	}

	if process.Spec.EnvSecretRef == nil {
		return values, nil
	}

	secret, err := kube.GetCachedOne[*corev1.Secret](session, client.ObjectKey{Name: process.Spec.EnvSecretRef.Name, Namespace: process.Namespace})
	if err != nil {
		return nil, fmt.Errorf("get process environment Secret: %w", err)
	}

	for _, variable := range process.Spec.Env {
		key := variable.Key
		if key == "" {
			key = variable.Name
		}

		value, ok := secret.Data[key]
		if !ok {
			return nil, fmt.Errorf("process environment Secret %s has no key %s", secret.Name, key)
		}

		values[variable.Name] = string(value)
	}

	return values, nil
}

// deleteEnvSecret deletes the execution's caller-supplied environment Secret
// once rc-kube owns the process or the execution is terminal. Secrets not
// controlled by process belong to a direct API client and are left alone.
func deleteEnvSecret(session reconcilex.Session, process *workspacesv1alpha1.WorkspaceExec) error {
	if process.Spec.EnvSecretRef == nil {
		return nil
	}

	secret, err := session.Kube().GetCachedOne[*corev1.Secret](session, client.ObjectKey{Name: process.Spec.EnvSecretRef.Name, Namespace: process.Namespace})
	if err != nil {
		return client.IgnoreNotFound(err)
	}

	if !metav1.IsControlledBy(secret, process) || !secret.DeletionTimestamp.IsZero() {
		return nil
	}

	deleted, err := session.Kube().DeleteOne(session, secret, client.Preconditions{UID: &secret.UID})
	if err != nil {
		return err
	}

	if deleted {
		logf.FromContext(session).Info("Deleted process environment Secret", "name", secret.Name)
	}

	return nil
}
