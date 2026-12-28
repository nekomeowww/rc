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

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// WorkspaceExecTargetKind identifies the runtime owning a process.
// +kubebuilder:validation:Enum=Workspace;WorkspaceEnvironment
type WorkspaceExecTargetKind string

// WorkspaceExecDesiredState is one-way from Running to Stopped.
// +kubebuilder:validation:Enum=Running;Stopped
type WorkspaceExecDesiredState string

// WorkspaceExecPhase is the observed process lifecycle.
// +kubebuilder:validation:Enum=Pending;Starting;Running;Succeeded;Failed;Stopped;Lost
type WorkspaceExecPhase string

const (
	WorkspaceExecTargetWorkspace            WorkspaceExecTargetKind   = "Workspace"
	WorkspaceExecTargetWorkspaceEnvironment WorkspaceExecTargetKind   = "WorkspaceEnvironment"
	WorkspaceExecDesiredStateRunning        WorkspaceExecDesiredState = "Running"
	WorkspaceExecDesiredStateStopped        WorkspaceExecDesiredState = "Stopped"
	WorkspaceExecPhasePending               WorkspaceExecPhase        = "Pending"
	WorkspaceExecPhaseStarting              WorkspaceExecPhase        = "Starting"
	WorkspaceExecPhaseRunning               WorkspaceExecPhase        = "Running"
	WorkspaceExecPhaseSucceeded             WorkspaceExecPhase        = "Succeeded"
	WorkspaceExecPhaseFailed                WorkspaceExecPhase        = "Failed"
	WorkspaceExecPhaseStopped               WorkspaceExecPhase        = "Stopped"
	WorkspaceExecPhaseLost                  WorkspaceExecPhase        = "Lost"
	WorkspaceExecConditionReady                                       = ConditionReady
)

// Terminal reports whether the phase can no longer make progress.
func (p WorkspaceExecPhase) Terminal() bool {
	switch p {
	case WorkspaceExecPhaseSucceeded, WorkspaceExecPhaseFailed, WorkspaceExecPhaseStopped, WorkspaceExecPhaseLost:
		return true
	default:
		return false
	}
}

// WorkspaceExecTargetReference selects a Workspace or Environment draft.
type WorkspaceExecTargetReference struct {
	// kind is Workspace or WorkspaceEnvironment. Environment targets always
	// address the mutable draft.
	// +required
	Kind WorkspaceExecTargetKind `json:"kind"`

	// name is the target metadata.name in the same namespace.
	// +kubebuilder:validation:MinLength=1
	// +required
	Name string `json:"name"`
}

// ProcessEnvironmentVariable references one value in the temporary env Secret.
type ProcessEnvironmentVariable struct {
	// name is the environment variable name.
	// +kubebuilder:validation:Pattern="^[A-Za-z_][A-Za-z0-9_]*$"
	// +required
	Name string `json:"name"`

	// key is the data key in envSecretRef. It defaults to name.
	// +optional
	Key string `json:"key,omitempty"`
}

// ExecutionRetentionPolicy bounds the finished process history a target's
// supervisor keeps. Retention is on when the policy is omitted, with these
// defaults. Age and count limits are combined with OR. A WorkspaceExec itself
// is deleted ten minutes after its process finishes, independently.
type ExecutionRetentionPolicy struct {
	// ttlAfterFinished is measured from completion, never creation or start time.
	// +kubebuilder:default="2160h"
	// +kubebuilder:validation:XValidation:rule="duration(self) > duration('0s')",message="TTL must be positive"
	// +optional
	TTLAfterFinished *metav1.Duration `json:"ttlAfterFinished,omitempty"`

	// maxEntries keeps at most this many finished processes per target.
	// +kubebuilder:default=15000
	// +kubebuilder:validation:Minimum=1
	// +optional
	MaxEntries int32 `json:"maxEntries,omitempty"`

	// transcriptTTL removes a finished process's transcript earlier than its
	// record. Removing the record also removes the transcript.
	// +kubebuilder:default="336h"
	// +kubebuilder:validation:XValidation:rule="duration(self) > duration('0s')",message="transcript TTL must be positive"
	// +optional
	TranscriptTTL *metav1.Duration `json:"transcriptTTL,omitempty"`
}

