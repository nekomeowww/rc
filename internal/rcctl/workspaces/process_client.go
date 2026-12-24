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
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"golang.org/x/term"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/k8s/podexec"
	workspacesmodel "github.com/nekomeowww/rc/internal/models/workspaces"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

// envSecretConsumer is the metadata.LabelSecretConsumer value of a
// WorkspaceExec environment Secret, registered in apis/metadata/configs.yaml.
const envSecretConsumer = "workspaceexec"

const WorkspaceHomePath = "/home/agent"

type ProcessStartRequest struct {
	Namespace        string
	Target           workspacesv1alpha1.WorkspaceExecTargetReference
	Command          []string
	WorkingDirectory string
	TTY              bool
	Stdin            bool
	AgentType        string
	AgentCredential  string
	Credentials      []string
	Environment      map[string]string
	NamePrefix       string
}

type ProcessClient struct {
	Kube          client.Client
	Runtime       *podexec.KubeRuntime
	Config        *rest.Config
	NameGenerator func(string) string
}

type ProcessExitError struct {
	Process string
	Code    int32
}

func (err *ProcessExitError) Error() string {
	return fmt.Sprintf("WorkspaceExec %s exited with status %d", err.Process, err.Code)
}

func (err *ProcessExitError) ExitCode() int {
	return int(err.Code)
}

type ProcessTerminationError struct {
	Process string
	Phase   workspacesv1alpha1.WorkspaceExecPhase
	Reason  string
}

func (err *ProcessTerminationError) Error() string {
	if err.Reason != "" {
		return fmt.Sprintf("WorkspaceExec %s ended in phase %s: %s", err.Process, err.Phase, err.Reason)
	}

	return fmt.Sprintf("WorkspaceExec %s ended in phase %s", err.Process, err.Phase)
}

func (err *ProcessTerminationError) ExitCode() int { return 1 }

// ResultError translates every non-success terminal state into a CLI error.
// RuntimeResult asks the original runtime's supervisor for a finished
// process's result error. known is false while the supervisor reports no final
// state, or cannot be reached; callers then wait for the record.
// The supervisor knows the exit as soon as it happens, while the record waits
// for the controller's next observation.
func (processes *ProcessClient) RuntimeResult(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec) (bool, error) {
	pod := new(corev1.Pod)

	err := processes.Kube.Get(ctx, client.ObjectKey{Namespace: process.Namespace, Name: process.Status.RuntimePodName}, pod)
	if err != nil || string(pod.UID) != process.Status.RuntimePodUID {
		return false, nil //nolint:nilerr // unreachable Pod means runtime result is not yet known
	}

	platform, err := rcplatform.FromPod(pod)
	if err != nil {
		return false, nil //nolint:nilerr // unreadable Pod platform falls back to controller record
	}

	state, err := processes.Runtime.Inspect(ctx, platform.ProcessTarget(process.Namespace, pod.Name, "rc-kube"), process.Name)
	if err != nil {
		return false, nil //nolint:nilerr // unreachable supervisor falls back to controller record
	}

	switch state.Phase {
	case supervisorPhaseExited:
		if state.ExitCode != nil && *state.ExitCode == 0 {
			return true, nil
		}

		if state.ExitCode != nil {
			return true, &ProcessExitError{Process: process.Name, Code: *state.ExitCode}
		}

		return true, &ProcessTerminationError{Process: process.Name, Phase: workspacesv1alpha1.WorkspaceExecPhaseFailed, Reason: state.Reason}
	case supervisorPhaseStopped:
		return true, &ProcessTerminationError{Process: process.Name, Phase: workspacesv1alpha1.WorkspaceExecPhaseStopped, Reason: state.Reason}
	default:
		return false, nil
	}
}

