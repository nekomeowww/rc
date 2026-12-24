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

package podexec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	"k8s.io/streaming/pkg/httpstream"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	processwire "github.com/nekomeowww/rc/internal/common/process"
)

const DefaultSocketPath = "/run/rc/rc-kube.sock"

const (
	runtimeBridgeCommand = podmanifest.BridgeCommand
	runtimeProcessGroup  = podmanifest.ProcessCommandGroup
	runtimeSocketFlag    = "--" + podmanifest.SocketFlag
	runtimeClientIDFlag  = "--" + podmanifest.ClientIDFlag
)

// PodExecutor is the Kubernetes Pod exec system boundary.
type PodExecutor interface {
	Exec(ctx context.Context, target processwire.Target, command []string, stdin io.Reader, stdout io.Writer, stderr io.Writer, tty bool) error
}

// KubeRuntime reaches rc-kube through a short-lived Pod exec bridge.
type KubeRuntime struct {
	executor PodExecutor
}

func NewKubeRuntime(executor PodExecutor) *KubeRuntime {
	return &KubeRuntime{executor: executor}
}

func (runtime *KubeRuntime) Start(ctx context.Context, target processwire.Target, request processwire.StartRequest) (processwire.State, error) {
	data, err := json.Marshal(request)
	if err != nil {
		return processwire.State{}, fmt.Errorf("encode process start request: %w", err)
	}

	return runtime.stateCommand(ctx, target, bridgeCommand(target, "start"), bytes.NewReader(data))
}

func (runtime *KubeRuntime) Inspect(ctx context.Context, target processwire.Target, id string) (processwire.State, error) {
	return runtime.stateCommand(ctx, target, bridgeCommand(target, "inspect", id), nil)
}

func (runtime *KubeRuntime) Stop(ctx context.Context, target processwire.Target, id string) (processwire.State, error) {
	return runtime.stateCommand(ctx, target, bridgeCommand(target, "stop", id), nil)
}

// Attach connects input and output to a process. Process output arrives on
// output; errors of the bridge itself arrive on errorOutput.
func (runtime *KubeRuntime) Attach(ctx context.Context, target processwire.Target, id string, clientID string, input io.Reader, output, errorOutput io.Writer, options processwire.AttachOptions) error {
	// The child owns the PTY. The Kubernetes exec bridge stays a transparent
	// byte stream so it does not introduce a second terminal line discipline.
	command := append(bridgeCommand(target, "attach", id), runtimeClientIDFlag, clientID)
	if options.Rows > 0 && options.Columns > 0 {
		command = append(command, "--rows", strconv.FormatUint(uint64(options.Rows), 10), "--columns", strconv.FormatUint(uint64(options.Columns), 10))
	}

	if options.Lossless {
		command = append(command, "--lossless")
	}

	if options.CloseInputOnEOF {
		command = append(command, "--close-input-on-eof")
	}

	return runtime.executor.Exec(ctx, target, command, input, output, errorOutput, false)
}

// Logs streams a process transcript to output. Errors of the bridge itself
// arrive on errorOutput.
func (runtime *KubeRuntime) Logs(ctx context.Context, target processwire.Target, id string, output, errorOutput io.Writer) error {
	return runtime.executor.Exec(ctx, target, bridgeCommand(target, "logs", id), nil, output, errorOutput, false)
}

func (runtime *KubeRuntime) Resize(ctx context.Context, target processwire.Target, id string, clientID string, rows uint16, columns uint16) error {
	command := append(bridgeCommand(target, "resize", id), runtimeClientIDFlag, clientID, "--rows", strconv.FormatUint(uint64(rows), 10), "--columns", strconv.FormatUint(uint64(columns), 10))
	return runtime.executor.Exec(ctx, target, command, nil, io.Discard, io.Discard, false)
}

func bridgeCommand(target processwire.Target, arguments ...string) []string {
	executable := target.Executable
	if executable == "" {
		executable = runtimeBridgeCommand
	}

	endpoint := target.Endpoint
	if endpoint == "" {
		endpoint = DefaultSocketPath
	}

	command := []string{executable, runtimeProcessGroup}
	command = append(command, arguments...)

	return append(command, runtimeSocketFlag, endpoint)
}

// List returns every process the target supervisor has recorded, newest first.
func (runtime *KubeRuntime) List(ctx context.Context, target processwire.Target) ([]processwire.HistoryEntry, error) {
	stdout := new(bytes.Buffer)

	stderr := new(bytes.Buffer)

	err := runtime.executor.Exec(ctx, target, bridgeCommand(target, "list"), nil, stdout, stderr, false)
	if err != nil {
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return nil, fmt.Errorf("exec rc-kube bridge: %w: %s", err, message)
		}

		return nil, fmt.Errorf("exec rc-kube bridge: %w", err)
	}

	entries := make([]processwire.HistoryEntry, 0)

	err = json.NewDecoder(stdout).Decode(&entries)
	if err != nil {
		return nil, fmt.Errorf("decode rc-kube process history: %w", err)
	}

	return entries, nil
}

// PruneHistory applies a retention policy to the target supervisor's finished
// process records.
func (runtime *KubeRuntime) PruneHistory(ctx context.Context, target processwire.Target, policy processwire.HistoryPolicy) error {
	command := bridgeCommand(target, "prune-history",
		"--ttl-after-finished", policy.TTLAfterFinished.String(),
		"--max-entries", strconv.Itoa(policy.MaxEntries),
		"--transcript-ttl", policy.TranscriptTTL.String(),
	)
	_, err := runtime.stateCommand(ctx, target, command, nil)

	return err
}

