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

package environments

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/samber/lo"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/term"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/rcctl/command"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
	"github.com/nekomeowww/rc/internal/rcctl/progress"
	workspaceservice "github.com/nekomeowww/rc/internal/rcctl/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

type createOptions struct {
	placement    command.PlacementOptions
	labels       command.LabelOptions
	image        string
	storageClass string
	volumeMode   string
	size         string
	idleTimeout  time.Duration
	wait         bool
	scope        string
	pathPrepend  []string
	shellHooks   []string
}

type processOptions struct {
	agentCredential  string
	credentials      []string
	environment      []string
	environmentFiles []string
	noPassthrough    bool
	cwd              string
}

// Register attaches Workspace Environment commands to rcctl.
func Register(root *cobra.Command, kubeconfigFlags *kubeconfig.Flags) {
	root.AddCommand(NewCommand(kubeconfigFlags))
}

func NewCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	root := &cobra.Command{Use: "env", Aliases: []string{"environment", "environments"}, Short: "Manage reusable Workspace Environments", GroupID: command.EnvironmentsGroup}
	root.AddCommand(
		newCreateCommand(kubeconfigFlags),
		newListCommand(kubeconfigFlags),
		newGetCommand(kubeconfigFlags),
		newShowCommand(kubeconfigFlags),
		newEditCommand(kubeconfigFlags),
		newExecCommand(kubeconfigFlags),
		newCommitCommand(kubeconfigFlags),
		newBuildCommand(kubeconfigFlags),
		newLogsCommand(kubeconfigFlags),
		newStopCommand(kubeconfigFlags),
		newDeleteCommand(kubeconfigFlags),
		newDefaultCommand(kubeconfigFlags),
	)
	markRequiredFlags(root)

	return root
}

// markRequiredFlags ends the usage of every flag that a command of root
// requires with "(required)", which cobra's help does not show.
func markRequiredFlags(root *cobra.Command) {
	for _, child := range root.Commands() {
		child.Flags().VisitAll(func(flag *pflag.Flag) {
			if _, required := flag.Annotations[cobra.BashCompOneRequiredFlag]; required && !strings.HasSuffix(flag.Usage, "(required)") {
				flag.Usage += " (required)"
			}
		})
	}
}

func newCreateCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	options := new(createOptions)
	cmd := &cobra.Command{
		Use: "create NAME", Short: "Create a reusable Environment current volume", Args: cobra.ExactArgs(1),
		Long: "Create a WorkspaceEnvironment. Without --image, the controller's runner image for the Environment's OS is used. " +
			"Without --storage-class, it uses the cluster's default StorageClass when a CSI driver provisions it, so it can " +
			"clone volumes, and otherwise fails naming the StorageClasses that can.",
		RunE: func(cmd *cobra.Command, args []string) error {
			_, _, err := options.placement.Resolve()
			if err != nil {
				return err
			}

			_, err = options.labels.Resolve()
			if err != nil {
				return err
			}

			_, err = parseEnvironmentVolumeMode(options.volumeMode)
			if err != nil {
				return err
			}

			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			environment, err := createEnvironment(cmd.Context(), clusterClient.Kube, clusterClient.Kubernetes, client.ObjectKey{Name: args[0], Namespace: namespace}, *options, cmd.ErrOrStderr())
			if err != nil || !options.wait {
				return err
			}

			indicator := progress.Start(cmd.ErrOrStderr(), "preparing Environment...")
			defer indicator.Stop()

			return waitEnvironmentReady(cmd.Context(), clusterClient.Kube, environment)
		},
	}
	options.placement.AddFlags(cmd.Flags())
	options.labels.AddFlags(cmd.Flags())
	cmd.Flags().StringVar(&options.image, "image", "", "Workspace runner image; defaults to the controller's runner image for the OS")
	cmd.Flags().StringVar(&options.storageClass, "storage-class", "", "Clone-capable StorageClass; defaults to the cluster's default when it can clone")
	cmd.Flags().StringVar(&options.volumeMode, "volume-mode", "", "Environment volume mode: Filesystem or Block (defaults to cluster policy)")
	cmd.Flags().StringVar(&options.size, "size", "20Gi", "Environment home volume size")
	cmd.Flags().DurationVar(&options.idleTimeout, "editor-idle-timeout", 10*time.Minute, "Idle editor suspension timeout; zero disables")
	cmd.Flags().BoolVar(&options.wait, "wait", true, "Wait for current Environment revision")
	cmd.Flags().StringVar(&options.scope, "scope", string(workspacesv1alpha1.EnvironmentScopeHome), "Home provides a Workspace's image and home; Prefix keeps its writes under /opt/rc/envs/NAME")
	cmd.Flags().StringArrayVar(&options.pathPrepend, "path-prepend", nil, "Directory to put in front of PATH on activation; repeat")
	cmd.Flags().StringArrayVar(&options.shellHooks, "shell-hook", nil, "NAME=FILE: shell script that activation sources, read from FILE; repeat")

	return cmd
}

