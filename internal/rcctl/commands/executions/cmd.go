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

package executions

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/samber/lo"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/rcctl/cli"
	repositoryclient "github.com/nekomeowww/rc/internal/rcctl/client/repositories"
	workspaceclient "github.com/nekomeowww/rc/internal/rcctl/client/workspaces"
	"github.com/nekomeowww/rc/internal/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
	"github.com/nekomeowww/rc/internal/rcctl/progress"
	clioutput "github.com/nekomeowww/rc/pkg/output"
)

type runOptions struct {
	placement        cli.PlacementOptions
	runtimePod       cli.RuntimePodOptions
	workspace        string
	createWorkspace  bool
	remove           bool
	retain           bool
	lifecycle        cli.LifecycleOptions
	name             string
	interactive      bool
	tty              bool
	detach           bool
	environment      string
	repositories     []string
	worktrees        []string
	agentCredentials []string
	credentials      []string
	environmentVars  []string
	environmentFiles []string
	noPassthrough    bool
	cwd              string
	image            string
	storageClass     string
	size             string
	serviceAccount   string
	noServiceAccount bool
	gpu              cli.GPUOptions
	npmRegistry      string
}

type listOptions struct {
	workspace     string
	phase         string
	agent         string
	idPrefix      string
	allNamespaces bool
	all           bool
	output        clioutput.Options
}

// Register attaches execution commands directly to rcctl.
func Register(root *cobra.Command, kubeconfigFlags *kubeconfig.Flags) {
	commands := []*cobra.Command{
		newRunCommand(kubeconfigFlags, true), newRunCommand(kubeconfigFlags, false),
		newAttachCommand(kubeconfigFlags), newListCommand(kubeconfigFlags),
		newInspectCommand(kubeconfigFlags), newLogsCommand(kubeconfigFlags),
		newStopCommand(kubeconfigFlags), newRemoveCommand(kubeconfigFlags),
		newCopyCommand(kubeconfigFlags),
	}
	for _, cmd := range commands {
		cmd.GroupID = cli.ExecutionsGroup
		root.AddCommand(cmd)
	}
}

// newRunCommand routes run to a new Workspace and exec to an existing Workspace.
// Both use runProcess to create the execution and optionally attach its streams.
func newRunCommand(kubeconfigFlags *kubeconfig.Flags, createWorkspace bool) *cobra.Command {
	options := &runOptions{createWorkspace: createWorkspace}

	cmd := &cobra.Command{
		Use:   "run [flags] -- COMMAND [ARG...]",
		Short: "Run a command in a new Workspace (unnamed runs are temporary)",
		Long:  "Run a command in a new Workspace. Unnamed runs delete the Workspace and owned storage after all processes exit. Use --retain to keep it, or workspace create for a persistent development machine. Named runs retain by default. Use --rm to delete a named Workspace after execution.",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !createWorkspace {
				workspace, commandArgs, err := resolveExecArgs(cmd, args)
				if err != nil {
					return err
				}

				options.workspace = workspace
				args = commandArgs
			}

			return runProcess(cmd, kubeconfigFlags, args, *options)
		},
	}
	if !createWorkspace {
		cmd.Use = "exec [flags] WORKSPACE -- COMMAND [ARG...]"
		cmd.Short = "Run a command in an existing Workspace"
		cmd.Long = cmd.Short
		cmd.Args = cobra.MinimumNArgs(1)
	}

	addRunFlags(cmd, options)
	cmd.Flags().BoolVarP(&options.detach, "detach", "d", false, "Start without attaching")
	cmd.Flags().BoolVarP(&options.interactive, "interactive", "i", false, "Forward standard input to the process")
	cmd.Flags().BoolVarP(&options.tty, "tty", "t", false, "Allocate a terminal")
	cmd.Flags().SetInterspersed(false)

	return cmd
}

// resolveExecArgs parses rcctl exec arguments while keeping SetInterspersed(false)
// semantics for remote command flags. Flags may appear either before WORKSPACE
// or between WORKSPACE and the remote COMMAND (with an optional "--" separator).
func resolveExecArgs(cmd *cobra.Command, args []string) (string, []string, error) {
	if len(args) == 0 || args[0] == "" {
		return "", nil, errors.New("exec requires WORKSPACE and COMMAND")
	}

	workspace := args[0]
	rest := args[1:]

	// If "--" already terminated flag parsing before WORKSPACE, keep the
	// remaining positional arguments untouched.
	if cmd.ArgsLenAtDash() != 0 {
		switch {
		case len(rest) > 0 && rest[0] == "--":
			rest = rest[1:]
		case len(rest) > 0 && strings.HasPrefix(rest[0], "-"):
			// Second-stage parse with SetInterspersed(false) parses rcctl flags
			// placed between WORKSPACE and COMMAND (or "--") without consuming
			// flags that follow the remote binary name.
			err := cmd.ParseFlags(rest)
			if err != nil {
				if errors.Is(err, pflag.ErrHelp) {
					return "", nil, pflag.ErrHelp
				}

				return "", nil, fmt.Errorf("parse exec flags: %w", err)
			}

			if help, _ := cmd.Flags().GetBool("help"); help {
				return "", nil, pflag.ErrHelp
			}

			rest = cmd.Flags().Args()
		}
	}

	if len(rest) == 0 || rest[0] == "" {
		return "", nil, errors.New("exec requires WORKSPACE and COMMAND")
	}

	return workspace, rest, nil
}