func ResultError(process *workspacesv1alpha1.WorkspaceExec) error {
	if process.Status.Phase == workspacesv1alpha1.WorkspaceExecPhaseSucceeded {
		return nil
	}

	if process.Status.ExitCode != nil && *process.Status.ExitCode != 0 {
		return &ProcessExitError{Process: process.Name, Code: *process.Status.ExitCode}
	}

	return &ProcessTerminationError{Process: process.Name, Phase: process.Status.Phase, Reason: process.Status.TerminationReason}
}

func (processes *ProcessClient) Start(ctx context.Context, request ProcessStartRequest) (*workspacesv1alpha1.WorkspaceExec, error) {
	if len(request.Command) == 0 {
		return nil, errors.New("command is required")
	}

	prefix := request.NamePrefix
	if prefix == "" {
		prefix = AgentTypeForCommand(request.Command[0])
		if prefix == "" {
			prefix = "process"
		}
	}

	nameGenerator := processes.NameGenerator
	if nameGenerator == nil {
		nameGenerator = GenerateSortableName
	}

	name := nameGenerator(prefix)
	envSecretName := ""

	variables := make([]workspacesv1alpha1.ProcessEnvironmentVariable, 0, len(request.Environment))

	if len(request.Environment) > 0 {
		envSecretName = boundedDNSName(name + "-env")

		names := make([]string, 0, len(request.Environment))
		for variable := range request.Environment {
			names = append(names, variable)
		}

		slices.Sort(names)

		for _, variable := range names {
			variables = append(variables, workspacesv1alpha1.ProcessEnvironmentVariable{Name: variable, Key: variable})
		}
	}

	process := &workspacesv1alpha1.WorkspaceExec{
		Name: name, Namespace: request.Namespace,
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: request.Target, Command: append([]string(nil), request.Command...),
			WorkingDirectory: request.WorkingDirectory, TTY: request.TTY, Stdin: request.Stdin,
			DesiredState: workspacesv1alpha1.WorkspaceExecDesiredStateRunning,
			AgentType:    request.AgentType, Env: variables,
		},
	}
	if envSecretName != "" {
		process.Spec.EnvSecretRef = &workspacesv1alpha1.LocalReference{Name: envSecretName}
	}

	if request.AgentCredential != "" {
		process.Spec.AgentCredentialRef = &workspacesv1alpha1.LocalReference{Name: request.AgentCredential}
	}

	for _, credential := range request.Credentials {
		process.Spec.CredentialRefs = append(process.Spec.CredentialRefs, workspacesv1alpha1.LocalReference{Name: credential})
	}

	owner, err := processes.processOwner(ctx, request.Namespace, request.Target)
	if err != nil {
		return nil, err
	}
	// This reference pins the chosen owner UID for name-reuse safety. It is a
	// cleanup edge, not admission: the controller must still cross the fence.
	err = controllerutil.SetControllerReference(owner, process, processes.Kube.Scheme())
	if err != nil {
		return nil, fmt.Errorf("set process target owner on WorkspaceExec: %w", err)
	}

	err = processes.Kube.Create(ctx, process)
	if err != nil {
		return nil, fmt.Errorf("create WorkspaceExec: %w", err)
	}

	if envSecretName != "" {
		data := make(map[string][]byte, len(request.Environment))
		for variable, value := range request.Environment {
			data[variable] = []byte(value)
		}

		secret := &corev1.Secret{
			Name: envSecretName, Namespace: request.Namespace,
			// The WorkspaceExec controller deletes this Secret through its
			// cache, which may hold only labeled Secrets.
			Labels: map[string]string{
				metadata.LabelSecretConsumer: envSecretConsumer,
			},
			Immutable: boolValuePointer(true),
			Data:      data,
		}

		err := controllerutil.SetControllerReference(process, secret, processes.Kube.Scheme())
		if err != nil {
			return nil, fmt.Errorf("set WorkspaceExec owner on environment Secret: %w", err)
		}

		err = processes.Kube.Create(ctx, secret)
		if err != nil {
			return nil, fmt.Errorf("create WorkspaceExec environment Secret: %w", err)
		}
	}

	return process, nil
}