// WorkspaceExecSpec defines one immutable, at-most-once command.
// +kubebuilder:validation:XValidation:rule="self.targetRef == oldSelf.targetRef && self.command == oldSelf.command && has(self.workingDirectory) == has(oldSelf.workingDirectory) && (!has(self.workingDirectory) || self.workingDirectory == oldSelf.workingDirectory) && has(self.tty) == has(oldSelf.tty) && (!has(self.tty) || self.tty == oldSelf.tty) && has(self.stdin) == has(oldSelf.stdin) && (!has(self.stdin) || self.stdin == oldSelf.stdin) && has(self.envSecretRef) == has(oldSelf.envSecretRef) && (!has(self.envSecretRef) || self.envSecretRef == oldSelf.envSecretRef) && has(self.env) == has(oldSelf.env) && (!has(self.env) || self.env == oldSelf.env) && has(self.agentType) == has(oldSelf.agentType) && (!has(self.agentType) || self.agentType == oldSelf.agentType) && has(self.agentCredentialRef) == has(oldSelf.agentCredentialRef) && (!has(self.agentCredentialRef) || self.agentCredentialRef == oldSelf.agentCredentialRef) && has(self.credentialRefs) == has(oldSelf.credentialRefs) && (!has(self.credentialRefs) || self.credentialRefs == oldSelf.credentialRefs)",message="process execution fields are immutable"
// +kubebuilder:validation:XValidation:rule="has(oldSelf.desiredState) && oldSelf.desiredState == 'Stopped' ? has(self.desiredState) && self.desiredState == 'Stopped' : true",message="a stopped process cannot return to Running"
type WorkspaceExecSpec struct {
	// targetRef selects the owning runtime.
	// +required
	TargetRef WorkspaceExecTargetReference `json:"targetRef"`

	// command is the exact argv executed by rc-kube.
	// +kubebuilder:validation:MinItems=1
	// +required
	Command []string `json:"command"`

	// workingDirectory overrides the target default.
	// +optional
	WorkingDirectory string `json:"workingDirectory,omitempty"`

	// tty allocates a PTY and enables interactive attach.
	// +optional
	TTY bool `json:"tty,omitempty"`

	// stdin keeps a non-TTY process's standard input open for attached
	// clients, as rcctl exec -i does. Without it the process reads end of
	// file at once. A TTY process always reads its terminal.
	// +optional
	Stdin bool `json:"stdin,omitempty"`

	// desiredState requests process start or one-way termination.
	// +kubebuilder:default=Running
	// +optional
	DesiredState WorkspaceExecDesiredState `json:"desiredState,omitempty"`

	// envSecretRef selects the temporary Secret holding caller environment.
	// +optional
	EnvSecretRef *LocalReference `json:"envSecretRef,omitempty"`

	// env maps variables to keys in envSecretRef.
	// +listType=map
	// +listMapKey=name
	// +optional
	Env []ProcessEnvironmentVariable `json:"env,omitempty"`

	// agentType selects a recognized adapter such as codex.
	// +optional
	AgentType string `json:"agentType,omitempty"`

	// agentCredentialRef selects one Workspace AgentCredential.
	// +optional
	AgentCredentialRef *LocalReference `json:"agentCredentialRef,omitempty"`

	// credentialRefs explicitly exposes named generic Credentials.
	// +optional
	CredentialRefs []LocalReference `json:"credentialRefs,omitempty"`
}

// WorkspaceExecStatus defines the observed state of WorkspaceExec.
type WorkspaceExecStatus struct {
	// observedGeneration is the latest generation reflected by status.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// phase is the process lifecycle state.
	// +optional
	Phase WorkspaceExecPhase `json:"phase,omitempty"`

	// runtimePodName is the Pod that owns the original process.
	// +optional
	RuntimePodName string `json:"runtimePodName,omitempty"`

	// runtimePodUID prevents a replacement Pod from being mistaken for the
	// original process owner.
	// +optional
	RuntimePodUID string `json:"runtimePodUID,omitempty"`

	// startedAt is when rc-kube acknowledged ownership.
	// +optional
	StartedAt *metav1.Time `json:"startedAt,omitempty"`

	// completedAt is when the process reached a terminal phase.
	// +optional
	CompletedAt *metav1.Time `json:"completedAt,omitempty"`

	// exitCode is the child process exit code when one was observed.
	// +optional
	ExitCode *int32 `json:"exitCode,omitempty"`

	// terminationReason describes why the process ended.
	// +optional
	TerminationReason string `json:"terminationReason,omitempty"`

	// attachedClients is the latest supervisor client count.
	// +optional
	AttachedClients int32 `json:"attachedClients,omitempty"`

	// transcriptPath is relative to the target persistent home.
	// +optional
	TranscriptPath string `json:"transcriptPath,omitempty"`

	// conditions represent the current state of the WorkspaceExec resource.
	// Each condition has a unique type and reflects the status of a specific aspect of the resource.
	//
	// Standard condition types include:
	// - "Available": the resource is fully functional
	// - "Progressing": the resource is being created or updated
	// - "Degraded": the resource failed to reach or maintain its desired state
	//
	// The status of each condition is one of True, False, or Unknown.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:selectablefield:JSONPath=".spec.targetRef.name"
// +kubebuilder:selectablefield:JSONPath=".status.phase"
// +kubebuilder:printcolumn:name="Target",type=string,JSONPath=".spec.targetRef.name"
// +kubebuilder:printcolumn:name="TTY",type=boolean,JSONPath=".spec.tty"
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=".status.phase"
// +kubebuilder:printcolumn:name="Exit",type=integer,JSONPath=".status.exitCode"
// +kubebuilder:printcolumn:name="Started",type=date,JSONPath=".status.startedAt"
// +kubebuilder:printcolumn:name="Completed",type=date,JSONPath=".status.completedAt"

// WorkspaceExec is one rc-managed command, run at most once, in a Workspace or
// in the draft of a WorkspaceEnvironment. rc-kube runs the exact argv in
// spec.command, and the status reports its phase. rcctl exec and rcctl run
// create WorkspaceExecs.
type WorkspaceExec struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of WorkspaceExec
	// +required
	Spec WorkspaceExecSpec `json:"spec"`

	// status defines the observed state of WorkspaceExec
	// +optional
	Status WorkspaceExecStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// WorkspaceExecList contains a list of WorkspaceExec
type WorkspaceExecList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`

	Items []WorkspaceExec `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &WorkspaceExec{}, &WorkspaceExecList{})
		return nil
	})
}