func addRunFlags(cmd *cobra.Command, options *runOptions) {
	options.placement.AddFlags(cmd.Flags())

	if options.createWorkspace {
		cmd.Flags().BoolVar(&options.remove, "rm", false, "Delete after all processes terminate (default for unnamed runs); --rm=false preserves legacy retention")
		cmd.Flags().BoolVar(&options.retain, "retain", false, "Keep the Workspace after processes exit; idle lifecycle policy still applies")
		cmd.MarkFlagsMutuallyExclusive("rm", "retain")
		options.lifecycle.AddFlags(cmd.Flags())
		cmd.Flags().StringVar(&options.name, "name", "", "Name for the new Workspace; named runs retain by default (use --rm for cleanup)")
	}

	cmd.Flags().StringVar(&options.environment, "environment", "", "WorkspaceEnvironment for a new Workspace or existing-target requirement")
	cmd.Flags().StringArrayVar(&options.repositories, "repo", nil, "Repository requirement or new writable Worktree source; repeat")
	cmd.Flags().StringArrayVar(&options.worktrees, "worktree", nil, "Worktree requirement or new Workspace mount; repeat")
	cmd.Flags().StringArrayVar(&options.agentCredentials, "agent-credential", nil, "Ordered AgentCredential names; repeat")
	cmd.Flags().StringArrayVar(&options.credentials, "credential", nil, "Credential names to project into the process; repeat")
	cmd.Flags().StringArrayVar(&options.environmentVars, "env", nil, "Explicit NAME or NAME=value; repeat")
	cmd.Flags().StringArrayVar(&options.environmentFiles, "env-file", nil, "Read environment values from a file; repeat")
	cmd.Flags().BoolVar(&options.noPassthrough, "no-env-passthrough", false, "Disable caller environment pass-through")
	cmd.Flags().StringVar(&options.cwd, "cwd", "", "Working directory")

	if options.createWorkspace {
		cmd.Flags().StringVar(&options.image, "image", "", "Runner image for a new blank Workspace")
		cmd.Flags().StringVar(&options.storageClass, "storage-class", "", "StorageClass for a new blank Workspace")
		cmd.Flags().StringVar(&options.size, "size", "20Gi", "Home volume size for a new blank Workspace")
		cmd.Flags().StringVar(&options.serviceAccount, "service-account", "", "Same-namespace ServiceAccount for a new Workspace")
		cmd.Flags().BoolVar(&options.noServiceAccount, "no-service-account", false, "Disable ServiceAccount token mounting for a new Workspace")
		options.runtimePod.AddFlags(cmd.Flags())
	}

	cmd.Flags().StringVar(&options.npmRegistry, "npm-registry", "", "npm registry URL for this command")
	options.gpu.AddFlags(cmd.Flags())
}