// createEnvironment creates the environment at key from options. It
// defaults the StorageClass when options leave it empty, saying so on
// status.
func createEnvironment(
	ctx context.Context,
	kube client.Client,
	clientset kubernetes.Interface,
	key client.ObjectKey,
	options createOptions,
	status io.Writer,
) (*workspacesv1alpha1.WorkspaceEnvironment, error) {
	osName, tolerations, err := options.placement.Resolve()
	if err != nil {
		return nil, err
	}

	labels, err := options.labels.Resolve()
	if err != nil {
		return nil, err
	}

	size, err := command.ParsePositiveSize(options.size)
	if err != nil {
		return nil, fmt.Errorf("parse --size: %w", err)
	}

	volumeMode, err := parseEnvironmentVolumeMode(options.volumeMode)
	if err != nil {
		return nil, err
	}

	scope := workspacesv1alpha1.EnvironmentScope(options.scope)
	if scope != workspacesv1alpha1.EnvironmentScopeHome && scope != workspacesv1alpha1.EnvironmentScopePrefix {
		return nil, fmt.Errorf("--scope must be Home or Prefix, not %q", options.scope)
	}

	shellHooks, err := readShellHooks(options.shellHooks)
	if err != nil {
		return nil, err
	}

	storageClass := options.storageClass
	if storageClass == "" {
		storageClass, err = resolveDefaultStorageClass(ctx, clientset)
		if err != nil {
			return nil, err
		}

		_, err := fmt.Fprintf(status, "Using StorageClass %s, the cluster's default\n", storageClass)
		if err != nil {
			return nil, fmt.Errorf("fprintf: %w", err)
		}
	}

	environment := &workspacesv1alpha1.WorkspaceEnvironment{
		Name:      key.Name,
		Namespace: key.Namespace,
		Labels:    labels,
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			OS: osName, NodeSelector: options.placement.NodeSelector, Tolerations: tolerations,
			Image: options.image,
			Storage: workspacesv1alpha1.PersistentStorageSpec{
				StorageClassName: storageClass,
				Size:             size,
				VolumeMode:       volumeMode,
			},
			Scope:       scope,
			PathPrepend: options.pathPrepend,
			ShellHooks:  shellHooks,
		},
	}
	if options.idleTimeout >= 0 {
		environment.Spec.EditorIdleTimeout = &metav1.Duration{Duration: options.idleTimeout}
	}

	err = volumeclaim.Preflight(ctx, kube, environment, volumeclaim.EnvironmentCurrent, 1)
	if err != nil {
		return nil, err
	}

	err = kube.Create(ctx, environment)
	if err != nil {
		return nil, fmt.Errorf("create WorkspaceEnvironment: %w", err)
	}

	_, err = fmt.Fprintf(status, "workspaceenvironment.workspaces.rc.ayaka.io/%s created\n", environment.Name)
	if err != nil {
		return nil, fmt.Errorf("fprintf: %w", err)
	}

	return environment, nil
}

func parseEnvironmentVolumeMode(raw string) (*corev1.PersistentVolumeMode, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}

	for _, allowed := range []corev1.PersistentVolumeMode{
		corev1.PersistentVolumeFilesystem,
		corev1.PersistentVolumeBlock,
	} {
		if strings.EqualFold(trimmed, string(allowed)) {
			mode := allowed
			return &mode, nil
		}
	}

	return nil, fmt.Errorf(
		"invalid --volume-mode %q: must be %s or %s",
		raw,
		corev1.PersistentVolumeFilesystem,
		corev1.PersistentVolumeBlock,
	)
}