// Logs streams a process transcript. A running original runtime serves it and
// its result is final: falling back after a partial read would repeat output.
// The offline reader serves only a runtime that is gone.
func (processes *ProcessClient) Logs(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec, output, errorOutput io.Writer) error {
	if process.Status.RuntimePodName != "" {
		pod := new(corev1.Pod)

		key := types.NamespacedName{Name: process.Status.RuntimePodName, Namespace: process.Namespace}

		err := processes.Kube.Get(ctx, key, pod)
		if err == nil && string(pod.UID) == process.Status.RuntimePodUID {
			platform, platformErr := rcplatform.FromPod(pod)
			if platformErr != nil {
				return fmt.Errorf("resolve log runtime platform: %w", platformErr)
			}

			target := platform.ProcessTarget(process.Namespace, pod.Name, "rc-kube")

			return processes.Runtime.Logs(ctx, target, process.Name, output, errorOutput)
		}
	}

	volume, err := ResolveTranscriptVolume(ctx, processes.Kube, process)
	if err != nil {
		return err
	}

	if volume.Runtime.OS() == rcplatform.Darwin {
		return errors.New("darwin process logs require the Workspace runtime Pod to be running")
	}

	if volume.Runtime.IsHyperVVM() {
		return errors.New("hyper-v VM process logs require the Workspace runtime Pod to be running")
	}

	if processes.Config == nil {
		return errors.New("kubernetes REST config is required for suspended transcript reads")
	}

	helperName := boundedDNSName(process.Name + "-logs")

	helper, err := volume.Runtime.TranscriptReaderPod(rcplatform.TranscriptPodIntent{
		Metadata: metav1.ObjectMeta{Name: helperName, Namespace: process.Namespace},
		Image:    volume.Image, HomeClaim: volume.Claim, ProcessID: process.Name,
	})
	if err != nil {
		return fmt.Errorf("build WorkspaceExec log helper Pod: %w", err)
	}

	err = controllerutil.SetControllerReference(process, helper, processes.Kube.Scheme())
	if err != nil {
		return fmt.Errorf("set WorkspaceExec owner on log helper Pod: %w", err)
	}

	err = processes.Kube.Create(ctx, helper)
	if err != nil {
		return fmt.Errorf("create WorkspaceExec log helper Pod: %w", err)
	}

	defer func() { _ = processes.Kube.Delete(context.Background(), helper) }()

	err = wait.PollUntilContextCancel(ctx, 300*time.Millisecond, true, func(ctx context.Context) (bool, error) {
		current := new(corev1.Pod)

		err := processes.Kube.Get(ctx, client.ObjectKeyFromObject(helper), current)
		if err != nil {
			return false, fmt.Errorf("get: %w", err)
		}

		return current.Status.Phase == corev1.PodRunning || current.Status.Phase == corev1.PodSucceeded || current.Status.Phase == corev1.PodFailed, nil
	})
	if err != nil {
		return fmt.Errorf("wait for WorkspaceExec log helper Pod: %w", err)
	}

	clientset, err := kubernetes.NewForConfig(processes.Config)
	if err != nil {
		return fmt.Errorf("create Kubernetes clientset for logs: %w", err)
	}

	stream, err := clientset.CoreV1().Pods(process.Namespace).GetLogs(helper.Name, &corev1.PodLogOptions{Container: "reader"}).Stream(ctx)
	if err != nil {
		return fmt.Errorf("stream WorkspaceExec log helper output: %w", err)
	}

	defer func() { _ = stream.Close() }()

	_, err = io.Copy(output, stream)
	if err != nil {
		return fmt.Errorf("copy: %w", err)
	}

	return nil
}