//nolint:gocyclo // This command coordinates target, credential, environment, and terminal setup.
func runProcess(cmd *cobra.Command, kubeconfigFlags *kubeconfig.Flags, argv []string, options runOptions) (returnedErr error) {
	runRequest, err := options.targetRequest(cmd.Flags())
	if err != nil {
		return err
	}

	registryEnvironment, err := workspaceclient.NPMRegistryEnvironment(options.npmRegistry)
	if err != nil {
		return err
	}

	var (
		files  []map[string]string
		values map[string]string
	)

	environmentPrepared := false

	if len(registryEnvironment) > 0 {
		files, err = workspaceclient.ReadEnvironmentFiles(options.environmentFiles)
		if err != nil {
			return err
		}

		err := workspaceclient.ValidateNPMRegistryEnvironmentConflicts(files, options.environmentVars, registryEnvironment)
		if err != nil {
			return err
		}

		values, err = workspaceclient.BuildProcessEnvironment(workspaceclient.EnvironmentOptions{
			Caller: os.Environ(), NoPassthrough: options.noPassthrough, Files: files, Explicit: options.environmentVars, Lookup: os.LookupEnv,
		})
		if err != nil {
			return err
		}

		workspaceclient.AddNPMRegistryEnvironment(values, registryEnvironment)

		environmentPrepared = true
	}

	osName, tolerations, placementErr := options.placement.Resolve()
	if placementErr != nil {
		return placementErr
	}

	runtimePod, err := options.runtimePod.Resolve()
	if err != nil {
		return err
	}

	gpu, resources, err := options.gpu.Resolve(cmd.Flags())
	if err != nil {
		return err
	}

	config, namespace, contextName, err := kubeconfigFlags.ResolveWithIdentity()
	if err != nil {
		return err
	}

	clusterClient, err := cluster.New(config)
	if err != nil {
		return err
	}

	defaults, err := loadDefaults(contextName, namespace)
	if err != nil {
		return err
	}

	agentType := workspaceclient.AgentTypeForCommand(argv[0])

	repositories, err := resolveRepositories(cmd.Context(), clusterClient.Kube, namespace, options.repositories)
	if err != nil {
		return err
	}

	worktrees, err := resolveWorktrees(cmd.Context(), clusterClient.Kube, namespace, options.worktrees)
	if err != nil {
		return err
	}

	runRequest.OS = osName
	runRequest.NodeSelector = options.placement.NodeSelector
	runRequest.Tolerations = tolerations
	runRequest.Namespace = namespace
	runRequest.DefaultWorkspace = defaults.Workspace
	runRequest.DefaultEnvironment = defaults.Environment
	runRequest.Repositories = repositories
	runRequest.Worktrees = worktrees
	credentialRefs := options.credentials

	credentialNames, agentCredential, selectedAgentType, err := selectAgentCredentials(
		cmd.Context(), clusterClient.Kube, namespace, agentType, options.agentCredentials, options.createWorkspace,
	)
	if err != nil {
		return err
	}

	if selectedAgentType != "" {
		agentType = selectedAgentType
	}

	var storage *workspacesv1alpha1.PersistentStorageSpec
	if options.createWorkspace {
		storage, err = temporaryStorage(options)
		if err != nil {
			return err
		}
	}

	automount := (*bool)(nil)

	if options.noServiceAccount {
		if options.serviceAccount != "" {
			return errors.New("--no-service-account and --service-account are mutually exclusive")
		}

		automount = boolPointer(false)
	}

	runRequest.AgentCredentialRefs = credentialNames
	runRequest.CredentialRefs = credentialRefs
	runRequest.Storage = storage
	runRequest.Image = options.image
	runRequest.Resources = resources
	runRequest.GPU = gpu
	runRequest.ServiceAccountName = options.serviceAccount
	runRequest.AutomountServiceAccountToken = automount
	runRequest.PodMetadata = runtimePod.PodMetadata
	runRequest.PriorityClassName = runtimePod.PriorityClassName
	runRequest.RuntimeClassName = runtimePod.RuntimeClassName
	runRequest.ResourceClaims = runtimePod.ResourceClaims
	runRequest.NamePrefix = agentType
	routeNPMRegistryEnvironment(options.createWorkspace, &runRequest, values, registryEnvironment)

	target, err := (&workspaceclient.Runner{Client: clusterClient.Kube}).Prepare(cmd.Context(), runRequest)
	if err != nil {
		return err
	}

	cleanupTemporaryOnReturn := target.Created && target.Workspace.Spec.IsTemporary()
	defer func() {
		if !cleanupTemporaryOnReturn {
			return
		}

		cleanupContext, cancel := context.WithTimeout(context.WithoutCancel(cmd.Context()), 30*time.Second)
		defer cancel()

		err := client.IgnoreNotFound(clusterClient.Kube.Delete(cleanupContext, target.Workspace))
		if err != nil {
			returnedErr = errors.Join(returnedErr, fmt.Errorf("delete new Workspace %q: %w", target.Workspace.Name, err))
		}
	}()

	if target.Created {
		_, err := fmt.Fprintln(cmd.ErrOrStderr(), runLifecycleNotice(target.Workspace))
		if err != nil {
			return fmt.Errorf("fprintln: %w", err)
		}

		indicator := progress.Start(cmd.ErrOrStderr(), "preparing Workspace...")

		err = waitWorkspaceReady(cmd.Context(), clusterClient.Kube, target.Workspace)
		if err != nil {
			indicator.Stop()
			return err
		}

		indicator.Stop()
	}

	if !environmentPrepared {
		files, err = workspaceclient.ReadEnvironmentFiles(options.environmentFiles)
		if err != nil {
			return err
		}

		values, err = workspaceclient.BuildProcessEnvironment(workspaceclient.EnvironmentOptions{
			Caller: os.Environ(), NoPassthrough: options.noPassthrough, Files: files, Explicit: options.environmentVars, Lookup: os.LookupEnv,
		})
		if err != nil {
			return err
		}
	}

	processClient := &workspaceclient.ProcessClient{Kube: clusterClient.Kube, Runtime: clusterClient.Processes, Config: config}

	process, err := processClient.Start(cmd.Context(), workspaceclient.ProcessStartRequest{
		Namespace: namespace, Target: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: target.Workspace.Name},
		Command: argv, WorkingDirectory: options.cwd, TTY: options.tty, Stdin: options.interactive, AgentType: agentType,
		AgentCredential: agentCredential, Credentials: credentialRefs, Environment: values,
	})
	if err != nil {
		return err
	}

	cleanupTemporaryOnReturn = false

	_, err = fmt.Fprintln(cmd.ErrOrStderr(), process.Name)
	if err != nil {
		return fmt.Errorf("fprintln: %w", err)
	}

	indicator := progress.Start(cmd.ErrOrStderr(), "starting WorkspaceExec...")
	ready, err := processClient.WaitUntilAttachable(cmd.Context(), process)

	indicator.Stop()

	if err != nil {
		return err
	}

	if options.detach && !ready.Status.Phase.Terminal() {
		return nil
	}

	if ready.Status.Phase.Terminal() {
		err := processClient.Logs(cmd.Context(), ready, cmd.OutOrStdout(), cmd.ErrOrStderr())
		if err != nil {
			return err
		}
	} else {
		streams := workspaceclient.AttachStreams{
			Output:      cmd.OutOrStdout(),
			ErrorOutput: cmd.ErrOrStderr(),
			// This caller consumes the output, so it must receive every byte.
			Lossless:      true,
			ResumeCommand: workspaceclient.BuildAttachResumeCommand(kubeconfigFlags.ConnectionArgs(ready.Namespace), ready.Name),
		}
		if options.interactive {
			streams.Input, streams.CloseInputOnEOF = cmd.InOrStdin(), true
		}

		err := processClient.Attach(cmd.Context(), ready, streams)
		if err != nil && cmd.Context().Err() == nil {
			return err
		}
	}

	finished := ready
	if !ready.Status.Phase.Terminal() {
		// The attach stream ended at exit; the supervisor already knows the
		// result, while the record waits for the controller.
		if known, result := processClient.RuntimeResult(cmd.Context(), ready); known {
			return result
		}

		finished, err = processClient.WaitUntilTerminal(cmd.Context(), process)
		if err != nil {
			return err
		}
	}

	return workspaceclient.ResultError(finished)
}