// readShellHooks reads the NAME=FILE values of --shell-hook into inline
// hooks, in order.
func readShellHooks(values []string) ([]workspacesv1alpha1.EnvironmentShellHook, error) {
	hooks := make([]workspacesv1alpha1.EnvironmentShellHook, 0, len(values))
	for _, value := range values {
		name, path, found := strings.Cut(value, "=")
		if !found || name == "" || path == "" {
			return nil, fmt.Errorf("--shell-hook %q: use NAME=FILE", value)
		}

		if lo.ContainsBy(hooks, func(hook workspacesv1alpha1.EnvironmentShellHook) bool { return hook.Name == name }) {
			return nil, fmt.Errorf("shell hook %q is given twice", name)
		}

		script, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read shell hook %q: %w", name, err)
		}

		if len(script) == 0 {
			return nil, fmt.Errorf("shell hook %q: %s is empty", name, path)
		}

		hooks = append(hooks, workspacesv1alpha1.EnvironmentShellHook{
			Name:   name,
			Script: string(script),
		})
	}

	return hooks, nil
}

func newEditCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	options := new(processOptions)
	cmd := &cobra.Command{
		Use:   "edit [flags] NAME [--] [SHELL [ARG...]]",
		Short: "Open an interactive shell against Environment draft",
		Long: "Open an interactive shell against Environment draft, starting its editor Pod when it is not running. " +
			"The editor Pod snapshots the files of the session when it starts. " +
			"Run rcctl env commit NAME to review the files the session changed and commit the draft with the EnvSpec they propose.",
		// The shell's own options are not rcctl's; parseProcessArgs parses.
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			name, processCommand, err := parseProcessArgs(cmd, args)
			if err != nil || name == "" {
				return err
			}

			if len(processCommand) == 0 {
				processCommand = []string{"/bin/bash"}
			}

			return runEnvironmentProcess(cmd, kubeconfigFlags, name, processCommand, true, *options)
		},
	}
	addProcessFlags(cmd, options)

	return cmd
}

func newExecCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	options := new(processOptions)
	cmd := &cobra.Command{
		Use: "exec [flags] NAME [--] COMMAND [ARG...]", Short: "Run a non-terminal command against Environment draft",
		// The command's own options are not rcctl's; parseProcessArgs parses.
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			name, processCommand, err := parseProcessArgs(cmd, args)
			if err != nil || name == "" {
				return err
			}

			if len(processCommand) == 0 {
				return errors.New("command is required after workspace environment name")
			}

			return runEnvironmentProcess(cmd, kubeconfigFlags, name, processCommand, false, *options)
		},
	}
	addProcessFlags(cmd, options)

	return cmd
}

// parseProcessArgs splits the arguments of env exec and env edit into the
// Environment name and the command, and parses rcctl's flags, which may come
// before and after the name. The command starts at its first argument or
// after "--", and keeps every option it is given, such as --env, which
// interspersed flag parsing would take as rcctl's own. It returns an empty
// name after printing the help that -h or --help asked for.
func parseProcessArgs(cmd *cobra.Command, args []string) (string, []string, error) {
	var (
		flagArgs       []string
		name           string
		processCommand []string
	)

	for index := 0; index < len(args); index++ {
		arg := args[index]
		if arg == "--" {
			rest := args[index+1:]
			if name == "" && len(rest) > 0 {
				name, rest = rest[0], rest[1:]
			}

			processCommand = rest

			break
		}

		if !strings.HasPrefix(arg, "-") || arg == "-" {
			if name != "" {
				processCommand = args[index:]
				break
			}

			name = arg

			continue
		}

		flagArgs = append(flagArgs, arg)
		if strings.Contains(arg, "=") {
			continue
		}

		flagName := strings.TrimLeft(arg, "-")

		flag := cmd.Flags().Lookup(flagName)
		if flag == nil && len(flagName) == 1 {
			flag = cmd.Flags().ShorthandLookup(flagName)
		}

		if flag == nil {
			flag = cmd.InheritedFlags().Lookup(flagName)
		}

		if flag == nil && len(flagName) == 1 {
			flag = cmd.InheritedFlags().ShorthandLookup(flagName)
		}

		if flag != nil && flag.NoOptDefVal == "" && index+1 < len(args) {
			index++
			flagArgs = append(flagArgs, args[index])
		}
	}

	cmd.DisableFlagParsing = false

	err := cmd.ParseFlags(flagArgs)
	if err != nil {
		return "", nil, fmt.Errorf("parse flags: %w", err)
	}

	if help, _ := cmd.Flags().GetBool("help"); help {
		err = cmd.Help()
		if err != nil {
			return "", nil, fmt.Errorf("print help: %w", err)
		}

		return "", nil, nil
	}

	if name == "" {
		return "", nil, errors.New("an Environment name is required")
	}

	return name, processCommand, nil
}