func (processes *ProcessClient) WaitUntilAttachable(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec) (*workspacesv1alpha1.WorkspaceExec, error) {
	// A process usually starts within a second; poll quickly while it does.
	return processes.waitEvery(ctx, process, startupPollInterval, func(current *workspacesv1alpha1.WorkspaceExec) (bool, error) {
		if current.Status.Phase == workspacesv1alpha1.WorkspaceExecPhaseRunning {
			return true, nil
		}

		if current.Status.Phase.Terminal() {
			return true, nil
		}

		return false, nil
	})
}

func (processes *ProcessClient) WaitUntilTerminal(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec) (*workspacesv1alpha1.WorkspaceExec, error) {
	return processes.wait(ctx, process, func(current *workspacesv1alpha1.WorkspaceExec) (bool, error) {
		return current.Status.Phase.Terminal(), nil
	})
}

func (processes *ProcessClient) Resolve(ctx context.Context, namespace string, idOrPrefix string) (*workspacesv1alpha1.WorkspaceExec, error) {
	exact := new(workspacesv1alpha1.WorkspaceExec)

	err := processes.Kube.Get(ctx, types.NamespacedName{Name: idOrPrefix, Namespace: namespace}, exact)
	if err == nil {
		return exact, nil
	} else if !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("get WorkspaceExec %q: %w", idOrPrefix, err)
	}

	list := new(workspacesv1alpha1.WorkspaceExecList)

	err = processes.Kube.List(ctx, list, client.InNamespace(namespace))
	if err != nil {
		return nil, fmt.Errorf("list WorkspaceExecs: %w", err)
	}

	matches := make([]*workspacesv1alpha1.WorkspaceExec, 0, 1)

	for index := range list.Items {
		if strings.HasPrefix(list.Items[index].Name, idOrPrefix) {
			matches = append(matches, &list.Items[index])
		}
	}

	if len(matches) == 0 {
		return nil, fmt.Errorf("%w: %q in namespace %q", ErrProcessRecordNotFound, idOrPrefix, namespace)
	}

	if len(matches) > 1 {
		return nil, fmt.Errorf("process prefix %q is ambiguous", idOrPrefix)
	}

	return matches[0], nil
}

func (processes *ProcessClient) Attach(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec, streams AttachStreams) error {
	if process.Status.RuntimePodName == "" {
		return fmt.Errorf("process %s has no runtime Pod", process.Name)
	}

	pod := new(corev1.Pod)

	err := processes.Kube.Get(ctx, client.ObjectKey{Namespace: process.Namespace, Name: process.Status.RuntimePodName}, pod)
	if err != nil {
		return fmt.Errorf("get attach runtime Pod: %w", err)
	}

	if string(pod.UID) != process.Status.RuntimePodUID {
		return errors.New("original runtime Pod was replaced")
	}

	platform, err := rcplatform.FromPod(pod)
	if err != nil {
		return fmt.Errorf("resolve attach runtime platform: %w", err)
	}

	target := platform.ProcessTarget(process.Namespace, pod.Name, "rc-kube")
	clientID := GenerateSortableName("terminal")

	rows, columns, cleanup, err := processes.prepareLocalTerminal(ctx, target, process, clientID, streams.Input)
	if err != nil {
		return err
	}

	defer cleanup()

	resumeReporter := processes.emitOSC7577Resume(process, streams)

	err = processes.Runtime.Attach(ctx, target, process.Name, clientID, streams.Input, streams.Output, streams.ErrorOutput, processruntime.AttachOptions{
		Rows:            rows,
		Columns:         columns,
		Lossless:        streams.Lossless && !process.Spec.TTY,
		CloseInputOnEOF: streams.CloseInputOnEOF && !process.Spec.TTY,
	})
	if err != nil {
		return err
	}

	_ = resumeReporter.Clear(streams.Output)

	return nil
}