// targetRequest translates CLI creation intent once, before any cluster access.
// It preserves the legacy explicit --rm=false form alongside --retain.
func (options runOptions) targetRequest(flags *pflag.FlagSet) (workspaceclient.RunRequest, error) {
	err := options.lifecycle.Validate()
	if err != nil {
		return workspaceclient.RunRequest{}, err
	}

	var retention workspacesv1alpha1.WorkspaceRetentionPolicy
	if flags.Changed("rm") {
		retention = workspacesv1alpha1.WorkspaceRetentionPolicyRetain
		if options.remove {
			retention = workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit
		}
	} else if options.retain {
		retention = workspacesv1alpha1.WorkspaceRetentionPolicyRetain
	}

	return workspaceclient.RunRequest{
		Create: options.createWorkspace, Workspace: options.workspace, Name: options.name,
		RetentionPolicy:      retention,
		Environment:          options.environment,
		IdleTimeout:          cli.Duration(options.lifecycle.IdleTimeout),
		MaxRunDuration:       cli.Duration(options.lifecycle.MaxRunDuration),
		DeleteAfterSuspended: cli.Duration(options.lifecycle.DeleteAfterSuspended),
	}, nil
}

// runLifecycleNotice keeps command stdout clean and makes cleanup visible to
// both interactive users and automation before the execution starts.
func runLifecycleNotice(workspace *workspacesv1alpha1.Workspace) string {
	message := fmt.Sprintf("workspace/%s created; retention=%s", workspace.Name, workspace.Spec.EffectiveRetentionPolicy())
	if workspace.Spec.IsTemporary() {
		return message + "; Workspace and owned storage will be deleted 5m after all processes exit (--retain to keep)"
	}

	return message + durationNotice("idleTimeout", workspace.Spec.IdleTimeout) +
		durationNotice("maxRunDuration", workspace.Spec.MaxRunDuration) +
		durationNotice("deleteAfterSuspended", workspace.Spec.DeleteAfterSuspended)
}

// durationNotice renders an optional lifecycle clock as a notice suffix.
func durationNotice(name string, value *metav1.Duration) string {
	if value == nil {
		return ""
	}

	return "; " + name + "=" + value.Duration.String()
}

func routeNPMRegistryEnvironment(temporary bool, request *workspaceclient.RunRequest, processEnvironment map[string]string, registry []corev1.EnvVar) {
	if len(registry) == 0 {
		return
	}

	if temporary {
		request.Env = append([]corev1.EnvVar(nil), registry...)

		workspaceclient.RemoveNPMRegistryEnvironment(processEnvironment)

		return
	}

	for _, variable := range registry {
		processEnvironment[variable.Name] = variable.Value
	}
}

