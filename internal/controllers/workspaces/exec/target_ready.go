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
	"fmt"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// TargetReadiness says whether the target of a WorkspaceExec can run its
// command now, and why not when it cannot.
type TargetReadiness struct {
	Ready   bool
	Reason  string
	Message string

	workspace *workspacesv1alpha1.Workspace
	pod       *corev1.Pod
	platform  rcplatform.Runtime
}

func notReady(reason, format string, args ...any) TargetReadiness {
	return TargetReadiness{
		Reason:  reason,
		Message: fmt.Sprintf(format, args...),
	}
}

// runtimeLoss explains why the runtime Pod a WorkspaceExec claimed is gone.
type runtimeLoss struct {
	reason  string
	message string
}

// observeTargetReady reports the runtime Pod that runs, or will run, the
// command. Before the claim that is the target's runtime Pod; after it, the
// claimed Pod incarnation.
func observeTargetReady(pass *execPass) (reconcilex.Observation, error) {
	process := pass.Object()

	if process.Status.Phase.Terminal() {
		if kept, ok := keptObservation(process.Status.Conditions, ConditionTargetReady); ok {
			return kept, nil
		}

		return reconcilex.Unknown("Finished", "The command has finished"), nil
	}

	claimed := isClaimed(process)
	if claimed {
		pass.lost = checkOriginalPod(process, pass.originalPod)
		if pass.lost != nil {
			return reconcilex.Unhealthy(pass.lost.reason, "%s", pass.lost.message), nil
		}

		if !needsStart(process) {
			return targetReadyObservation(pass.originalPod), nil
		}
	}

	readiness, err := ObserveTarget(pass, pass.Kube().Client(), process)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if !readiness.Ready {
		return reconcilex.Unhealthy(readiness.Reason, "%s", readiness.Message), nil
	}

	if claimed && string(readiness.pod.UID) != process.Status.RuntimePodUID {
		pass.lost = &runtimeLoss{
			reason:  reasonRuntimeReplaced,
			message: messageRuntimeReplaced,
		}
		pass.targetMoved = true

		return reconcilex.Unhealthy(pass.lost.reason, "%s", pass.lost.message), nil
	}

	pass.target = &readiness

	return targetReadyObservation(readiness.pod), nil
}

// targetReadyObservation is the same before and after the claim, so the
// start of the command does not rewrite the condition.
func targetReadyObservation(pod *corev1.Pod) reconcilex.Observation {
	return reconcilex.Healthy(reasonTargetReady, "Runtime Pod %s is ready", pod.Name)
}

// needsStart reports whether rc-kube still has to start the command.
func needsStart(process *workspacesv1alpha1.WorkspaceExec) bool {
	return !process.Status.Phase.Terminal() &&
		process.Status.Phase != workspacesv1alpha1.WorkspaceExecPhaseRunning &&
		desiredState(process) == workspacesv1alpha1.WorkspaceExecDesiredStateRunning
}

func desiredState(process *workspacesv1alpha1.WorkspaceExec) workspacesv1alpha1.WorkspaceExecDesiredState {
	return lo.CoalesceOrEmpty(process.Spec.DesiredState, workspacesv1alpha1.WorkspaceExecDesiredStateRunning)
}

// checkOriginalPod reports how the claimed runtime Pod of process is lost,
// or nil while pod is the claimed incarnation and still runs.
func checkOriginalPod(process *workspacesv1alpha1.WorkspaceExec, pod *corev1.Pod) *runtimeLoss {
	if pod == nil || string(pod.UID) != process.Status.RuntimePodUID {
		return &runtimeLoss{
			reason:  reasonRuntimeReplaced,
			message: messageRuntimeReplaced,
		}
	}

	if conditions.IsPodTerminal(pod) {
		return &runtimeLoss{
			reason:  reasonRuntimeTerminated,
			message: workspaceobj.RuntimePodDiagnosis(pod),
		}
	}

	return nil
}

// ObserveTarget reads the target of process through reader, usually the
// informer cache, and reports whether its runtime Pod can run the command.
func ObserveTarget(ctx context.Context, reader client.Reader, process *workspacesv1alpha1.WorkspaceExec) (TargetReadiness, error) {
	switch process.Spec.TargetRef.Kind {
	case workspacesv1alpha1.WorkspaceExecTargetWorkspace:
		return observeWorkspaceTarget(ctx, reader, process)
	case workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment:
		return observeEnvironmentTarget(ctx, reader, process)
	default:
		return notReady(reasonInvalidTarget, "process target kind is not supported"), nil
	}
}

// workspacePodName names the Workspace Pod that runs the Workspace's
// commands.
func workspacePodName(workspace *workspacesv1alpha1.Workspace) string {
	return workspace.Status.PodName
}