func (processes *ProcessClient) Stop(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec) error {
	current := new(workspacesv1alpha1.WorkspaceExec)

	err := processes.Kube.Get(ctx, client.ObjectKeyFromObject(process), current)
	if err != nil {
		return fmt.Errorf("re-fetch WorkspaceExec before stop: %w", err)
	}

	current.Spec.DesiredState = workspacesv1alpha1.WorkspaceExecDesiredStateStopped

	err = processes.Kube.Update(ctx, current)
	if err != nil {
		return fmt.Errorf("request WorkspaceExec stop: %w", err)
	}

	return nil
}

func (processes *ProcessClient) processOwner(ctx context.Context, namespace string, target workspacesv1alpha1.WorkspaceExecTargetReference) (client.Object, error) {
	key := client.ObjectKey{Name: target.Name, Namespace: namespace}

	switch target.Kind {
	case workspacesv1alpha1.WorkspaceExecTargetWorkspace:
		workspace := new(workspacesv1alpha1.Workspace)

		err := processes.Kube.Get(ctx, key, workspace)
		if err != nil {
			return nil, fmt.Errorf("get WorkspaceExec Workspace owner: %w", err)
		}

		err = workspacesmodel.CheckAdmission(workspace)
		if err != nil {
			return nil, err
		}

		return workspace, nil
	case workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment:
		environment := new(workspacesv1alpha1.WorkspaceEnvironment)

		err := processes.Kube.Get(ctx, key, environment)
		if err != nil {
			return nil, fmt.Errorf("get WorkspaceExec WorkspaceEnvironment owner: %w", err)
		}

		if !environment.DeletionTimestamp.IsZero() {
			return nil, fmt.Errorf("WorkspaceEnvironment %q is deleting", environment.Name)
		}

		return environment, nil
	default:
		return nil, fmt.Errorf("unsupported WorkspaceExec target kind %s", target.Kind)
	}
}

const (
	pollInterval = 300 * time.Millisecond
	// startupPollInterval applies for startupPollWindow, then pollInterval.
	startupPollInterval = 50 * time.Millisecond
	startupPollWindow   = 2 * time.Second
)

func (processes *ProcessClient) wait(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec, done func(*workspacesv1alpha1.WorkspaceExec) (bool, error)) (*workspacesv1alpha1.WorkspaceExec, error) {
	return processes.waitEvery(ctx, process, pollInterval, done)
}

// waitEvery polls at interval; a startup interval relaxes to pollInterval
// after startupPollWindow.
// waitEvery checks at interval until done, relaxing a faster startup interval
// to pollInterval after startupPollWindow.
func (processes *ProcessClient) waitEvery(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec, interval time.Duration, done func(*workspacesv1alpha1.WorkspaceExec) (bool, error)) (*workspacesv1alpha1.WorkspaceExec, error) {
	started := time.Now()

	for {
		current := new(workspacesv1alpha1.WorkspaceExec)

		err := processes.Kube.Get(ctx, client.ObjectKeyFromObject(process), current)
		if err != nil {
			return nil, fmt.Errorf("get WorkspaceExec: %w", err)
		}

		complete, err := done(current)
		if err != nil {
			return nil, err
		}

		if complete {
			return current, nil
		}

		delay := interval
		if time.Since(started) > startupPollWindow {
			delay = max(interval, pollInterval)
		}

		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("wait for process: %w", ctx.Err())
		case <-time.After(delay):
		}
	}
}

// ErrProcessRecordNotFound reports that no WorkspaceExec matches an ID. The
// process may still exist in its supervisor's history.
var ErrProcessRecordNotFound = errors.New("process record not found")

// AttachStreams connects a caller to a process. ErrorOutput receives errors of
// the connection itself, never process output.
type AttachStreams struct {
	Input       io.Reader
	Output      io.Writer
	ErrorOutput io.Writer
	// Lossless makes the process wait for this caller instead of dropping it,
	// for callers that consume the output, such as a pipe.
	Lossless bool
	// CloseInputOnEOF closes the process's input when Input ends.
	CloseInputOnEOF bool
	// ResumeCommand is an optional argv reported via OSC 7577 while attached
	// to a local TTY. When empty, Attach defaults to rcctl attach <process>.
	ResumeCommand []string
}