func loadDefaults(contextName string, namespace string) (workspaceclient.Defaults, error) {
	path, err := workspaceclient.DefaultConfigPath()
	if err != nil {
		return workspaceclient.Defaults{}, err
	}

	return (workspaceclient.DefaultStore{Path: path}).Get(contextName, namespace)
}

func selectAgentCredentials(ctx context.Context, kubeClient client.Client, namespace string, agentType string, explicit []string, temporary bool) ([]string, string, string, error) {
	if len(explicit) > 0 {
		selectedName := ""
		selectedType := ""

		for _, name := range explicit {
			credential := new(configsv1alpha1.AgentCredential)

			err := kubeClient.Get(ctx, client.ObjectKey{Name: name, Namespace: namespace}, credential)
			if err != nil {
				return nil, "", "", fmt.Errorf("get AgentCredential %q: %w", name, err)
			}

			credentialType := string(credential.Spec.Agent)
			if selectedName == "" && (agentType == "" || credentialType == agentType) {
				selectedName = name
				selectedType = credentialType
			}
		}

		if selectedName == "" {
			return nil, "", "", errors.New("none of the selected AgentCredentials are for " + agentType)
		}

		return append([]string(nil), explicit...), selectedName, selectedType, nil
	}

	if agentType == "" || !temporary {
		return nil, "", agentType, nil
	}

	list := new(configsv1alpha1.AgentCredentialList)

	err := kubeClient.List(ctx, list, client.InNamespace(namespace))
	if err != nil {
		return nil, "", "", fmt.Errorf("list compatible AgentCredentials: %w", err)
	}

	matches := lo.FilterMap(list.Items, func(credential configsv1alpha1.AgentCredential, _ int) (string, bool) {
		return credential.Name, string(credential.Spec.Agent) == agentType
	})

	if len(matches) > 1 {
		return nil, "", "", errors.New("multiple " + agentType + " AgentCredentials exist; select an ordered credential with --agent-credential")
	}

	selected := ""
	if len(matches) == 1 {
		selected = matches[0]
	}

	return matches, selected, agentType, nil
}

func resolveRepositories(ctx context.Context, kubeClient client.Client, namespace string, selectors []string) ([]workspaceclient.MountRequest, error) {
	result := make([]workspaceclient.MountRequest, 0, len(selectors))
	for _, selector := range selectors {
		repository, err := repositoryclient.ResolveRepository(ctx, kubeClient, namespace, selector)
		if err != nil {
			return nil, err
		}

		result = append(result, workspaceclient.MountRequest{Name: repository.Name})
	}

	return result, nil
}

func resolveWorktrees(ctx context.Context, kubeClient client.Client, namespace string, selectors []string) ([]workspaceclient.MountRequest, error) {
	result := make([]workspaceclient.MountRequest, 0, len(selectors))
	for _, selector := range selectors {
		name := selector

		repositorySelector := ""
		if slash := strings.LastIndex(name, "/"); slash >= 0 {
			repositorySelector = name[:slash]
			name = name[slash+1:]
		}

		worktree := new(repositoriesv1alpha1.Worktree)

		err := kubeClient.Get(ctx, client.ObjectKey{Name: name, Namespace: namespace}, worktree)
		if err != nil {
			return nil, fmt.Errorf("get Worktree %q: %w", name, err)
		}

		if repositorySelector != "" {
			repository, err := repositoryclient.ResolveRepository(ctx, kubeClient, namespace, repositorySelector)
			if err != nil {
				return nil, err
			}

			if worktree.Spec.RepositoryRef.Name != repository.Name {
				return nil, fmt.Errorf("worktree %q belongs to Repository %q, not %q", name, worktree.Spec.RepositoryRef.Name, repository.Name)
			}
		}

		result = append(result, workspaceclient.MountRequest{Name: name})
	}

	return result, nil
}

func temporaryStorage(options runOptions) (*workspacesv1alpha1.PersistentStorageSpec, error) {
	size, err := cli.ParsePositiveSize(options.size)
	if err != nil {
		return nil, fmt.Errorf("parse --size: %w", err)
	}

	return &workspacesv1alpha1.PersistentStorageSpec{StorageClassName: options.storageClass, Size: size}, nil
}

// waitWorkspaceReady waits until the Workspace is Ready. It ends early only on
// failures that waiting does not clear: a runtime that cannot be resolved and
// an admission rejection.
func waitWorkspaceReady(ctx context.Context, kubeClient client.Client, workspace *workspacesv1alpha1.Workspace) error {
	return cli.WaitUntil(ctx, cli.DefaultPollInterval, func(ctx context.Context) (bool, error) {
		current := new(workspacesv1alpha1.Workspace)

		err := kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), current)
		if err != nil {
			return false, fmt.Errorf("get: %w", err)
		}

		readiness := workspaceclient.ClassifyReadiness(current, workspace.Generation)

		switch readiness.State {
		case workspaceclient.ReadinessReady:
			return true, nil
		case workspaceclient.ReadinessRuntimeUnresolved:
			return false, fmt.Errorf("workspace %q runtime cannot be resolved: %s: %s", current.Name, readiness.Condition.Reason, readiness.Condition.Message)
		case workspaceclient.ReadinessAdmissionRejected:
			return false, fmt.Errorf("workspace %q cannot start until the cause is fixed; rc keeps retrying: %s", current.Name, readiness.Condition.Message)
		default:
			return false, nil
		}
	})
}

func newAttachCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	return &cobra.Command{
		Use: "attach ID", Short: "Attach another terminal to the original live process", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			processClient, namespace, err := processClient(kubeconfigFlags)
			if err != nil {
				return err
			}

			process, err := processClient.Resolve(cmd.Context(), namespace, args[0])
			if err != nil {
				return err
			}

			if process.Status.Phase != workspacesv1alpha1.WorkspaceExecPhaseRunning {
				return fmt.Errorf("cannot connect to WorkspaceExec %s in phase %s", process.Name, process.Status.Phase)
			}

			streams := workspaceclient.AttachStreams{
				Input:         cmd.InOrStdin(),
				Output:        cmd.OutOrStdout(),
				ErrorOutput:   cmd.ErrOrStderr(),
				ResumeCommand: workspaceclient.BuildAttachResumeCommand(kubeconfigFlags.ConnectionArgs(process.Namespace), process.Name),
			}

			err = processClient.Attach(cmd.Context(), process, streams)
			if err != nil {
				return fmt.Errorf("cannot connect to original WorkspaceExec %s: %w", process.Name, err)
			}

			return nil
		},
	}
}

func newLogsCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	return &cobra.Command{
		Use: "logs ID", Short: "Read the persistent process transcript", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			processClient, namespace, err := processClient(kubeconfigFlags)
			if err != nil {
				return err
			}

			process, err := processClient.Resolve(cmd.Context(), namespace, args[0])
			if errors.Is(err, workspaceclient.ErrProcessRecordNotFound) {
				inventory := processInventory(processClient)

				found, findErr := inventory.Find(cmd.Context(), namespace, args[0])
				if findErr != nil {
					return findErr
				}

				target, targetErr := inventory.RuntimeTarget(cmd.Context(), found.Target)
				if targetErr != nil {
					return targetErr
				}

				return processClient.Runtime.Logs(cmd.Context(), target, found.ID, cmd.OutOrStdout(), cmd.ErrOrStderr())
			}

			if err != nil {
				return err
			}

			return processClient.Logs(cmd.Context(), process, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
}

func newStopCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	return &cobra.Command{
		Use: "stop ID", Short: "Request one-way process termination", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			processClient, namespace, err := processClient(kubeconfigFlags)
			if err != nil {
				return err
			}

			process, err := processClient.Resolve(cmd.Context(), namespace, args[0])
			if err != nil {
				return err
			}

			err = processClient.Stop(cmd.Context(), process)
			if err != nil {
				return err
			}

			indicator := progress.Start(cmd.ErrOrStderr(), "stopping WorkspaceExec...")
			defer indicator.Stop()

			_, err = processClient.WaitUntilTerminal(cmd.Context(), process)

			return err
		},
	}
}

func newRemoveCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	return &cobra.Command{
		Use: "rm ID", Short: "Request deletion of a completed execution and its transcript", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			processClient, namespace, err := processClient(kubeconfigFlags)
			if err != nil {
				return err
			}

			process, err := processClient.Resolve(cmd.Context(), namespace, args[0])
			if err != nil {
				return err
			}

			if !process.Status.Phase.Terminal() {
				return fmt.Errorf("process %s is still %s; stop it first", process.Name, process.Status.Phase)
			}

			return processClient.Kube.Delete(cmd.Context(), process)
		},
	}
}

func newListCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	options := new(listOptions)
	cmd := &cobra.Command{
		Use: "ps", Short: "List running processes", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			err := options.output.Validate(true)
			if err != nil {
				return err
			}

			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			if options.allNamespaces {
				namespace = ""
			}

			inventory := &workspaceclient.ProcessInventory{Kube: clusterClient.Kube, History: clusterClient.Processes}

			processes, warnings, err := inventory.List(cmd.Context(), workspaceclient.InventoryRequest{Namespace: namespace, Workspace: options.workspace})
			if err != nil {
				return err
			}

			for _, warning := range warnings {
				_, err := fmt.Fprintf(cmd.ErrOrStderr(), "warning: %v\n", warning)
				if err != nil {
					return fmt.Errorf("fprintf: %w", err)
				}
			}

			processes = processListItems(processes, *options)

			return options.output.PrintValue(
				cmd.OutOrStdout(), processList{Items: processes},
				processListTable(processes, options.allNamespaces, time.Now()),
			)
		},
	}
	cmd.Flags().BoolVarP(&options.all, "all", "a", false, "Include finished processes")
	cmd.Flags().StringVar(&options.workspace, "workspace", "", "Filter by target Workspace")
	cmd.Flags().StringVar(&options.phase, "phase", "", "Filter by process phase")
	cmd.Flags().StringVar(&options.agent, "agent", "", "Filter by recognized agent type")
	cmd.Flags().StringVar(&options.idPrefix, "id-prefix", "", "Filter by managed ID prefix")
	cmd.Flags().BoolVarP(&options.allNamespaces, "all-namespaces", "A", false, "List across all permitted namespaces")
	options.output.AddFlags(cmd, true)

	return cmd
}

func newInspectCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	options := new(clioutput.Options)
	cmd := &cobra.Command{
		Use: "inspect ID", Short: "Show a process record", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			err := options.Validate(false)
			if err != nil {
				return err
			}

			processClient, namespace, err := processClient(kubeconfigFlags)
			if err != nil {
				return err
			}

			process, err := processClient.Resolve(cmd.Context(), namespace, args[0])
			if errors.Is(err, workspaceclient.ErrProcessRecordNotFound) {
				found, findErr := processInventory(processClient).Find(cmd.Context(), namespace, args[0])
				if findErr != nil {
					return findErr
				}

				return options.PrintValueDetails(cmd.OutOrStdout(), found, historyDetailFields(found))
			}

			if err != nil {
				return err
			}

			return options.PrintDetails(cmd.OutOrStdout(), process, processClient.Kube.Scheme(), processDetailFields(process))
		},
	}
	options.AddFlags(cmd, false)

	return cmd
}

const fieldTTY = "TTY"

// processList is the structured ps output: what each supervisor reports.
type processList struct {
	Items []workspaceclient.InventoryProcess `json:"items"`
}

func processListItems(processes []workspaceclient.InventoryProcess, options listOptions) []workspaceclient.InventoryProcess {
	items := make([]workspaceclient.InventoryProcess, 0, len(processes))
	for _, process := range processes {
		phase := process.DisplayPhase()
		if !options.all && options.phase == "" && phase != string(workspacesv1alpha1.WorkspaceExecPhaseRunning) {
			continue
		}

		if options.phase != "" && !strings.EqualFold(phase, options.phase) {
			continue
		}

		if options.agent != "" && process.Agent != options.agent {
			continue
		}

		if options.idPrefix != "" && !strings.HasPrefix(process.ID, options.idPrefix) {
			continue
		}

		items = append(items, process)
	}

	return items
}

func processListTable(processes []workspaceclient.InventoryProcess, includeNamespace bool, now time.Time) clioutput.Table {
	columns := make([]clioutput.Column, 0, 10)
	if includeNamespace {
		columns = append(columns, clioutput.Column{Name: "NAMESPACE", MaxWidth: 24})
	}

	columns = append(columns,
		clioutput.Column{Name: "ID", MaxWidth: 32},
		clioutput.Column{Name: "WORKSPACE", MaxWidth: 24},
		clioutput.Column{Name: "COMMAND", MinWidth: 12, MaxWidth: 48, Flexible: true},
		clioutput.Column{Name: fieldTTY, Wide: true},
		clioutput.Column{Name: "AGENT", MaxWidth: 16, Wide: true},
		clioutput.Column{Name: "STATUS"},
		clioutput.Column{Name: "CLIENTS", Wide: true},
		clioutput.Column{Name: "AGE"},
		clioutput.Column{Name: "EXIT", Wide: true},
	)

	rows := make([][]any, 0, len(processes))
	for _, process := range processes {
		exit := clioutput.PtrOrDash(process.ExitCode)

		var startedAt time.Time
		if process.StartedAt != nil {
			startedAt = *process.StartedAt
		}

		age := clioutput.FormatAge(startedAt, now)

		row := make([]any, 0, len(columns))
		if includeNamespace {
			row = append(row, process.Target.Namespace)
		}

		target := process.Target.Name
		if process.Target.Kind == workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment {
			target = "env/" + target
		}

		row = append(row,
			process.ID,
			target,
			strings.Join(process.Command, " "),
			process.TTY,
			clioutput.ValueOrDash(process.Agent),
			clioutput.ValueOrDash(process.DisplayPhase()),
			process.AttachedClients,
			age,
			exit,
		)
		rows = append(rows, row)
	}

	return clioutput.Table{Columns: columns, Rows: rows}
}

func processInventory(processes *workspaceclient.ProcessClient) *workspaceclient.ProcessInventory {
	return &workspaceclient.ProcessInventory{Kube: processes.Kube, History: processes.Runtime}
}

