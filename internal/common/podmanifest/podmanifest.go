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

// Package podmanifest is the wire contract between the manager and rc-kube
// inside rc runtime Pods: the Pod Manifest that says which Modules run in each
// container (manifest.go), the Module report rc-kube writes back
// (report.go), and the ports, paths, and subcommand names both sides must
// agree on.
package podmanifest

// RuntimeContainerName is the name of the Workspace runtime container, the
// container that runs rc-kube run --container=rc-kube and its Module host.
const RuntimeContainerName = "rc-kube"

// DockerContainerName is the name of the Docker sidecar, the Native Sidecar
// that runs rc-kube run with the Docker Modules and dockerd.
const DockerContainerName = "docker"

// DeviceContainerName is the name of the Device Pod container that runs
// rc-kube run with the device Module.
const DeviceContainerName = "device"

// RunSubcommand is the rc-kube subcommand that runs the Modules of one
// container from the Pod Manifest. ContainerFlag names the container.
const (
	RunSubcommand = "run"
	ContainerFlag = "container"
)

// Flags of rc-kube run that only the runtime container takes. The manager
// renders them into the runtime container command, and rc-kube run rejects
// them for any other container.
const (
	// HealthListenFlag names the TCP address of the HTTP /healthz listener.
	HealthListenFlag = "health-listen"
	// StateDirectoryFlag names the persistent process state directory.
	// rc-kube health takes it too.
	StateDirectoryFlag = "state-dir"
	// TranscriptScopeFlag names the persistent target identity used to
	// discard inherited transcript copies.
	TranscriptScopeFlag = "transcript-scope"
	// StopGraceFlag names how long the Supervisor waits for a process to
	// stop before it ends the process tree.
	StopGraceFlag = "stop-grace"
	// MaxTranscriptBytesFlag names the durable transcript limit per process.
	MaxTranscriptBytesFlag = "max-transcript-bytes"
	// InitializeActionsFlag names the encoded lifecycle actions run before
	// readiness.
	InitializeActionsFlag = "initialize-actions"
	// ServicesFlag names the encoded resident services to keep running.
	ServicesFlag = "services"
)

// Other rc-kube subcommands the manager runs in Pods.
const (
	// LifecycleSubcommand runs encoded lifecycle actions. ActionsFlag names
	// the encoded action list.
	LifecycleSubcommand = "lifecycle"
	ActionsFlag         = "actions"
	// EnvSubcommand is the command group of the Environment subcommands.
	EnvSubcommand = "env"
	// HealthSubcommand checks local Supervisor readiness.
	HealthSubcommand = "health"
)

// DefaultInternalLifecyclePort is the dedicated controller-only internal
// gRPC port served by rc-kube inside Device Pods. It is never advertised in
// Device.status.endpoints or exposed via the Workspace-facing Service.
const DefaultInternalLifecyclePort = 44774

// DefaultHardwarePort is the gRPC port of the DeviceHardwareService that
// the device Module listens on inside Device Pods and that rcctl reaches
// through a port-forward.
const DefaultHardwarePort = 44775

const (
	// InternalTokenDirectory is where the manager mounts the Device lifecycle
	// token Secret in Device Pods.
	InternalTokenDirectory = "/run/rc-internal"
	// InternalTokenFile is the lifecycle bearer token file of the device
	// Module: the "token" key of the Secret mounted at
	// InternalTokenDirectory.
	InternalTokenFile = InternalTokenDirectory + "/token"
)

// RCKubeImageExecutable is the path of rc-kube inside the rc-kube image,
// which keeps tini and the enva symlink in the same directory. The manager
// runs it directly in init and sidecar containers that use the rc-kube image.
const RCKubeImageExecutable = "/usr/local/bin/rc-kube"

// MountBlockSubcommand is the rc-kube subcommand the manager runs in the
// Native Sidecar that formats, mounts, and holds a Block-mode PVC.
const MountBlockSubcommand = "mount-block"

// The rc-kube process bridge: the manager and rcctl reach the in-Pod
// Supervisor by running "BridgeCommand ProcessCommandGroup <action> ...
// --SocketFlag <endpoint>" through Pod exec.
const (
	// BridgeCommand is the rc-kube executable name the Pod exec bridge runs
	// when the target names no executable.
	BridgeCommand = "rc-kube"
	// ProcessCommandGroup is the rc-kube command group that bridges one
	// request to the local Supervisor.
	ProcessCommandGroup = "process"
	// SocketFlag names the Supervisor endpoint flag of the process commands.
	SocketFlag = "socket"
	// ClientIDFlag names the attach client identity flag of the process
	// attach and resize commands.
	ClientIDFlag = "client-id"
)