// LastActivity reads the activity the target supervisor recorded. A
// supervisor without the activity command returns processwire.ErrActivityUnsupported.
func (runtime *KubeRuntime) LastActivity(ctx context.Context, target processwire.Target) (processwire.Activity, error) {
	stdout := new(bytes.Buffer)

	stderr := new(bytes.Buffer)

	err := runtime.executor.Exec(ctx, target, bridgeCommand(target, "activity"), nil, stdout, stderr, false)
	if err != nil {
		message := strings.TrimSpace(stderr.String())
		if strings.Contains(message, `unknown command "activity"`) || strings.Contains(message, "unknown action") {
			return processwire.Activity{}, processwire.ErrActivityUnsupported
		}

		if message != "" {
			return processwire.Activity{}, fmt.Errorf("exec rc-kube bridge: %w: %s", err, message)
		}

		return processwire.Activity{}, fmt.Errorf("exec rc-kube bridge: %w", err)
	}

	activity := processwire.Activity{}

	err = json.NewDecoder(stdout).Decode(&activity)
	if err != nil {
		return processwire.Activity{}, fmt.Errorf("decode rc-kube activity: %w", err)
	}

	return activity, nil
}

// CopyFrom streams path in the target runtime to output as a tar stream.
// A relative path is resolved against the runtime's Workspace directory.
func (runtime *KubeRuntime) CopyFrom(ctx context.Context, target processwire.Target, path string, output io.Writer) error {
	return runtime.copy(ctx, target, "copy-from", path, nil, output)
}

// CopyTo unpacks a tar stream from input at path in the target runtime.
func (runtime *KubeRuntime) CopyTo(ctx context.Context, target processwire.Target, path string, input io.Reader) error {
	return runtime.copy(ctx, target, "copy-to", path, input, io.Discard)
}

func (runtime *KubeRuntime) stateCommand(ctx context.Context, target processwire.Target, command []string, input io.Reader) (processwire.State, error) {
	stdout := new(bytes.Buffer)

	stderr := new(bytes.Buffer)

	err := runtime.executor.Exec(ctx, target, command, input, stdout, stderr, false)
	if err != nil {
		message := strings.TrimSpace(stderr.String())
		if strings.Contains(message, processwire.ErrNotFound.Error()) {
			return processwire.State{}, fmt.Errorf("%w: %s", processwire.ErrNotFound, message)
		}

		if message != "" {
			return processwire.State{}, fmt.Errorf("exec rc-kube bridge: %w: %s", err, message)
		}

		return processwire.State{}, fmt.Errorf("exec rc-kube bridge: %w", err)
	}

	state := processwire.State{}

	err = json.NewDecoder(stdout).Decode(&state)
	if err != nil {
		if errors.Is(err, io.EOF) {
			return processwire.State{}, errors.New("rc-kube bridge returned no process state")
		}

		return processwire.State{}, fmt.Errorf("decode rc-kube process state: %w", err)
	}

	return state, nil
}

func (runtime *KubeRuntime) copy(ctx context.Context, target processwire.Target, action, path string, input io.Reader, output io.Writer) error {
	executable := target.Executable
	if executable == "" {
		executable = runtimeBridgeCommand
	}

	stderr := new(bytes.Buffer)

	err := runtime.executor.Exec(ctx, target, []string{executable, action, path}, input, output, stderr, false)
	if err != nil {
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return fmt.Errorf("%s %s: %w: %s", action, path, err, message)
		}

		return fmt.Errorf("%s %s: %w", action, path, err)
	}

	return nil
}

// KubernetesPodExecutor implements PodExecutor with client-go WebSocket exec
// and automatic SPDY fallback.
type KubernetesPodExecutor struct {
	config    *rest.Config
	clientset kubernetes.Interface
}

func NewKubernetesPodExecutor(config *rest.Config) (*KubernetesPodExecutor, error) {
	clientset, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("create Kubernetes clientset for Pod exec: %w", err)
	}

	return &KubernetesPodExecutor{
		config:    rest.CopyConfig(config),
		clientset: clientset,
	}, nil
}

func (executor *KubernetesPodExecutor) Exec(ctx context.Context, target processwire.Target, command []string, input io.Reader, output io.Writer, errorOutput io.Writer, terminal bool) error {
	request := executor.clientset.CoreV1().RESTClient().Post().
		Resource("pods").
		Name(target.Pod).
		Namespace(target.Namespace).
		SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Container: target.Container,
			Command:   command,
			Stdin:     input != nil,
			Stdout:    output != nil,
			Stderr:    errorOutput != nil,
			TTY:       terminal,
		}, scheme.ParameterCodec)

	wsStream, err := remotecommand.NewWebSocketExecutor(executor.config, http.MethodGet, request.URL().String())
	if err != nil {
		return fmt.Errorf("create Pod WebSocket exec stream: %w", err)
	}

	spdyStream, err := remotecommand.NewSPDYExecutor(executor.config, http.MethodPost, request.URL())
	if err != nil {
		return fmt.Errorf("create Pod SPDY exec stream: %w", err)
	}

	stream, err := remotecommand.NewFallbackExecutor(wsStream, spdyStream, func(err error) bool {
		return httpstream.IsUpgradeFailure(err) || httpstream.IsHTTPSProxyError(err)
	})
	if err != nil {
		return fmt.Errorf("create Pod fallback exec stream: %w", err)
	}

	err = stream.StreamWithContext(ctx, remotecommand.StreamOptions{
		Stdin:  input,
		Stdout: output,
		Stderr: errorOutput,
		Tty:    terminal,
	})
	if err != nil {
		return fmt.Errorf("stream Pod exec: %w", err)
	}

	return nil
}
