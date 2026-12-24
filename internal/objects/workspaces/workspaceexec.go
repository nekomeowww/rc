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
	"fmt"
	"maps"
	"path"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

type ResolvedProcessTarget struct {
	Workspace             *workspacesv1alpha1.Workspace
	Platform              rcplatform.Runtime
	Runtime               processruntime.Target
	PodUID                string
	WorkingDir            string
	DefaultDirectory      rcplatform.DefaultDirectory
	Environment           map[string]string
	AgentProfile          *rcplatform.AgentProfile
	Credentials           map[string][]byte
	Mounts                []processruntime.CredentialMount
	CredentialEnvironment map[string]string
	SSHConfigFragments    map[string]string
}

type ResolvedCredentialProjection struct {
	Mounts             []processruntime.CredentialMount
	Environment        map[string]string
	SSHConfigFragments map[string]string
}

// RuntimeProcessTarget addresses the original runtime Pod returned by
// originalRuntimePod. A nil Pod means the original runtime is lost.
func RuntimeProcessTarget(process *workspacesv1alpha1.WorkspaceExec, pod *corev1.Pod) (*ResolvedProcessTarget, bool, error) {
	if pod == nil {
		return nil, true, nil
	}

	platform, err := rcplatform.FromPod(pod)
	if err != nil {
		return nil, false, fmt.Errorf("resolve original process runtime platform: %w", err)
	}

	return &ResolvedProcessTarget{
		Platform: platform, Runtime: platform.ProcessTarget(process.Namespace, pod.Name, RuntimeContainerName), PodUID: string(pod.UID),
	}, false, nil
}

func ContainsReference(references []workspacesv1alpha1.LocalReference, name string) bool {
	for _, reference := range references {
		if reference.Name == name {
			return true
		}
	}

	return false
}

// NewProcessIntent combines projected credentials with explicit environment overrides.
func NewProcessIntent(process *workspacesv1alpha1.WorkspaceExec, target *ResolvedProcessTarget) rcplatform.ProcessIntent {
	environment := make(map[string]string, len(target.Environment)+3)
	maps.Copy(environment, target.CredentialEnvironment)
	maps.Copy(environment, target.Environment)

	return rcplatform.ProcessIntent{
		ID:                 process.Name,
		UID:                string(process.UID),
		Command:            process.Spec.Command,
		WorkingDirectory:   target.WorkingDir,
		DefaultDirectory:   target.DefaultDirectory,
		TTY:                process.Spec.TTY,
		Stdin:              process.Spec.Stdin,
		Environment:        environment,
		AgentProfile:       target.AgentProfile,
		CredentialFiles:    target.Credentials,
		CredentialMounts:   target.Mounts,
		ExposeCredentials:  len(process.Spec.CredentialRefs) > 0,
		SSHConfigFragments: target.SSHConfigFragments,
	}
}

// ClaimProcessRuntime binds process to the Pod incarnation of target before
// rc-kube starts it, and moves it to Starting. It sets status fields only.
func ClaimProcessRuntime(process *workspacesv1alpha1.WorkspaceExec, target *ResolvedProcessTarget) {
	process.Status.TranscriptPath = processTranscriptPath(process)
	process.Status.Phase = workspacesv1alpha1.WorkspaceExecPhaseStarting
	process.Status.RuntimePodName = target.Runtime.Pod
	process.Status.RuntimePodUID = target.PodUID
}

// ApplyRuntimeState records state, as rc-kube reported it at now, on current.
// It never reopens a terminal execution.
func ApplyRuntimeState(
	current *workspacesv1alpha1.WorkspaceExec,
	target *ResolvedProcessTarget,
	state processruntime.State,
	now time.Time,
) {
	if current.Status.Phase.Terminal() {
		return
	}

	phase := RuntimePhase(state.Phase, state.ExitCode)
	if phase.Terminal() {
		SetTerminalProcessStatus(current, phase, state.ExitCode, state.Reason, state.AttachedClients, now)
		return
	}

	current.Status.Phase = phase
	current.Status.RuntimePodName = target.Runtime.Pod
	current.Status.RuntimePodUID = target.PodUID

	if current.Status.StartedAt == nil && phase == workspacesv1alpha1.WorkspaceExecPhaseRunning {
		started := metav1.NewTime(now)
		current.Status.StartedAt = &started
	}

	current.Status.AttachedClients = state.AttachedClients
	current.Status.TranscriptPath = processTranscriptPath(current)
}

func processTranscriptPath(process *workspacesv1alpha1.WorkspaceExec) string {
	return path.Join(".rc", "processes", process.Name, "transcript.log")
}

func RuntimePhase(phase string, exitCode *int32) workspacesv1alpha1.WorkspaceExecPhase {
	switch strings.ToLower(phase) {
	case "running":
		return workspacesv1alpha1.WorkspaceExecPhaseRunning
	case "stopped":
		return workspacesv1alpha1.WorkspaceExecPhaseStopped
	case "exited", "succeeded", "failed":
		if exitCode != nil && *exitCode == 0 {
			return workspacesv1alpha1.WorkspaceExecPhaseSucceeded
		}

		return workspacesv1alpha1.WorkspaceExecPhaseFailed
	default:
		return workspacesv1alpha1.WorkspaceExecPhaseStarting
	}
}

// TerminalProcessMessage describes how an execution reached phase.
func TerminalProcessMessage(phase workspacesv1alpha1.WorkspaceExecPhase) string {
	switch phase {
	case workspacesv1alpha1.WorkspaceExecPhaseSucceeded:
		return "Process exited successfully"
	case workspacesv1alpha1.WorkspaceExecPhaseFailed:
		return "Process exited with a non-zero status"
	case workspacesv1alpha1.WorkspaceExecPhaseStopped:
		return "Process was stopped"
	case workspacesv1alpha1.WorkspaceExecPhaseLost:
		return "The original runtime of the process was lost"
	default:
		return "Process reached a terminal state"
	}
}

// SetTerminalProcessStatus ends process in phase at now, with the reason
// that explains it. It never replaces an earlier terminal outcome.
func SetTerminalProcessStatus(
	process *workspacesv1alpha1.WorkspaceExec,
	phase workspacesv1alpha1.WorkspaceExecPhase,
	exitCode *int32,
	reason string,
	attachedClients int32,
	now time.Time,
) {
	if process.Status.Phase.Terminal() {
		return
	}

	completed := metav1.NewTime(now)
	process.Status.Phase = phase
	process.Status.CompletedAt = &completed
	process.Status.ExitCode = exitCode
	process.Status.TerminationReason = reason
	process.Status.AttachedClients = attachedClients
}