func (processes *ProcessClient) emitOSC7577Resume(process *workspacesv1alpha1.WorkspaceExec, streams AttachStreams) *OSC7577Reporter {
	if !process.Spec.TTY || !isTerminalReader(streams.Input) || !isTerminalWriter(streams.Output) {
		return nil
	}

	reporter := NewOSC7577ReporterFromEnv()
	if reporter == nil {
		return nil
	}

	argv := streams.ResumeCommand
	if len(argv) == 0 {
		var connectionArgs []string
		if process.Namespace != "" {
			connectionArgs = []string{
				"-n",
				process.Namespace,
			}
		}

		argv = BuildAttachResumeCommand(connectionArgs, process.Name)
	}

	cwd := ""

	workingDirectory, err := os.Getwd()
	if err == nil && isAbsoluteOSC7577Path(workingDirectory) && isValidOSC7577Text(workingDirectory) {
		cwd = workingDirectory
	}

	// Program resumption is a terminal hint; ignore reporting errors so attach
	// is never disrupted by unreportable arguments or terminal write errors.
	err = reporter.Report(streams.Output, argv, cwd)
	if err != nil {
		return nil
	}

	return reporter
}

func isTerminalReader(r io.Reader) bool {
	file, ok := r.(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
}

func isTerminalWriter(w io.Writer) bool {
	file, ok := w.(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
}

func (processes *ProcessClient) prepareLocalTerminal(ctx context.Context, target processruntime.Target, process *workspacesv1alpha1.WorkspaceExec, clientID string, input io.Reader) (uint16, uint16, func(), error) {
	inputFile, ok := input.(*os.File)
	if !process.Spec.TTY || !ok || !term.IsTerminal(int(inputFile.Fd())) {
		return 0, 0, func() {}, nil
	}

	columns, rows, err := term.GetSize(int(inputFile.Fd()))
	if err != nil {
		return 0, 0, nil, fmt.Errorf("read local terminal size: %w", err)
	}

	state, err := term.MakeRaw(int(inputFile.Fd()))
	if err != nil {
		return 0, 0, nil, fmt.Errorf("put local terminal in raw mode: %w", err)
	}

	resize := func() {
		currentColumns, currentRows, sizeErr := term.GetSize(int(inputFile.Fd()))
		if sizeErr == nil && currentColumns > 0 && currentRows > 0 {
			_ = processes.Runtime.Resize(ctx, target, process.Name, clientID, uint16(currentRows), uint16(currentColumns))
		}
	}
	resizeSignals := make(chan os.Signal, 1)
	stopResize := make(chan struct{})
	resizeDone := make(chan struct{})
	stopResizeNotifications := subscribeTerminalResize(resizeSignals)

	go func() {
		defer close(resizeDone)

		for {
			select {
			case <-ctx.Done():
				return
			case <-stopResize:
				return
			case <-resizeSignals:
				resize()
			}
		}
	}()

	return uint16(rows), uint16(columns), func() {
		stopResizeNotifications()
		close(stopResize)
		<-resizeDone

		_ = term.Restore(int(inputFile.Fd()), state)
	}, nil
}

func AgentTypeForCommand(command string) string {
	name := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(command), `\`, "/"))
	if slash := strings.LastIndex(name, "/"); slash >= 0 {
		name = name[slash+1:]
	}

	name = strings.TrimSuffix(strings.TrimSuffix(name, ".exe"), ".cmd")
	switch name {
	case "codex", "claude", "opencode", "gemini", "orca":
		return name
	default:
		return ""
	}
}

func boolValuePointer(value bool) *bool {
	return &value
}