func addProcessFlags(cmd *cobra.Command, options *processOptions) {
	cmd.Flags().StringVar(&options.agentCredential, "credential", "", "AgentCredential to expose for this edit operation")
	cmd.Flags().StringArrayVar(&options.credentials, "dangerously-include-credentials", nil, "Generic Credential to expose; repeat by name")
	cmd.Flags().StringArrayVar(&options.environment, "env", nil, "Explicit NAME or NAME=value; repeat")
	cmd.Flags().StringArrayVar(&options.environmentFiles, "env-file", nil, "Read environment values from a file; repeat")
	cmd.Flags().BoolVar(&options.noPassthrough, "no-env-passthrough", false, "Disable caller environment pass-through")
	cmd.Flags().StringVar(&options.cwd, "cwd", "", "Working directory")
}

func runEnvironmentProcess(cmd *cobra.Command, kubeconfigFlags *kubeconfig.Flags, name string, processCommand []string, tty bool, options processOptions) error {
	clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
	if err != nil {
		return err
	}

	environment := new(workspacesv1alpha1.WorkspaceEnvironment)

	err = clusterClient.Kube.Get(cmd.Context(), client.ObjectKey{Name: name, Namespace: namespace}, environment)
	if err != nil {
		return fmt.Errorf("get WorkspaceEnvironment: %w", err)
	}

	if !meta.IsStatusConditionTrue(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady) {
		return fmt.Errorf("workspace environment %q is not Ready", name)
	}

	files, err := workspaceservice.ReadEnvironmentFiles(options.environmentFiles)
	if err != nil {
		return err
	}

	values, err := workspaceservice.BuildProcessEnvironment(workspaceservice.EnvironmentOptions{
		Caller: os.Environ(), NoPassthrough: options.noPassthrough, Files: files, Explicit: options.environment, Lookup: os.LookupEnv,
	})
	if err != nil {
		return err
	}

	processClient := &workspaceservice.ProcessClient{
		Kube:    clusterClient.Kube,
		Runtime: clusterClient.Processes,
		Config:  clusterClient.Config,
	}
	request := workspaceservice.ProcessStartRequest{
		Namespace: namespace,
		Target: workspacesv1alpha1.WorkspaceExecTargetReference{
			Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
			Name: name,
		},
		Command:          processCommand,
		WorkingDirectory: options.cwd,
		TTY:              tty,
		Stdin:            true,
		AgentType:        workspaceservice.AgentTypeForCommand(processCommand[0]),
		AgentCredential:  options.agentCredential,
		Credentials:      options.credentials,
		Environment:      values,
	}
	streams := workspaceservice.AttachStreams{
		Input:           cmd.InOrStdin(),
		Output:          cmd.OutOrStdout(),
		ErrorOutput:     cmd.ErrOrStderr(),
		Lossless:        true,
		CloseInputOnEOF: true,
	}

	return runDraftProcess(cmd.Context(), processClient, request, streams)
}

// runDraftProcess starts request against an Environment draft, connects
// streams to it until it ends, and returns its result. It writes the
// WorkspaceExec name and its progress to streams.ErrorOutput.
func runDraftProcess(
	ctx context.Context,
	processClient *workspaceservice.ProcessClient,
	request workspaceservice.ProcessStartRequest,
	streams workspaceservice.AttachStreams,
) error {
	process, err := processClient.Start(ctx, request)
	if err != nil {
		return err
	}

	_, err = fmt.Fprintln(streams.ErrorOutput, process.Name)
	if err != nil {
		return fmt.Errorf("fprintln: %w", err)
	}

	indicator := progress.Start(streams.ErrorOutput, "starting WorkspaceExec...")
	ready, err := processClient.WaitUntilAttachable(ctx, process)

	indicator.Stop()

	if err != nil {
		return err
	}

	if ready.Status.Phase.Terminal() {
		err := processClient.Logs(ctx, ready, streams.Output, streams.ErrorOutput)
		if err != nil {
			return err
		}
	} else {
		err := processClient.Attach(ctx, ready, streams)
		if err != nil && ctx.Err() == nil {
			return err
		}
	}

	finished := ready
	if !ready.Status.Phase.Terminal() {
		finished, err = processClient.WaitUntilTerminal(ctx, process)
		if err != nil {
			return err
		}
	}

	return workspaceservice.ResultError(finished)
}

func newStopCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	return &cobra.Command{
		Use: "stop NAME", Short: "Stop an idle Environment editor without deleting draft", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			processes := new(workspacesv1alpha1.WorkspaceExecList)

			err = clusterClient.Kube.List(cmd.Context(), processes, client.InNamespace(namespace))
			if err != nil {
				return fmt.Errorf("list: %w", err)
			}

			for index := range processes.Items {
				process := &processes.Items[index]
				if process.Spec.TargetRef.Kind == workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment && process.Spec.TargetRef.Name == args[0] && !process.Status.Phase.Terminal() {
					return fmt.Errorf("workspace environment %q has active WorkspaceExec %q", args[0], process.Name)
				}
			}

			environment := new(workspacesv1alpha1.WorkspaceEnvironment)

			err = clusterClient.Kube.Get(cmd.Context(), client.ObjectKey{Name: args[0], Namespace: namespace}, environment)
			if err != nil {
				return fmt.Errorf("get: %w", err)
			}

			if environment.Status.EditorPodName == "" {
				return nil
			}

			pod := &corev1.Pod{Name: environment.Status.EditorPodName, Namespace: namespace}

			err = clusterClient.Kube.Delete(cmd.Context(), pod)
			if client.IgnoreNotFound(err) != nil {
				return fmt.Errorf("delete Environment editor Pod: %w", err)
			}

			return nil
		},
	}
}

// deleteOptions are the options of env delete.
type deleteOptions struct {
	yes         bool
	interactive bool
}

func newDeleteCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	options := new(deleteOptions)
	cmd := &cobra.Command{
		Use: "delete NAME", Short: "Delete a WorkspaceEnvironment and its current and draft volumes", Args: cobra.ExactArgs(1),
		Long: "Delete a WorkspaceEnvironment with its revisions, volumes, and draft. It asks first on a terminal; " +
			"without one it needs --yes.",
		RunE: func(cmd *cobra.Command, args []string) error {
			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			input, isFile := cmd.InOrStdin().(*os.File)
			options.interactive = isFile && term.IsTerminal(int(input.Fd()))

			return deleteEnvironment(cmd.Context(), clusterClient.Kube, client.ObjectKey{Name: args[0], Namespace: namespace}, *options, cmd.InOrStdin(), cmd.ErrOrStderr())
		},
	}
	cmd.Flags().BoolVarP(&options.yes, "yes", "y", false, "Delete without asking")

	return cmd
}

// deleteEnvironment deletes the environment at key after asking on a
// terminal, or with --yes.
func deleteEnvironment(ctx context.Context, kube client.Client, key client.ObjectKey, options deleteOptions, input io.Reader, status io.Writer) error {
	if !options.yes {
		if !options.interactive {
			return fmt.Errorf("refusing to delete WorkspaceEnvironment %q without confirmation: standard input is not a terminal; pass --yes", key.Name)
		}

		accepted, err := command.PromptConfirm(input, status, fmt.Sprintf("Delete WorkspaceEnvironment %s with its revisions and volumes? [y/N] ", key.Name))
		if err != nil || !accepted {
			return err
		}
	}

	environment := &workspacesv1alpha1.WorkspaceEnvironment{Name: key.Name, Namespace: key.Namespace}

	wrapErr := kube.Delete(ctx, environment)
	if wrapErr != nil {
		return fmt.Errorf("delete: %w", wrapErr)
	}

	return nil
}

func newDefaultCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	return command.NewDefaultCommand(kubeconfigFlags, "Set the XDG default Environment for the current context and namespace", func(defaults *workspaceservice.Defaults, name string) {
		defaults.Environment = name
	})
}

func waitEnvironmentReady(ctx context.Context, kubeClient client.Client, environment *workspacesv1alpha1.WorkspaceEnvironment) error {
	return command.WaitUntil(ctx, command.DefaultPollInterval, func(ctx context.Context) (bool, error) {
		current := new(workspacesv1alpha1.WorkspaceEnvironment)

		err := kubeClient.Get(ctx, client.ObjectKeyFromObject(environment), current)
		if err != nil {
			return false, fmt.Errorf("get: %w", err)
		}

		condition := meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady)

		return condition != nil && condition.Status == metav1.ConditionTrue, nil
	})
}