func getOptional(ctx context.Context, reader client.Reader, key client.ObjectKey, obj client.Object) (bool, error) {
	err := reader.Get(ctx, key, obj)
	if apierrors.IsNotFound(err) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("get %T %s: %w", obj, key, err)
	}

	return true, nil
}

func observeWorkspaceTarget(ctx context.Context, reader client.Reader, process *workspacesv1alpha1.WorkspaceExec) (TargetReadiness, error) {
	workspace := new(workspacesv1alpha1.Workspace)

	found, err := getOptional(ctx, reader, client.ObjectKey{Namespace: process.Namespace, Name: process.Spec.TargetRef.Name}, workspace)
	if err != nil || !found {
		return notReady(reasonTargetNotFound, "Target Workspace does not exist"), err
	}

	if !meta.IsStatusConditionTrue(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady) || workspacePodName(workspace) == "" {
		return notReady(ReasonTargetNotReady, "Target Workspace is not ready"), nil
	}

	pod := new(corev1.Pod)

	found, err = getOptional(ctx, reader, client.ObjectKey{Namespace: workspace.Namespace, Name: workspacePodName(workspace)}, pod)
	if err != nil || !found {
		return notReady(ReasonTargetNotReady, "Target Workspace runtime Pod does not exist"), err
	}

	switch {
	case !metav1.IsControlledBy(pod, workspace):
		// The name in status may already belong to a Pod that replaced the
		// Workspace's own before status caught up.
		return notReady(ReasonTargetNotReady, "Target Workspace runtime Pod is not owned by the Workspace"), nil
	case conditions.IsPodTerminal(pod) || !pod.DeletionTimestamp.IsZero():
		return notReady(ReasonTargetNotReady, "Target Workspace runtime Pod has stopped"), nil
	}

	platform, err := rcplatform.FromPod(pod)
	if err != nil {
		return TargetReadiness{}, fmt.Errorf("resolve Workspace runtime platform: %w", err)
	}

	return TargetReadiness{
		Ready:     true,
		workspace: workspace,
		pod:       pod,
		platform:  platform,
	}, nil
}

func observeEnvironmentTarget(ctx context.Context, reader client.Reader, process *workspacesv1alpha1.WorkspaceExec) (TargetReadiness, error) {
	environment := new(workspacesv1alpha1.WorkspaceEnvironment)

	found, err := getOptional(ctx, reader, client.ObjectKey{Namespace: process.Namespace, Name: process.Spec.TargetRef.Name}, environment)
	if err != nil || !found {
		return notReady(reasonTargetNotFound, "Target WorkspaceEnvironment does not exist"), err
	}

	if !conditions.ReadyAtGeneration(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady, environment.Generation, environment.Status.ObservedGeneration) ||
		environment.Status.CurrentVolumeClaimName == "" {
		return notReady(ReasonTargetNotReady, "Target WorkspaceEnvironment current revision is not ready"), nil
	}

	if !conditions.ReadyAtGeneration(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady, environment.Generation, environment.Status.ObservedGeneration) ||
		environment.Status.EditorPodName == "" {
		message := "Target WorkspaceEnvironment draft editor is not ready"

		draftCond := meta.FindStatusCondition(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady)
		if draftCond != nil && draftCond.ObservedGeneration == environment.Generation && draftCond.Status == metav1.ConditionFalse && draftCond.Message != "" {
			message = draftCond.Message
		}

		return notReady(ReasonTargetNotReady, "%s", message), nil
	}

	editor := new(corev1.Pod)

	found, err = getOptional(ctx, reader, client.ObjectKey{Namespace: environment.Namespace, Name: environment.Status.EditorPodName}, editor)
	if err != nil || !found {
		return notReady(ReasonTargetNotReady, "Target WorkspaceEnvironment editor Pod does not exist"), err
	}

	switch {
	case !metav1.IsControlledBy(editor, environment):
		return notReady(ReasonTargetNotReady, "Target WorkspaceEnvironment editor Pod is not owned by the Environment"), nil
	case conditions.IsPodTerminal(editor) || !editor.DeletionTimestamp.IsZero():
		return notReady(ReasonTargetNotReady, "Target WorkspaceEnvironment editor Pod has stopped"), nil
	case !conditions.IsPodReady(editor):
		return notReady(ReasonTargetNotReady, "Target WorkspaceEnvironment editor Pod is not ready"), nil
	}

	// An editor Pod created before rc-kube was injected runs the rc-kube of
	// its image, so the process target comes from the Pod itself.
	platform, platformErr := rcplatform.FromPod(editor)
	if platformErr != nil {
		reason, message := workspaceobj.RuntimePlatformCondition(platformErr)
		return notReady(reason, "%s", message), nil
	}

	return TargetReadiness{
		Ready:    true,
		pod:      editor,
		platform: platform,
	}, nil
}