// historyDetailFields describes a process known only from its supervisor.
func historyDetailFields(process workspaceclient.InventoryProcess) []clioutput.Field {
	completed := "-"
	if process.CompletedAt != nil {
		completed = process.CompletedAt.UTC().Format(time.RFC3339)
	}

	started := "-"
	if process.StartedAt != nil {
		started = process.StartedAt.UTC().Format(time.RFC3339)
	}

	return []clioutput.Field{
		{Name: "Name", Value: process.ID},
		{Name: "Namespace", Value: process.Target.Namespace},
		{Name: "Target", Value: fmt.Sprintf("%s/%s", process.Target.Kind, process.Target.Name)},
		{Name: "Command", Value: quotedArguments(process.Command)},
		{Name: "Working directory", Value: clioutput.ValueOrDash(process.WorkingDirectory)},
		{Name: fieldTTY, Value: process.TTY},
		{Name: "Agent", Value: clioutput.ValueOrDash(process.Agent)},
		{Name: "Phase", Value: clioutput.ValueOrDash(process.DisplayPhase())},
		{Name: "Started", Value: started},
		{Name: "Completed", Value: completed},
		{Name: "Exit code", Value: clioutput.PtrOrDash(process.ExitCode)},
		{Name: "Termination reason", Value: clioutput.ValueOrDash(process.Reason)},
		{Name: "Record", Value: "supervisor history (no WorkspaceExec)"},
	}
}

func processDetailFields(process *workspacesv1alpha1.WorkspaceExec) []clioutput.Field {
	return []clioutput.Field{
		{Name: "Name", Value: process.Name},
		{Name: "Namespace", Value: process.Namespace},
		{Name: "Created", Value: clioutput.Timestamp(process.CreationTimestamp)},
		{Name: "Target", Value: fmt.Sprintf("%s/%s", process.Spec.TargetRef.Kind, process.Spec.TargetRef.Name)},
		{Name: "Command", Value: quotedArguments(process.Spec.Command)},
		{Name: "Working directory", Value: clioutput.ValueOrDash(process.Spec.WorkingDirectory)},
		{Name: fieldTTY, Value: process.Spec.TTY},
		{Name: "Desired state", Value: clioutput.ValueOrDash(string(process.Spec.DesiredState))},
		{Name: "Agent", Value: clioutput.ValueOrDash(process.Spec.AgentType)},
		{Name: "Agent credential", Value: localReferenceName(process.Spec.AgentCredentialRef)},
		{Name: "Credentials", Value: localReferenceNames(process.Spec.CredentialRefs)},
		{Name: "Environment", Value: processEnvironmentNames(process.Spec.Env)},
		{Name: "Phase", Value: clioutput.ValueOrDash(string(process.Status.Phase))},
		{Name: "Attached clients", Value: process.Status.AttachedClients},
		{Name: "Runtime Pod", Value: clioutput.ValueOrDash(process.Status.RuntimePodName)},
		{Name: "Started", Value: clioutput.OptionalTimestamp(process.Status.StartedAt)},
		{Name: "Completed", Value: clioutput.OptionalTimestamp(process.Status.CompletedAt)},
		{Name: "Exit code", Value: clioutput.PtrOrDash(process.Status.ExitCode)},
		{Name: "Termination reason", Value: clioutput.ValueOrDash(process.Status.TerminationReason)},
		{Name: "Transcript", Value: clioutput.ValueOrDash(process.Status.TranscriptPath)},
		{Name: "Conditions", Value: clioutput.Conditions(process.Status.Conditions)},
	}
}

func quotedArguments(arguments []string) string {
	quoted := lo.Map(arguments, func(argument string, _ int) string { return strconv.Quote(argument) })

	return strings.Join(quoted, " ")
}

func localReferenceName(reference *workspacesv1alpha1.LocalReference) string {
	if reference == nil {
		return "-"
	}

	return clioutput.ValueOrDash(reference.Name)
}

func localReferenceNames(references []workspacesv1alpha1.LocalReference) string {
	names := lo.Map(references, func(reference workspacesv1alpha1.LocalReference, _ int) string { return reference.Name })

	return clioutput.ValueOrDash(strings.Join(names, ", "))
}

func processEnvironmentNames(environment []workspacesv1alpha1.ProcessEnvironmentVariable) string {
	names := lo.Map(environment, func(variable workspacesv1alpha1.ProcessEnvironmentVariable, _ int) string {
		name := variable.Name
		if variable.Key != "" && variable.Key != variable.Name {
			name += "=" + variable.Key
		}

		return name
	})

	return clioutput.ValueOrDash(strings.Join(names, ", "))
}

func processClient(kubeconfigFlags *kubeconfig.Flags) (*workspaceclient.ProcessClient, string, error) {
	clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
	if err != nil {
		return nil, "", err
	}

	return &workspaceclient.ProcessClient{Kube: clusterClient.Kube, Runtime: clusterClient.Processes, Config: clusterClient.Config}, namespace, nil
}

func boolPointer(value bool) *bool {
	return &value
}
