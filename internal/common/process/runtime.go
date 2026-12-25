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

// Package process is the wire contract for processes rc-kube supervises in a
// runtime Pod: start requests, states, history, activation, the environment
// flags of rc-kube subcommands, and resident service specs. It is imported
// with the canonical alias processwire.
package process

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"golang.org/x/exp/collection/set"
)

// ErrNotFound reports that the original supervisor process no longer exists.
var ErrNotFound = errors.New("process not found")

// ErrTranscriptTruncated reports output that did not reach a client: it was
// produced before the client attached and exceeded the transcript limit.
var ErrTranscriptTruncated = errors.New("process output exceeded the transcript limit before this client read it, so part of it was not delivered; copy large files with rcctl cp")

// ErrActivityUnsupported reports a supervisor too old to record activity.
// Callers treat it as "no activity signal" rather than as a failure.
var ErrActivityUnsupported = errors.New("rc-kube does not record activity")

// Activity is what a supervisor recorded about work inside its runtime.
type Activity struct {
	// LastActivity is nil when nothing was recorded since the supervisor started.
	LastActivity *time.Time `json:"lastActivity,omitempty"`
}

// Target identifies one rc-kube supervisor Pod.
type Target struct {
	Namespace  string
	Pod        string
	Container  string
	Executable string
	Endpoint   string
}

// CredentialMount projects one temporary credential source to a process path.
type CredentialMount struct {
	Source string `json:"source"`
	Target string `json:"target"`
}

// DefaultDirectory selects a native rc-kube directory when WorkingDirectory is
// empty.
type DefaultDirectory string

const (
	DefaultDirectoryWorkspace DefaultDirectory = "workspace"
	DefaultDirectoryHome      DefaultDirectory = "home"
)

// AgentRef identifies the private home rc-kube derives for one agent.
type AgentRef struct {
	Type       string `json:"type"`
	Credential string `json:"credential,omitempty"`
}

// StartRequest is the versioned process contract sent to rc-kube.
type StartRequest struct {
	ID               string           `json:"id"`
	UID              string           `json:"uid"`
	Command          []string         `json:"command"`
	WorkingDirectory string           `json:"workingDirectory"`
	DefaultDirectory DefaultDirectory `json:"defaultDirectory,omitempty"`
	TTY              bool             `json:"tty"`
	// Stdin keeps a non-TTY process's standard input open for attached
	// clients. Without it the process reads end of file at once.
	Stdin              bool              `json:"stdin,omitempty"`
	Environment        map[string]string `json:"environment,omitempty"`
	Agent              *AgentRef         `json:"agent,omitempty"`
	ExposeCredentials  bool              `json:"exposeCredentials,omitempty"`
	CredentialFiles    map[string][]byte `json:"credentialFiles,omitempty"`
	CredentialMounts   []CredentialMount `json:"credentialMounts,omitempty"`
	SSHConfigFragments map[string]string `json:"sshConfigFragments,omitempty"`
}

// State is the supervisor's observable process state.
type State struct {
	ID              string `json:"id"`
	UID             string `json:"uid"`
	Phase           string `json:"phase"`
	PID             int    `json:"pid,omitempty"`
	ExitCode        *int32 `json:"exitCode,omitempty"`
	Reason          string `json:"reason,omitempty"`
	AttachedClients int32  `json:"attachedClients,omitempty"`
	// TranscriptTruncated reports that the transcript reached its size limit,
	// so a replay of earlier output is incomplete.
	TranscriptTruncated bool `json:"transcriptTruncated,omitempty"`
}

// HistoryEntry is one process the supervisor has recorded, live or finished.
// It never contains environment values or credential data.
type HistoryEntry struct {
	State

	Command          []string   `json:"command"`
	WorkingDirectory string     `json:"workingDirectory,omitempty"`
	TTY              bool       `json:"tty,omitempty"`
	StartedAt        *time.Time `json:"startedAt,omitempty"`
	CompletedAt      *time.Time `json:"completedAt,omitempty"`
}

// AttachOptions describes one client's connection to a process.
type AttachOptions struct {
	// Rows and Columns set the initial terminal size of a TTY process.
	Rows, Columns uint16
	// Lossless applies backpressure instead of disconnecting a slow client, so
	// the client receives every byte. The process waits for the client.
	Lossless bool
	// CloseInputOnEOF closes a non-TTY process's standard input when the
	// client's input ends, as a pipe does.
	CloseInputOnEOF bool
}

// HistoryPolicy bounds the finished processes a supervisor keeps. A zero field
// disables that bound.
type HistoryPolicy struct {
	TTLAfterFinished time.Duration `json:"ttlAfterFinished,omitempty"`
	MaxEntries       int           `json:"maxEntries,omitempty"`
	TranscriptTTL    time.Duration `json:"transcriptTTL,omitempty"`
}

// ServiceEnvironmentPrefix names the runtime container variables that carry
// service values read from a Secret or ConfigMap. Kubernetes resolves them when
// the container starts, so no secret value appears in the Pod spec. rc-kube
// removes them from its own environment before it starts any process.
const ServiceEnvironmentPrefix = "RC_SERVICE_ENV_"

// Service is the wire form of one resident process that the rc-kube runtime container keeps
// running. It never contains a value read from a Secret.
type Service struct {
	Name             string   `json:"name"`
	Command          []string `json:"command"`
	WorkingDirectory string   `json:"workingDirectory,omitempty"`
	// Environment holds literal values.
	Environment map[string]string `json:"environment,omitempty"`
	// EnvironmentFrom maps a service variable to the runtime container
	// variable that holds its value.
	EnvironmentFrom map[string]string `json:"environmentFrom,omitempty"`
}

// EncodeServices serializes services for one argument of the rc-kube runtime
// container.
func EncodeServices(services []Service) (string, error) {
	data, err := json.Marshal(services)
	if err != nil {
		return "", fmt.Errorf("marshal services: %w", err)
	}

	return base64.RawURLEncoding.EncodeToString(data), nil
}

// DecodeServices reverses EncodeServices and validates each entry.
func DecodeServices(encoded string) ([]Service, error) {
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("decode services: %w", err)
	}

	var services []Service

	err = json.Unmarshal(data, &services)
	if err != nil {
		return nil, fmt.Errorf("unmarshal services: %w", err)
	}

	names := make(set.Set[string], len(services))

	for _, service := range services {
		if service.Name == "" {
			return nil, errors.New("service name is required")
		}

		if names.Contains(service.Name) {
			return nil, errors.New("service " + service.Name + " is defined twice")
		}

		names.Insert(service.Name)

		if len(service.Command) == 0 || service.Command[0] == "" {
			return nil, errors.New("service " + service.Name + " has no command")
		}
	}

	return services, nil
}
