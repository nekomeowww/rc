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
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/samber/lo"
	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/transport/spdy"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/fspath"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/rcctl/cli"
	repositoryclient "github.com/nekomeowww/rc/internal/rcctl/client/repositories"
	workspaceclient "github.com/nekomeowww/rc/internal/rcctl/client/workspaces"
	"github.com/nekomeowww/rc/internal/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
	"github.com/nekomeowww/rc/internal/rcctl/progress"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
	clioutput "github.com/nekomeowww/rc/pkg/output"
)

const darwinOSName corev1.OSName = "darwin"

type createOptions struct {
	placement        cli.PlacementOptions
	runtimePod       cli.RuntimePodOptions
	labels           cli.LabelOptions
	compute          cli.ComputeOptions
	environments     []string
	defaultEnv       string
	image            string
	storageClass     string
	volumeMode       string
	size             string
	docker           bool
	warmPool         string
	agentCredentials []string
	credentials      []string
	defaultCwd       string
	serviceAccount   string
	noServiceAccount bool
	lifecycle        cli.LifecycleOptions
	wait             bool
	gpu              cli.GPUOptions
	npmRegistry      string
}

type mountOptions struct {
	workspace   string
	path        string
	name        string
	accessModes []string
	readOnly    bool
	force       bool
	noWait      bool
}

type workspaceStopper func(context.Context, *workspacesv1alpha1.Workspace) ([]string, error)

type workspaceMountResult struct {
	workspace        *workspacesv1alpha1.Workspace
	stoppedProcesses []string
	// writers lists other writers observed on a newly mounted writable
	// Worktree. The controller admits the mount after they release it.
	writers []string
}

type listOptions struct {
	output clioutput.Options
}

func Register(root *cobra.Command, kubeconfigFlags *kubeconfig.Flags) {
	root.AddCommand(NewCommand(kubeconfigFlags))
}

func NewCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	root := &cobra.Command{Use: "workspace", Aliases: []string{"workspaces"}, Short: "Manage persistent development machines", GroupID: cli.WorkspacesGroup}
	root.AddCommand(newCreateCommand(kubeconfigFlags), newMountCommand(kubeconfigFlags), newUnmountCommand(kubeconfigFlags), newStateCommand(kubeconfigFlags, true), newStateCommand(kubeconfigFlags, false), newDeleteCommand(kubeconfigFlags), newPortForwardCommand(kubeconfigFlags), newDefaultCommand(kubeconfigFlags), newListCommand(kubeconfigFlags), newGetCommand(kubeconfigFlags))

	return root
}

//nolint:gocyclo // Workspace creation validates each independent user option before creating resources.
func newCreateCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	options := new(createOptions)
	cmd := &cobra.Command{
		Use: "create NAME", Short: "Create a persistent Workspace", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			err := options.lifecycle.Validate()
			if err != nil {
				return err
			}

			osName, tolerations, err := options.placement.Resolve()
			if err != nil {
				return err
			}

			runtimePod, err := options.runtimePod.Resolve()
			if err != nil {
				return err
			}

			labels, err := options.labels.Resolve()
			if err != nil {
				return err
			}

			isHyperVVM := podspec.IsHyperVVMPlacement(osName, options.placement.NodeSelector, tolerations)

			if osName == darwinOSName && len(options.environments) > 0 {
				return errors.New("darwin Workspaces do not support --env")
			}

			if isHyperVVM && len(options.environments) > 0 {
				return errors.New("hyper-v VM Workspaces do not support --env")
			}

			if osName == darwinOSName && (cmd.Flags().Changed("size") || cmd.Flags().Changed("storage-class") || cmd.Flags().Changed("volume-mode")) {
				return errors.New("darwin Workspaces use the controller's host-path root; --size, --storage-class, and --volume-mode are unsupported")
			}

			if isHyperVVM && (cmd.Flags().Changed("size") || cmd.Flags().Changed("storage-class") || cmd.Flags().Changed("volume-mode")) {
				return errors.New("hyper-v VM Workspaces use differencing VHDX storage; --size, --storage-class, and --volume-mode are unsupported")
			}

			if osName == darwinOSName && options.docker {
				return errors.New("darwin Workspaces do not support --docker")
			}

			if isHyperVVM && options.docker {
				return errors.New("hyper-v VM Workspaces do not support --docker")
			}

			if osName == darwinOSName && strings.TrimSpace(options.warmPool) != "" {
				return errors.New("darwin Workspaces do not support --warm-pool")
			}

			if isHyperVVM && strings.TrimSpace(options.warmPool) != "" {
				return errors.New("hyper-v VM Workspaces do not support --warm-pool")
			}

			volumeMode, err := parseWorkspaceVolumeMode(options.volumeMode)
			if err != nil {
				return err
			}

			gpu, resources, err := options.gpu.Resolve(cmd.Flags())
			if err != nil {
				return err
			}

			compute, err := options.compute.ResourceRequirements()
			if err != nil {
				return err
			}
			// --gpu-resource names extended resources and compute flags name cpu and
			// memory, so the two lists never share a key.
			resources.Requests = lo.Assign(resources.Requests, compute.Requests)
			resources.Limits = lo.Assign(resources.Limits, compute.Limits)

			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			workspace := &workspacesv1alpha1.Workspace{
				Name: args[0], Namespace: namespace, Labels: labels,
				Spec: workspacesv1alpha1.WorkspaceSpec{
					DesiredState:         workspacesv1alpha1.WorkspaceDesiredStateRunning,
					RetentionPolicy:      workspacesv1alpha1.WorkspaceRetentionPolicyRetain,
					IdleTimeout:          cli.Duration(options.lifecycle.IdleTimeout),
					MaxRunDuration:       cli.Duration(options.lifecycle.MaxRunDuration),
					DeleteAfterSuspended: cli.Duration(options.lifecycle.DeleteAfterSuspended),
					OS:                   osName, NodeSelector: options.placement.NodeSelector, Tolerations: tolerations,
					Image: options.image, DefaultWorkingDirectory: options.defaultCwd,
					ServiceAccountName: options.serviceAccount,
					Resources:          resources,
					GPU:                gpu,
					ResourceClaims:     runtimePod.ResourceClaims,
					RuntimeClassName:   runtimePod.RuntimeClassName,
					PodMetadata:        runtimePod.PodMetadata,
					PriorityClassName:  runtimePod.PriorityClassName,
				},
			}

			if cmd.Flags().Changed("docker") {
				workspace.Spec.Docker = &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: options.docker}
			}

			if warmPool := strings.TrimSpace(options.warmPool); warmPool != "" {
				workspace.Spec.WarmPoolRef = &workspacesv1alpha1.LocalReference{Name: warmPool}
			}

			err = applyWorkspaceNPMRegistry(workspace, options.npmRegistry)
			if err != nil {
				return err
			}

			references, placement, err := resolveEnvironments(cmd.Context(), clusterClient.Kube, namespace, options.environments, options.defaultEnv)
			if err != nil {
				return err
			}

			workspace.Spec.Environments = references
			if placement != nil {
				if workspace.Spec.OS == "" {
					workspace.Spec.OS = placement.Spec.OS
				}

				if len(workspace.Spec.NodeSelector) == 0 {
					workspace.Spec.NodeSelector = placement.Spec.NodeSelector
				}

				if len(workspace.Spec.Tolerations) == 0 {
					workspace.Spec.Tolerations = placement.Spec.Tolerations
				}
			}
			// A Home environment provides the home volume; without one the
			// Workspace keeps its own storage. Darwin and Hyper-V VM Workspaces
			// use node-local VM storage and do not allocate a Home PVC.
			if (placement == nil || placement.Spec.Scope == workspacesv1alpha1.EnvironmentScopePrefix) && osName != darwinOSName && !isHyperVVM {
				size, err := cli.ParsePositiveSize(options.size)
				if err != nil {
					return fmt.Errorf("parse --size: %w", err)
				}

				workspace.Spec.Storage = &workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: options.storageClass,
					Size:             size,
					VolumeMode:       volumeMode,
				}
			}

			err = setWorkspaceCredentialReferences(cmd.Context(), clusterClient.Kube, workspace, options.agentCredentials, options.credentials)
			if err != nil {
				return err
			}

			if options.noServiceAccount && options.serviceAccount != "" {
				return errors.New("--no-service-account and --service-account are mutually exclusive")
			}

			if options.noServiceAccount {
				workspace.Spec.AutomountServiceAccountToken = boolPointer(false)
			} else if osName == darwinOSName || isHyperVVM {
				workspace.Spec.AutomountServiceAccountToken = boolPointer(false)
			}

			if osName != darwinOSName && !isHyperVVM {
				err := volumeclaim.Preflight(cmd.Context(), clusterClient.Kube, workspace, volumeclaim.WorkspaceHome, 0)
				if err != nil {
					return err
				}
			}

			err = clusterClient.Kube.Create(cmd.Context(), workspace)
			if err != nil {
				return fmt.Errorf("create Workspace: %w", err)
			}

			_, err = fmt.Fprintf(cmd.ErrOrStderr(), "workspace.workspaces.rc.ayaka.io/%s created\n", workspace.Name)
			if err != nil {
				return fmt.Errorf("fprintf: %w", err)
			}

			if options.wait {
				indicator := progress.Start(cmd.ErrOrStderr(), "preparing Workspace...")
				defer indicator.Stop()

				return waitWorkspaceReady(cmd.Context(), clusterClient.Kube, workspace, indicator.Warn)
			}

			return nil
		},
	}
	cmd.Flags().StringArrayVar(&options.environments, "env", nil, "WorkspaceEnvironment to mount; repeat for one Home and any number of Prefix environments")
	// NOTICE: --environment is the single-environment flag from before
	// Workspaces mounted several environments. It appends to --env; remove it
	// once the docs and the manifests that call rcctl no longer use it.
	cmd.Flags().StringArrayVar(&options.environments, "environment", nil, "WorkspaceEnvironment to mount")
	_ = cmd.Flags().MarkDeprecated("environment", "use --env")
	cmd.Flags().StringVar(&options.defaultEnv, "default-env", "", "Prefix environment that new shells activate; must be one of --env")
	options.placement.AddFlags(cmd.Flags())
	options.runtimePod.AddFlags(cmd.Flags())
	cmd.Flags().StringVar(&options.image, "image", "", "Runner image for a blank Workspace")
	cmd.Flags().StringVar(&options.storageClass, "storage-class", "", "StorageClass for a blank Workspace")
	cmd.Flags().StringVar(&options.volumeMode, "volume-mode", "", "Home volume mode for a blank Workspace: Filesystem or Block (defaults to cluster policy)")
	cmd.Flags().StringVar(&options.size, "size", "20Gi", "Home volume size for a blank Workspace")
	cmd.Flags().BoolVar(&options.docker, "docker", false, "Enable isolated Docker-in-Docker sidecar (pass --docker=false to opt out of cluster default)")
	cmd.Flags().StringVar(&options.warmPool, "warm-pool", "", "Same-namespace WorkspaceWarmPool name to claim a pre-warmed Pod from")
	cmd.Flags().StringArrayVar(&options.agentCredentials, "agent-credential", nil, "Ordered AgentCredential names available to processes; repeat")
	cmd.Flags().StringArrayVar(&options.credentials, "credential", nil, "Credential names available to processes; repeat")
	cmd.Flags().StringVar(&options.defaultCwd, "cwd", "", "Default process working directory")
	cmd.Flags().StringVar(&options.serviceAccount, "service-account", "", "Same-namespace ServiceAccount")
	cmd.Flags().BoolVar(&options.noServiceAccount, "no-service-account", false, "Disable ServiceAccount token mounting")
	options.lifecycle.AddFlags(cmd.Flags())
	cmd.Flags().StringVar(&options.npmRegistry, "npm-registry", "", "npm registry URL added to Workspace environment defaults")
	cmd.Flags().BoolVar(&options.wait, "wait", true, "Wait for the Workspace runtime")
	options.gpu.AddFlags(cmd.Flags())
	options.compute.AddFlags(cmd.Flags())
	options.labels.AddFlags(cmd.Flags())

	return cmd
}

func parseWorkspaceVolumeMode(raw string) (*corev1.PersistentVolumeMode, error) {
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

func applyWorkspaceNPMRegistry(workspace *workspacesv1alpha1.Workspace, value string) error {
	environment, err := workspaceclient.NPMRegistryEnvironment(value)
	if err != nil {
		return err
	}

	workspace.Spec.Env = append(workspace.Spec.Env, environment...)

	return nil
}

func setWorkspaceCredentialReferences(
	ctx context.Context,
	kubeClient client.Client,
	workspace *workspacesv1alpha1.Workspace,
	agentCredentialNames []string,
	credentialNames []string,
) error {
	agentCredentialRefs := make([]workspacesv1alpha1.LocalReference, 0, len(agentCredentialNames))
	for _, name := range agentCredentialNames {
		credential := new(configsv1alpha1.AgentCredential)

		err := kubeClient.Get(ctx, client.ObjectKey{Name: name, Namespace: workspace.Namespace}, credential)
		if err != nil {
			return fmt.Errorf("get AgentCredential %q: %w", name, err)
		}

		agentCredentialRefs = append(agentCredentialRefs, workspacesv1alpha1.LocalReference{Name: name})
	}

	credentialRefs := make([]workspacesv1alpha1.LocalReference, 0, len(credentialNames))
	for _, name := range credentialNames {
		credential := new(configsv1alpha1.Credential)

		err := kubeClient.Get(ctx, client.ObjectKey{Name: name, Namespace: workspace.Namespace}, credential)
		if err != nil {
			return fmt.Errorf("get Credential %q: %w", name, err)
		}

		credentialRefs = append(credentialRefs, workspacesv1alpha1.LocalReference{Name: name})
	}

	workspace.Spec.AgentCredentialRefs = agentCredentialRefs
	workspace.Spec.CredentialRefs = credentialRefs

	return nil
}

func newMountCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	root := &cobra.Command{Use: "mount", Short: "Add a code mount to a Workspace"}
	repositoryOptions := new(mountOptions)
	repository := &cobra.Command{
		Use: "repo REPOSITORY", Short: "Create and mount a writable Worktree, or explicitly mount Repository read-only", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mountRepository(cmd, kubeconfigFlags, args[0], *repositoryOptions)
		},
	}
	addMountFlags(repository, repositoryOptions)
	repository.Flags().StringSliceVar(&repositoryOptions.accessModes, "access-mode", nil, "Override generated Worktree PVC access modes (repeat or comma-separate)")
	repository.Flags().BoolVar(&repositoryOptions.readOnly, "read-only", false, "Mount the Repository parent itself without creating a Worktree")

	worktreeOptions := new(mountOptions)
	worktree := &cobra.Command{
		Use:   "worktree WORKTREE[=PATH]...",
		Short: "Mount one or more existing Worktrees",
		Long: "Mount one or more existing Worktrees in a single Workspace update. Each WORKTREE may be followed by =PATH; " +
			"otherwise it is mounted at --path, or at its own name. --name and --path apply only when one Worktree is given.",
		Example: "  rcctl workspace mount worktree api-wt=api web-wt=web --workspace dev",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mountWorktree(cmd, kubeconfigFlags, args, *worktreeOptions)
		},
	}
	addMountFlags(worktree, worktreeOptions)
	worktree.Flags().BoolVar(&worktreeOptions.readOnly, "read-only", false, "Mount the Worktree read-only")
	root.AddCommand(repository, worktree)

	return root
}

func addMountFlags(cmd *cobra.Command, options *mountOptions) {
	cmd.Flags().StringVar(&options.workspace, "workspace", "", "Workspace name; defaults from XDG config")
	cmd.Flags().StringVar(&options.path, "path", "", "Path below /workspace; defaults to mount name")
	cmd.Flags().StringVar(&options.name, "name", "", "Mount name; defaults to source name")
	cmd.Flags().BoolVar(&options.force, "force", false, "Stop active processes before replacing topology")
	cmd.Flags().BoolVar(&options.noWait, "no-wait", false, "Return without waiting for the mount update")
}

func mountRepository(cmd *cobra.Command, kubeconfigFlags *kubeconfig.Flags, selector string, options mountOptions) error {
	accessModes, err := cli.ParseAccessModes(options.accessModes)
	if err != nil {
		return err
	}

	if options.readOnly && len(accessModes) > 0 {
		return errors.New("--access-mode cannot be used with --read-only")
	}

	config, namespace, contextName, err := kubeconfigFlags.ResolveWithIdentity()
	if err != nil {
		return err
	}

	clusterClient, err := cluster.New(config)
	if err != nil {
		return err
	}

	workspace, err := selectedWorkspace(cmd.Context(), clusterClient.Kube, namespace, contextName, options.workspace)
	if err != nil {
		return err
	}

	repository, err := repositoryclient.ResolveRepository(cmd.Context(), clusterClient.Kube, namespace, selector)
	if err != nil {
		return err
	}

	if !meta.IsStatusConditionTrue(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady) || repository.Status.VolumeClaimName == "" {
		return fmt.Errorf("repository %q is not Ready", repository.Name)
	}

	mountName := options.name
	if mountName == "" {
		mountName = repository.Name
	}

	mountPath := options.path
	if mountPath == "" {
		mountPath = mountName
	}

	mount := workspacesv1alpha1.WorkspaceMount{Name: mountName, Path: mountPath}

	err = validateWorkspaceMount(workspace, mount)
	if err != nil {
		return err
	}

	if options.readOnly {
		mount.RepositoryRef = &workspacesv1alpha1.LocalReference{Name: repository.Name}
		mount.ReadOnly = true
	} else {
		worktree := generatedWorkspaceWorktree(workspace, repository, mountName, accessModes)

		err := volumeclaim.Preflight(cmd.Context(), clusterClient.Kube, worktree, volumeclaim.Worktree, 0)
		if err != nil {
			return err
		}

		err = clusterClient.Kube.Create(cmd.Context(), worktree)
		if err != nil {
			return fmt.Errorf("create mounted Worktree: %w", err)
		}

		worktreeClient := &repositoryclient.WorktreeClient{Client: clusterClient.Kube, Kubernetes: clusterClient.Kubernetes}

		err = worktreeClient.Wait(cmd.Context(), worktree, cmd.OutOrStdout())
		if err != nil {
			return cleanupGeneratedWorktree(cmd.Context(), clusterClient.Kube, worktree, err)
		}

		mount.WorktreeRef = &workspacesv1alpha1.LocalReference{Name: worktree.Name}
	}

	result, err := applyWorkspaceMounts(cmd.Context(), clusterClient.Kube, client.ObjectKeyFromObject(workspace), []workspacesv1alpha1.WorkspaceMount{mount},
		func(ctx context.Context, current *workspacesv1alpha1.Workspace) ([]string, error) {
			return stopForTopologyChange(ctx, clusterClient, current, options.force)
		})
	if err != nil {
		err = topologyChangeFailure(cmd, result.stoppedProcesses, err)

		if mount.WorktreeRef != nil {
			worktree := &repositoriesv1alpha1.Worktree{Name: mount.WorktreeRef.Name, Namespace: namespace}

			cleanupErr := clusterClient.Kube.Delete(cmd.Context(), worktree)
			if cleanupErr != nil {
				return errors.Join(err, fmt.Errorf("delete generated Worktree after mount failure: %w", cleanupErr))
			}
		}

		return err
	}

	return finishTopologyChange(cmd, clusterClient.Kube, result, options.noWait)
}

func generatedWorkspaceWorktree(
	workspace *workspacesv1alpha1.Workspace,
	repository *repositoriesv1alpha1.Repository,
	mountName string,
	accessModes []corev1.PersistentVolumeAccessMode,
) *repositoriesv1alpha1.Worktree {
	worktree := &repositoriesv1alpha1.Worktree{
		Name: boundedName(workspace.Name + "-" + mountName), Namespace: repository.Namespace, Labels: map[string]string{
			worktreeobj.EagerLabel: "true",
		},
		Spec: repositoriesv1alpha1.WorktreeSpec{
			RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repository.Name}, Branch: "rc/" + workspace.Name + "/" + mountName,
		},
	}
	if len(accessModes) > 0 {
		worktree.Spec.Storage = &repositoriesv1alpha1.WorktreeStorageSpec{
			AccessModes: append([]corev1.PersistentVolumeAccessMode(nil), accessModes...),
		}
	}

	worktreeobj.InitializeGenerated(workspace, worktree)

	return worktree
}

func mountWorktree(cmd *cobra.Command, kubeconfigFlags *kubeconfig.Flags, selectors []string, options mountOptions) error {
	config, namespace, contextName, err := kubeconfigFlags.ResolveWithIdentity()
	if err != nil {
		return err
	}

	clusterClient, err := cluster.New(config)
	if err != nil {
		return err
	}

	workspace, err := selectedWorkspace(cmd.Context(), clusterClient.Kube, namespace, contextName, options.workspace)
	if err != nil {
		return err
	}

	result, err := applyWorktreeMounts(cmd.Context(), clusterClient.Kube, workspace, namespace, selectors, options,
		func(ctx context.Context, current *workspacesv1alpha1.Workspace) ([]string, error) {
			return stopForTopologyChange(ctx, clusterClient, current, options.force)
		})
	if err != nil {
		return topologyChangeFailure(cmd, result.stoppedProcesses, err)
	}

	return finishTopologyChange(cmd, clusterClient.Kube, result, options.noWait)
}

// applyWorktreeMounts mounts every selected Worktree in one Workspace update.
// Each selector is WORKTREE or REPOSITORY/WORKTREE, optionally followed by
// =PATH; --name and --path apply only when a single Worktree is selected.
func applyWorktreeMounts(
	ctx context.Context,
	kubeClient client.Client,
	workspace *workspacesv1alpha1.Workspace,
	namespace string,
	selectors []string,
	options mountOptions,
	stop workspaceStopper,
) (workspaceMountResult, error) {
	if len(selectors) > 1 && options.name != "" {
		return workspaceMountResult{}, errors.New("--name needs exactly one Worktree")
	}

	if len(selectors) > 1 && options.path != "" {
		return workspaceMountResult{}, errors.New("--path needs exactly one Worktree; use WORKTREE=PATH")
	}

	mounts := make([]workspacesv1alpha1.WorkspaceMount, 0, len(selectors))
	for _, selector := range selectors {
		name, mountPath, hasPath := strings.Cut(selector, "=")
		if hasPath && mountPath == "" {
			return workspaceMountResult{}, fmt.Errorf("worktree %q has an empty path after =", name)
		}

		if hasPath && options.path != "" {
			return workspaceMountResult{}, fmt.Errorf("--path cannot be combined with %q", selector)
		}

		repositorySelector := ""
		if slash := strings.LastIndex(name, "/"); slash >= 0 {
			repositorySelector = name[:slash]
			name = name[slash+1:]
		}

		worktree := new(repositoriesv1alpha1.Worktree)

		err := kubeClient.Get(ctx, client.ObjectKey{Name: name, Namespace: namespace}, worktree)
		if err != nil {
			return workspaceMountResult{}, fmt.Errorf("get Worktree %q: %w", name, err)
		}

		if repositorySelector != "" {
			repository, err := repositoryclient.ResolveRepository(ctx, kubeClient, namespace, repositorySelector)
			if err != nil {
				return workspaceMountResult{}, err
			}

			if worktree.Spec.RepositoryRef.Name != repository.Name {
				return workspaceMountResult{}, fmt.Errorf("worktree %q belongs to Repository %q, not %q", worktree.Name, worktree.Spec.RepositoryRef.Name, repository.Name)
			}
		}

		mountName := options.name
		if mountName == "" {
			mountName = worktree.Name
		}

		if !hasPath {
			mountPath = options.path
		}

		if mountPath == "" {
			mountPath = mountName
		}

		mounts = append(mounts, workspacesv1alpha1.WorkspaceMount{
			Name: mountName, Path: mountPath, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name}, ReadOnly: options.readOnly,
		})
	}

	return applyWorkspaceMounts(ctx, kubeClient, client.ObjectKeyFromObject(workspace), mounts, stop)
}

func validateWorkspaceMount(workspace *workspacesv1alpha1.Workspace, mount workspacesv1alpha1.WorkspaceMount) error {
	if !workspace.DeletionTimestamp.IsZero() {
		return fmt.Errorf("workspace %q is being deleted", workspace.Name)
	}

	if problems := validation.IsDNS1123Label(mount.Name); len(problems) > 0 {
		return fmt.Errorf("invalid workspace mount name %q: %s", mount.Name, problems[0])
	}

	rel, err := fspath.NewRel(mount.Path)
	if err != nil || rel.IsZero() {
		return fmt.Errorf("workspace mount %q has invalid path %q", mount.Name, mount.Path)
	}

	for _, existing := range workspace.Spec.Mounts {
		if existing.Name == mount.Name || existing.Path == mount.Path {
			return fmt.Errorf("workspace mount name or path %q already exists", mount.Name)
		}
	}

	return nil
}

// applyWorkspaceMounts adds mounts to the Workspace in one update, so they
// share one generation and either all stay or all roll back.
func applyWorkspaceMounts(
	ctx context.Context,
	kubeClient client.Client,
	key client.ObjectKey,
	mounts []workspacesv1alpha1.WorkspaceMount,
	stop workspaceStopper,
) (workspaceMountResult, error) {
	current := new(workspacesv1alpha1.Workspace)
	// The controller and other clients write the Workspace too, so read,
	// validate, and append again when the update loses that race.
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current = new(workspacesv1alpha1.Workspace)

		err := kubeClient.Get(ctx, key, current)
		if err != nil {
			return fmt.Errorf("get Workspace before mount: %w", err)
		}
		// Validating against the growing list also rejects two new mounts that
		// share a name or path.
		for _, mount := range mounts {
			err := validateWorkspaceMount(current, mount)
			if err != nil {
				return err
			}

			err = validateWorkspaceMountSource(ctx, kubeClient, current, mount)
			if err != nil {
				return err
			}

			current.Spec.Mounts = append(current.Spec.Mounts, mount)
		}

		err = kubeClient.Update(ctx, current)
		if err != nil {
			return fmt.Errorf("update Workspace mounts: %w", err)
		}

		return nil
	})
	if err != nil {
		return workspaceMountResult{}, err
	}

	err = kubeClient.Get(ctx, key, current)
	if err != nil {
		return workspaceMountResult{}, fmt.Errorf("get updated Workspace generation: %w", err)
	}

	writers := make([]string, 0)

	hot := current.Spec.OS == "" || current.Spec.OS == corev1.Linux
	for _, mount := range mounts {
		err := validateWorkspaceMountSource(ctx, kubeClient, current, mount)
		if err != nil {
			return workspaceMountResult{}, rollbackWorkspaceMounts(ctx, kubeClient, key, mounts, err)
		}

		mountWriters, err := otherWorktreeWriters(ctx, kubeClient, current, mount)
		if err != nil {
			return workspaceMountResult{}, rollbackWorkspaceMounts(ctx, kubeClient, key, mounts, err)
		}

		writers = append(writers, mountWriters...)

		if !hot {
			continue
		}

		if mount.WorktreeRef == nil {
			hot = false
			continue
		}

		worktree := new(repositoriesv1alpha1.Worktree)

		err = kubeClient.Get(ctx, client.ObjectKey{Name: mount.WorktreeRef.Name, Namespace: current.Namespace}, worktree)
		if err != nil {
			return workspaceMountResult{}, rollbackWorkspaceMounts(ctx, kubeClient, key, mounts, err)
		}

		hot = meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady) && !worktreeobj.Deferred(worktree)
	}

	if hot {
		return workspaceMountResult{workspace: current, writers: writers}, nil
	}

	stopped, err := stop(ctx, current)

	result := workspaceMountResult{workspace: current, stoppedProcesses: stopped, writers: writers}
	if err != nil {
		return result, rollbackWorkspaceMounts(ctx, kubeClient, key, mounts, err)
	}

	return result, nil
}

// otherWorktreeWriters reports, without reserving anything, the writers that
// currently hold a Worktree this mount would write. Admission happens in the
// Workspace controller; a conflict surfaces there as Ready=False WorktreeInUse.
func otherWorktreeWriters(ctx context.Context, kubeClient client.Client, workspace *workspacesv1alpha1.Workspace, mount workspacesv1alpha1.WorkspaceMount) ([]string, error) {
	if mount.ReadOnly || mount.WorktreeRef == nil {
		return nil, nil
	}

	worktree := new(repositoriesv1alpha1.Worktree)

	err := kubeClient.Get(ctx, client.ObjectKey{Name: mount.WorktreeRef.Name, Namespace: workspace.Namespace}, worktree)
	if err != nil {
		return nil, fmt.Errorf("get Worktree %q holders: %w", mount.WorktreeRef.Name, err)
	}

	state, err := worktreeobj.Decode(worktree)
	if err != nil {
		return nil, err
	}

	writers := make([]string, 0)

	for _, holder := range state.Holders {
		if holder.Mode == worktreeobj.Write && holder.UID != workspace.UID {
			writers = append(writers, holder.Kind+"/"+holder.Name)
		}
	}

	return writers, nil
}

func rollbackWorkspaceMounts(
	ctx context.Context,
	kubeClient client.Client,
	key client.ObjectKey,
	mounts []workspacesv1alpha1.WorkspaceMount,
	cause error,
) error {
	names := lo.Map(mounts, func(mount workspacesv1alpha1.WorkspaceMount, _ int) string { return mount.Name })

	_, err := removeWorkspaceMounts(ctx, kubeClient, key, names...)
	if err != nil {
		return errors.Join(cause, fmt.Errorf("roll back Workspace mount: %w", err))
	}

	return cause
}

// removeWorkspaceMounts removes the mounts with the given names from the
// Workspace at key in one update, reading the Workspace again when the update
// conflicts with another writer, and returns the updated Workspace. It fails
// when the Workspace has none of the names.
func removeWorkspaceMounts(ctx context.Context, kubeClient client.Client, key client.ObjectKey, names ...string) (*workspacesv1alpha1.Workspace, error) {
	current := new(workspacesv1alpha1.Workspace)

	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current = new(workspacesv1alpha1.Workspace)

		err := kubeClient.Get(ctx, key, current)
		if err != nil {
			return fmt.Errorf("get Workspace before unmount: %w", err)
		}

		mounts := lo.Reject(current.Spec.Mounts, func(mount workspacesv1alpha1.WorkspaceMount, _ int) bool {
			return slices.Contains(names, mount.Name)
		})
		if len(mounts) == len(current.Spec.Mounts) {
			return fmt.Errorf("workspace %q has no mount %s", current.Name, strings.Join(lo.Map(names, func(name string, _ int) string { return strconv.Quote(name) }), ", "))
		}

		current.Spec.Mounts = mounts

		err = kubeClient.Update(ctx, current)
		if err != nil {
			return fmt.Errorf("update Workspace mounts: %w", err)
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return current, nil
}

func validateWorkspaceMountSource(ctx context.Context, kubeClient client.Client, workspace *workspacesv1alpha1.Workspace, mount workspacesv1alpha1.WorkspaceMount) error {
	if mount.RepositoryRef != nil {
		repository := new(repositoriesv1alpha1.Repository)

		key := client.ObjectKey{Name: mount.RepositoryRef.Name, Namespace: workspace.Namespace}

		err := kubeClient.Get(ctx, key, repository)
		if err != nil {
			return fmt.Errorf("get mounted Repository %q: %w", mount.RepositoryRef.Name, err)
		}

		if !conditions.ReadyAtGeneration(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady, repository.Generation, repository.Status.ObservedGeneration) || repository.Status.VolumeClaimName == "" {
			return fmt.Errorf("repository %q is not Ready", repository.Name)
		}

		return nil
	}

	if mount.WorktreeRef == nil {
		return fmt.Errorf("workspace mount %q has no source", mount.Name)
	}

	worktree := new(repositoriesv1alpha1.Worktree)

	key := client.ObjectKey{Name: mount.WorktreeRef.Name, Namespace: workspace.Namespace}

	err := kubeClient.Get(ctx, key, worktree)
	if err != nil {
		return fmt.Errorf("get mounted Worktree %q: %w", mount.WorktreeRef.Name, err)
	}

	if worktreeobj.MountsClosed(worktree) {
		return fmt.Errorf("worktree %q is being deleted", worktree.Name)
	}

	ready := meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
	worktreeReady := ready != nil && ready.Status == metav1.ConditionTrue && ready.ObservedGeneration >= worktree.Generation
	volumeReady := meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionVolumeReady)
	// Deferred checkouts become Ready only after their owner's writable mount
	// starts the initializer. Accept current volume readiness for that transition.
	canInitialize := worktreeobj.Deferred(worktree) &&
		worktree.Labels[worktreeobj.GeneratedForLabel] == workspace.Name && !mount.ReadOnly &&
		volumeReady != nil && volumeReady.Status == metav1.ConditionTrue && volumeReady.ObservedGeneration >= worktree.Generation
	if worktree.Status.ObservedGeneration < worktree.Generation || (!worktreeReady && !canInitialize) || worktree.Status.VolumeClaimName == "" {
		return fmt.Errorf("worktree %q is not Ready", worktree.Name)
	}

	return nil
}

func cleanupGeneratedWorktree(ctx context.Context, kubeClient client.Client, worktree *repositoriesv1alpha1.Worktree, cause error) error {
	err := kubeClient.Delete(ctx, worktree)
	if err != nil && !apierrors.IsNotFound(err) {
		return errors.Join(cause, fmt.Errorf("delete generated Worktree after bootstrap failure: %w", err))
	}

	return cause
}

func newUnmountCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var (
		force  bool
		noWait bool
	)

	cmd := &cobra.Command{
		Use: "unmount WORKSPACE MOUNT", Short: "Remove a code mount from a Workspace", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			workspace := new(workspacesv1alpha1.Workspace)

			err = clusterClient.Kube.Get(cmd.Context(), client.ObjectKey{Name: args[0], Namespace: namespace}, workspace)
			if err != nil {
				return fmt.Errorf("get: %w", err)
			}

			found := false

			for _, mount := range workspace.Spec.Mounts {
				if mount.Name == args[1] {
					found = true
					break
				}
			}

			if !found {
				return fmt.Errorf("workspace %q has no mount %q", workspace.Name, args[1])
			}

			stopped, err := stopForTopologyChange(cmd.Context(), clusterClient, workspace, force)
			if err != nil {
				return topologyChangeFailure(cmd, stopped, err)
			}

			current, err := removeWorkspaceMounts(cmd.Context(), clusterClient.Kube, client.ObjectKeyFromObject(workspace), args[1])
			if err != nil {
				return topologyChangeFailure(cmd, stopped, err)
			}

			err = clusterClient.Kube.Get(cmd.Context(), client.ObjectKeyFromObject(current), current)
			if err != nil {
				return topologyChangeFailure(cmd, stopped, fmt.Errorf("get updated Workspace generation: %w", err))
			}

			return finishTopologyChange(cmd, clusterClient.Kube, workspaceMountResult{workspace: current, stoppedProcesses: stopped}, noWait)
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "Stop active processes before replacing topology")
	cmd.Flags().BoolVar(&noWait, "no-wait", false, "Return without waiting for the mount update")

	return cmd
}

func newStateCommand(kubeconfigFlags *kubeconfig.Flags, running bool) *cobra.Command {
	var force bool

	verb := "stop"
	short := "Suspend a Workspace runtime while retaining storage"

	if running {
		verb = "start"
		short = "Start a suspended Workspace runtime"
	}

	cmd := &cobra.Command{
		Use: verb + " NAME", Short: short, Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			workspace := new(workspacesv1alpha1.Workspace)

			key := client.ObjectKey{Name: args[0], Namespace: namespace}

			err = clusterClient.Kube.Get(cmd.Context(), key, workspace)
			if err != nil {
				return fmt.Errorf("get: %w", err)
			}

			if !running {
				stopped, err := stopForTopologyChange(cmd.Context(), clusterClient, workspace, force)
				if err != nil {
					return topologyChangeFailure(cmd, stopped, err)
				}

				err = clusterClient.Kube.Get(cmd.Context(), key, workspace)
				if err != nil {
					return topologyChangeFailure(cmd, stopped, err)
				}

				workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended

				err = clusterClient.Kube.Update(cmd.Context(), workspace)
				if err != nil {
					return topologyChangeFailure(cmd, stopped, err)
				}

				return reportStoppedProcesses(cmd, stopped)
			} else {
				workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
			}

			return clusterClient.Kube.Update(cmd.Context(), workspace)
		},
	}
	if !running {
		cmd.Flags().BoolVar(&force, "force", false, "Stop active processes before suspension")
	}

	return cmd
}

func newDeleteCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var force bool

	var deprecatedCascade bool // Only whether the flag was set matters.

	cmd := &cobra.Command{
		Use: "delete NAME", Short: "Delete a Workspace and its owned runtime state", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			workspace := new(workspacesv1alpha1.Workspace)

			err = clusterClient.Kube.Get(cmd.Context(), client.ObjectKey{Name: args[0], Namespace: namespace}, workspace)
			if err != nil {
				return fmt.Errorf("get: %w", err)
			}

			return deleteWorkspace(cmd, clusterClient.Kube, workspace, cmd.Flags().Changed("cascade-created-worktrees"),
				func(ctx context.Context, current *workspacesv1alpha1.Workspace) ([]string, error) {
					return stopForTopologyChange(ctx, clusterClient, current, force)
				})
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "Stop active processes before deletion")
	cmd.Flags().BoolVar(&deprecatedCascade, "cascade-created-worktrees", false, "Deprecated: owned Worktrees always cascade; label-only legacy Worktrees are retained")

	return cmd
}

// deleteWorkspace reports lifecycle effects before stopping processes, then lets
// Kubernetes GC cascade through owner UIDs. Labels never authorize a DELETE.
func deleteWorkspace(cmd *cobra.Command, kubeClient client.Client, workspace *workspacesv1alpha1.Workspace, cascade bool, stop workspaceStopper) error {
	if cascade {
		_, err := fmt.Fprintln(cmd.ErrOrStderr(), "--cascade-created-worktrees is deprecated: Workspace-owned Worktrees always cascade; legacy label-only Worktrees are retained")
		if err != nil {
			return fmt.Errorf("fprintln: %w", err)
		}
	}

	report, err := reviewWorkspaceDeletion(cmd.Context(), kubeClient, workspace)
	if err != nil {
		return err
	}

	for _, line := range report {
		_, err := fmt.Fprintln(cmd.ErrOrStderr(), line)
		if err != nil {
			return fmt.Errorf("fprintln: %w", err)
		}
	}

	stopped, err := stop(cmd.Context(), workspace)
	if err != nil {
		return topologyChangeFailure(cmd, stopped, err)
	}

	current := new(workspacesv1alpha1.Workspace)

	err = kubeClient.Get(cmd.Context(), client.ObjectKeyFromObject(workspace), current)
	if err != nil {
		return topologyChangeFailure(cmd, stopped, err)
	}

	if current.UID != workspace.UID {
		return topologyChangeFailure(cmd, stopped, fmt.Errorf("workspace %q was replaced while stopping processes", workspace.Name))
	}

	currentReport, err := reviewWorkspaceDeletion(cmd.Context(), kubeClient, current)
	if err != nil {
		return topologyChangeFailure(cmd, stopped, err)
	}

	if !slices.Equal(report, currentReport) {
		return topologyChangeFailure(cmd, stopped, fmt.Errorf("workspace %q ownership or mount topology changed while stopping processes; review and retry deletion", workspace.Name))
	}
	// UID and resourceVersion preconditions prevent deleting a replacement or
	// a Workspace changed after the refreshed ownership report.
	uid, version := current.UID, current.ResourceVersion

	err = kubeClient.Delete(cmd.Context(), current, client.PropagationPolicy(metav1.DeletePropagationBackground), client.Preconditions{UID: &uid, ResourceVersion: &version})
	if err != nil {
		return topologyChangeFailure(cmd, stopped, err)
	}

	_, err = fmt.Fprintf(cmd.ErrOrStderr(), "workspace/%s deletion requested\n", workspace.Name)
	if err != nil {
		return fmt.Errorf("fprintf: %w", err)
	}

	return reportStoppedProcesses(cmd, stopped)
}

func reviewWorkspaceDeletion(ctx context.Context, kubeClient client.Client, workspace *workspacesv1alpha1.Workspace) ([]string, error) {
	list := new(repositoriesv1alpha1.WorktreeList)

	err := kubeClient.List(ctx, list, client.InNamespace(workspace.Namespace))
	if err != nil {
		return nil, fmt.Errorf("list: %w", err)
	}

	slices.SortFunc(list.Items, func(a, b repositoriesv1alpha1.Worktree) int { return strings.Compare(a.Name, b.Name) })

	report := make([]string, 0, len(list.Items))
	for index := range list.Items {
		worktree := &list.Items[index]
		if worktreeobj.IsOwnedBy(worktree, workspace) {
			blockers, err := worktreeobj.ListReferenceBlockers(ctx, kubeClient, workspace.Namespace, worktree.Name)
			if err != nil {
				return nil, err
			}

			blockers = slices.DeleteFunc(blockers, func(name string) bool { return name == workspace.Name })
			if len(blockers) > 0 {
				return nil, fmt.Errorf("worktree %q is also mounted by Workspaces %q; unmount there or run rcctl worktree detach %s --workspace %s before deleting the owner", worktree.Name, strings.Join(blockers, ", "), worktree.Name, workspace.Name)
			}

			report = append(report, "cascade delete worktree/"+worktree.Name+" (Workspace-owned; asynchronous GC)")

			continue
		}

		if worktree.Labels[worktreeobj.GeneratedForLabel] == workspace.Name {
			report = append(report, "retain worktree/"+worktree.Name+" (legacy label is not ownership; use worktree adopt explicitly)")
			continue
		}

		for _, mount := range workspace.Spec.Mounts {
			if mount.WorktreeRef != nil && mount.WorktreeRef.Name == worktree.Name {
				report = append(report, "retain worktree/"+worktree.Name+" (not owned by this Workspace)")
				break
			}
		}
	}

	return report, nil
}

func newPortForwardCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	return &cobra.Command{
		Use: "port-forward NAME LOCAL[:REMOTE]", Short: "Forward a local port to the Workspace Pod", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			workspace := new(workspacesv1alpha1.Workspace)

			err = clusterClient.Kube.Get(cmd.Context(), client.ObjectKey{Name: args[0], Namespace: namespace}, workspace)
			if err != nil {
				return fmt.Errorf("get: %w", err)
			}

			if workspace.Status.PodName == "" {
				return fmt.Errorf("workspace %q has no running Pod", workspace.Name)
			}

			roundTripper, upgrader, err := spdy.RoundTripperFor(clusterClient.Config)
			if err != nil {
				return fmt.Errorf("round tripper for: %w", err)
			}

			serverURL, err := url.Parse(clusterClient.Config.Host)
			if err != nil {
				return fmt.Errorf("parse: %w", err)
			}

			serverURL.Path = "/api/v1/namespaces/" + namespace + "/pods/" + workspace.Status.PodName + "/portforward"
			dialer := spdy.NewDialer(upgrader, &http.Client{Transport: roundTripper}, http.MethodPost, serverURL)

			port := args[1]
			if !strings.Contains(port, ":") {
				port += ":" + port
			}

			stop := make(chan struct{})
			ready := make(chan struct{})

			go func() { <-cmd.Context().Done(); close(stop) }()

			forwarder, err := portforward.New(dialer, []string{port}, stop, ready, cmd.OutOrStdout(), cmd.ErrOrStderr())
			if err != nil {
				return fmt.Errorf("new: %w", err)
			}

			return forwarder.ForwardPorts()
		},
	}
}

func newDefaultCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	return cli.NewDefaultCommand(kubeconfigFlags, "Set the XDG default Workspace for the current context and namespace", func(defaults *workspaceclient.Defaults, name string) {
		defaults.Workspace = name
	})
}

func newListCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	options := new(listOptions)
	cmd := &cobra.Command{
		Use: "list", Aliases: []string{"ls"}, Short: "List Workspaces in the current namespace", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			err := options.output.Validate(true)
			if err != nil {
				return err
			}

			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			list := new(workspacesv1alpha1.WorkspaceList)

			err = clusterClient.Kube.List(cmd.Context(), list, client.InNamespace(namespace))
			if err != nil {
				return fmt.Errorf("list: %w", err)
			}

			list.Items = workspaceListItems(list.Items)

			return options.output.PrintList(
				cmd.OutOrStdout(), list, clusterClient.Kube.Scheme(), workspaceListTable(list.Items, time.Now()),
			)
		},
	}
	options.output.AddFlags(cmd, true)

	return cmd
}

func newGetCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	return cli.NewGetCommand(kubeconfigFlags, "Workspace", func() *workspacesv1alpha1.Workspace { return new(workspacesv1alpha1.Workspace) }, workspaceDetailFields)
}

func workspaceListItems(workspaces []workspacesv1alpha1.Workspace) []workspacesv1alpha1.Workspace {
	items := slices.Clone(workspaces)
	slices.SortFunc(items, func(left workspacesv1alpha1.Workspace, right workspacesv1alpha1.Workspace) int {
		return strings.Compare(left.Name, right.Name)
	})

	return items
}

func workspaceListTable(workspaces []workspacesv1alpha1.Workspace, now time.Time) clioutput.Table {
	rows := make([][]any, 0, len(workspaces))
	for _, workspace := range workspaces {
		ready := meta.IsStatusConditionTrue(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		environment := workspaceEnvironmentSummary(workspace.Spec.Environments)

		age := clioutput.FormatAge(workspace.CreationTimestamp.Time, now)

		rows = append(rows, []any{
			workspace.Name, clioutput.ValueOrDash(string(workspace.Spec.DesiredState)), ready, workspace.Spec.EffectiveRetentionPolicy(),
			environment, clioutput.ValueOrDash(workspace.Status.RuntimeImage), clioutput.ValueOrDash(workspace.Status.PodName), age,
		})
	}

	return clioutput.Table{
		Columns: []clioutput.Column{
			{Name: "NAME", MaxWidth: 32}, {Name: "STATE"}, {Name: "READY"}, {Name: "RETENTION", Wide: true},
			{Name: "ENVIRONMENT", MaxWidth: 32, Wide: true}, {Name: "IMAGE", MaxWidth: 40, Flexible: true, Wide: true},
			{Name: "RUNTIME POD", MaxWidth: 40, Flexible: true}, {Name: "AGE"},
		},
		Rows: rows,
	}
}

// durationOrDisabled renders an optional lifecycle clock; nil disables it.
func durationOrDisabled(value *metav1.Duration) string {
	if value == nil {
		return "disabled"
	}

	return value.Duration.String()
}

func workspaceDetailFields(workspace *workspacesv1alpha1.Workspace) []clioutput.Field {
	storage := "-"
	if workspace.Spec.Storage != nil {
		storage = workspaceStorageSummary(*workspace.Spec.Storage)
	}

	automountToken := "default"
	if workspace.Spec.AutomountServiceAccountToken != nil {
		automountToken = strconv.FormatBool(*workspace.Spec.AutomountServiceAccountToken)
	}

	runtimeClass := "-"
	if workspace.Spec.RuntimeClassName != nil {
		runtimeClass = clioutput.ValueOrDash(*workspace.Spec.RuntimeClassName)
	}

	var podLabels, podAnnotations map[string]string
	if workspace.Spec.PodMetadata != nil {
		podLabels = workspace.Spec.PodMetadata.Labels
		podAnnotations = workspace.Spec.PodMetadata.Annotations
	}

	lifecycle := "-"
	if workspace.Spec.Lifecycle != nil {
		lifecycle = fmt.Sprintf("%d initialize, %d before-stop", len(workspace.Spec.Lifecycle.Initialize), len(workspace.Spec.Lifecycle.BeforeStop))
	}

	status := workspace.Status.Lifecycle
	if status == nil {
		status = &workspacesv1alpha1.WorkspaceLifecycleStatus{}
	}

	fields := []clioutput.Field{
		{Name: "Name", Value: workspace.Name},
		{Name: "Namespace", Value: workspace.Namespace},
		{Name: "Created", Value: clioutput.Timestamp(workspace.CreationTimestamp)},
		{Name: "Desired state", Value: clioutput.ValueOrDash(string(workspace.Spec.DesiredState))},
		{Name: "Ready", Value: meta.IsStatusConditionTrue(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)},
		{Name: "Retention policy", Value: string(workspace.Spec.EffectiveRetentionPolicy())},
		{Name: "Environments", Value: workspaceEnvironmentSummary(workspace.Spec.Environments)},
		{Name: "Pinned environments", Value: pinnedEnvironmentSummary(workspace.Status.Environments)},
		{Name: "Configured image", Value: clioutput.ValueOrDash(workspace.Spec.Image)},
		{Name: "Runtime image", Value: clioutput.ValueOrDash(workspace.Status.RuntimeImage)},
		{Name: "Storage", Value: storage},
		{Name: "Home volume", Value: clioutput.ValueOrDash(workspace.Status.HomeVolumeClaimName)},
		{Name: "Runtime Pod", Value: clioutput.ValueOrDash(workspace.Status.PodName)},
		{Name: "Default working directory", Value: clioutput.ValueOrDash(workspace.Spec.DefaultWorkingDirectory)},
		{Name: "Service account", Value: clioutput.ValueOrDash(workspace.Spec.ServiceAccountName)},
		{Name: "Automount service account token", Value: automountToken},
		{Name: "Runtime class", Value: runtimeClass},
		{Name: "Priority class", Value: clioutput.ValueOrDash(workspace.Spec.PriorityClassName)},
		{Name: "Pod labels", Value: podMetadataSummary(podLabels)},
		{Name: "Pod annotations", Value: podMetadataSummary(podAnnotations)},
		{Name: "Idle timeout", Value: durationOrDisabled(workspace.Spec.IdleTimeout)},
		{Name: "Max run duration", Value: durationOrDisabled(workspace.Spec.MaxRunDuration)},
		{Name: "Delete after suspended", Value: durationOrDisabled(workspace.Spec.DeleteAfterSuspended)},
		{Name: "Suspended at", Value: clioutput.OptionalTimestamp(workspace.Status.SuspendedAt)},
		{Name: "Active executions", Value: status.ActiveExecutions},
		{Name: "Idle suspend at", Value: clioutput.OptionalTimestamp(status.IdleSuspendAt)},
		{Name: "Max run suspend at", Value: clioutput.OptionalTimestamp(status.MaxRunSuspendAt)},
		{Name: "Running since", Value: clioutput.OptionalTimestamp(workspace.Status.RunningSince)},
		{Name: "Last automatic suspend", Value: clioutput.ValueOrDash(status.LastAutomaticSuspendReason)},
		{Name: "Delete at", Value: clioutput.OptionalTimestamp(status.DeleteAt)},
		{Name: "Mounts", Value: workspaceMountSummary(workspace.Spec.Mounts)},
		{Name: "Agent credentials", Value: workspaceReferenceNames(workspace.Spec.AgentCredentialRefs)},
		{Name: "Credentials", Value: workspaceReferenceNames(workspace.Spec.CredentialRefs)},
		{Name: "ConfigMaps", Value: workspaceReferenceNames(workspace.Spec.ConfigMapRefs)},
		{Name: "Secrets", Value: workspaceReferenceNames(workspace.Spec.SecretRefs)},
		{Name: "Environment variables", Value: workspaceEnvironmentNames(workspace.Spec.Env)},
		{Name: "Lifecycle", Value: lifecycle},
		{Name: "Services", Value: workspaceServiceSummary(workspace.Spec.Services)},
	}

	fields = append(fields, cli.ResolvedRuntimeFields(
		workspace.Status.Runtime,
		meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionRuntimeResolved),
		meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionOutdated),
	)...)

	return append(fields, clioutput.Field{Name: "Conditions", Value: clioutput.Conditions(workspace.Status.Conditions)})
}

// podMetadataSummary renders key=value pairs sorted by key.
func podMetadataSummary(values map[string]string) string {
	pairs := make([]string, 0, len(values))
	for _, key := range slices.Sorted(maps.Keys(values)) {
		pairs = append(pairs, key+"="+values[key])
	}

	return clioutput.ValueOrDash(strings.Join(pairs, ", "))
}

func workspaceEnvironmentNames(environment []corev1.EnvVar) string {
	names := lo.Map(environment, func(variable corev1.EnvVar, _ int) string { return variable.Name })

	return clioutput.ValueOrDash(strings.Join(names, ", "))
}

// workspaceServiceSummary names each service with its command. Environment
// values are left out, as for the Workspace env.
func workspaceServiceSummary(services []workspacesv1alpha1.WorkspaceService) string {
	summaries := lo.Map(services, func(service workspacesv1alpha1.WorkspaceService, _ int) string {
		return service.Name + " (" + strings.Join(service.Command, " ") + ")"
	})

	return clioutput.ValueOrDash(strings.Join(summaries, ", "))
}

func workspaceEnvironmentSummary(entries []workspacesv1alpha1.WorkspaceEnvironmentReference) string {
	summaries := lo.Map(entries, func(entry workspacesv1alpha1.WorkspaceEnvironmentReference, _ int) string {
		if entry.Default {
			return entry.Name + " (default)"
		}

		return entry.Name
	})

	return clioutput.ValueOrDash(strings.Join(summaries, ", "))
}

func pinnedEnvironmentSummary(pinned []workspacesv1alpha1.PinnedEnvironment) string {
	summaries := lo.Map(pinned, func(environment workspacesv1alpha1.PinnedEnvironment, _ int) string {
		return fmt.Sprintf("%s@%d (%s)", environment.Name, environment.Revision, clioutput.ValueOrDash(string(environment.Materialization)))
	})

	return clioutput.ValueOrDash(strings.Join(summaries, ", "))
}

func workspaceStorageSummary(storage workspacesv1alpha1.PersistentStorageSpec) string {
	modes := lo.Map(storage.AccessModes, func(mode corev1.PersistentVolumeAccessMode, _ int) string { return string(mode) })

	return fmt.Sprintf("class=%s, size=%s, access=%s", clioutput.ValueOrDash(storage.StorageClassName), storage.Size.String(), clioutput.ValueOrDash(strings.Join(modes, ",")))
}

func workspaceMountSummary(mounts []workspacesv1alpha1.WorkspaceMount) string {
	summaries := lo.Map(mounts, func(mount workspacesv1alpha1.WorkspaceMount, _ int) string {
		source := "-"
		if mount.WorktreeRef != nil {
			source = "worktree/" + mount.WorktreeRef.Name
		}

		if mount.RepositoryRef != nil {
			source = "repository/" + mount.RepositoryRef.Name
		}

		return fmt.Sprintf("%s=%s@%s (readOnly=%t)", mount.Name, source, mount.Path, mount.ReadOnly)
	})

	return clioutput.ValueOrDash(strings.Join(summaries, ", "))
}

func workspaceReferenceNames(references []workspacesv1alpha1.LocalReference) string {
	names := lo.Map(references, func(reference workspacesv1alpha1.LocalReference, _ int) string { return reference.Name })

	return clioutput.ValueOrDash(strings.Join(names, ", "))
}

func selectedWorkspace(ctx context.Context, kubeClient client.Client, namespace string, contextName string, explicit string) (*workspacesv1alpha1.Workspace, error) {
	name := explicit
	if name == "" {
		path, err := workspaceclient.DefaultConfigPath()
		if err != nil {
			return nil, err
		}

		defaults, err := (workspaceclient.DefaultStore{Path: path}).Get(contextName, namespace)
		if err != nil {
			return nil, err
		}

		name = defaults.Workspace
	}

	if name == "" {
		return nil, errors.New("select a Workspace with --workspace or rcctl workspace default")
	}

	workspace := new(workspacesv1alpha1.Workspace)

	err := kubeClient.Get(ctx, client.ObjectKey{Name: name, Namespace: namespace}, workspace)
	if err != nil {
		return nil, fmt.Errorf("get Workspace %q: %w", name, err)
	}

	return workspace, nil
}

func stopForTopologyChange(ctx context.Context, clusterClient *cluster.Client, workspace *workspacesv1alpha1.Workspace, force bool) ([]string, error) {
	processes := new(workspacesv1alpha1.WorkspaceExecList)

	err := clusterClient.Kube.List(ctx, processes, client.InNamespace(workspace.Namespace))
	if err != nil {
		return nil, fmt.Errorf("list: %w", err)
	}

	stopped := make([]string, 0)
	processClient := &workspaceclient.ProcessClient{Kube: clusterClient.Kube, Runtime: clusterClient.Processes, Config: clusterClient.Config}

	for index := range processes.Items {
		process := &processes.Items[index]
		if process.Spec.TargetRef.Kind != workspacesv1alpha1.WorkspaceExecTargetWorkspace || process.Spec.TargetRef.Name != workspace.Name || process.Status.Phase.Terminal() {
			continue
		}

		if !force {
			slices.Sort(stopped)
			return stopped, fmt.Errorf("workspace %q has active WorkspaceExec %q; use --force", workspace.Name, process.Name)
		}

		err := processClient.Stop(ctx, process)
		if err != nil {
			slices.Sort(stopped)
			return stopped, err
		}

		stopped = append(stopped, process.Name)

		_, err = processClient.WaitUntilTerminal(ctx, process)
		if err != nil {
			slices.Sort(stopped)
			return stopped, err
		}
	}

	slices.Sort(stopped)

	return stopped, nil
}

func waitWorkspaceReady(ctx context.Context, kubeClient client.Client, workspace *workspacesv1alpha1.Workspace, warn func(string)) error {
	return waitWorkspaceGenerationReady(ctx, kubeClient, workspace, workspace.Generation, warn)
}

// waitWorkspaceGenerationReady waits until the Workspace is Ready for
// generation. A runtime Pod that cannot be scheduled does not end the wait,
// because an autoscaling cluster reports every new Pod that way until a node
// joins: warn, when not nil, receives the scheduler's message once, and a wait
// that ends with the context while the Pod is still unschedulable returns it.
func waitWorkspaceGenerationReady(ctx context.Context, kubeClient client.Client, workspace *workspacesv1alpha1.Workspace, generation int64, warn func(string)) error {
	unschedulable := ""

	err := cli.WaitUntil(ctx, cli.DefaultPollInterval, func(ctx context.Context) (bool, error) {
		current := new(workspacesv1alpha1.Workspace)

		err := kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), current)
		if err != nil {
			return false, fmt.Errorf("get: %w", err)
		}

		readiness := workspaceclient.ClassifyReadiness(current, generation)
		if readiness.State != workspaceclient.ReadinessUnschedulable {
			unschedulable = ""
		}

		switch readiness.State {
		case workspaceclient.ReadinessReady:
			return true, nil
		case workspaceclient.ReadinessWorktreeInUse:
			return false, &worktreeInUseError{workspace: current.Name, message: readiness.Condition.Message}
		case workspaceclient.ReadinessAdmissionRejected:
			return false, admissionRejectedError(current.Name, readiness.Condition.Message)
		case workspaceclient.ReadinessRuntimeUnresolved:
			return false, fmt.Errorf("workspace %q runtime cannot be resolved for generation %d: %s: %s", current.Name, generation, readiness.Condition.Reason, readiness.Condition.Message)
		case workspaceclient.ReadinessUnschedulable:
			if unschedulable == "" && warn != nil {
				warn("warning: workspace/" + current.Name + " keeps waiting for a node that can run it; check its resource requests and node selector: " + readiness.Condition.Message)
			}

			unschedulable = readiness.Condition.Message

			return false, nil
		case workspaceclient.ReadinessFailed:
			return false, fmt.Errorf("workspace %q runtime failed for generation %d: %s", current.Name, generation, readiness.Condition.Message)
		default:
			return false, nil
		}
	})
	if err != nil && unschedulable != "" && ctx.Err() != nil {
		return fmt.Errorf("workspace %q stayed Pending: %s: %w", workspace.Name, unschedulable, err)
	}

	return err
}

func waitWorkspaceGenerationSuspended(ctx context.Context, kubeClient client.Client, workspace *workspacesv1alpha1.Workspace, generation int64) error {
	return cli.WaitUntil(ctx, cli.DefaultPollInterval, func(ctx context.Context) (bool, error) {
		current := new(workspacesv1alpha1.Workspace)

		err := kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), current)
		if err != nil {
			return false, fmt.Errorf("get: %w", err)
		}

		if current.Spec.DesiredState != workspacesv1alpha1.WorkspaceDesiredStateSuspended {
			return true, nil
		}

		if current.Status.ObservedGeneration < generation {
			return false, nil
		}

		if workspaceobj.IsSuspendedConfirmed(current) {
			return true, nil
		}

		ready := meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		if ready != nil && ready.ObservedGeneration >= generation && ready.Status == metav1.ConditionFalse && !workspaceclient.ReadinessTransient(ready.Reason) {
			return false, fmt.Errorf("workspace %q failed while suspended for generation %d: %s", current.Name, generation, ready.Message)
		}

		return false, nil
	})
}

// admissionRejectedError ends a wait the API server would keep failing. The
// controller keeps retrying, so the Workspace still starts once the cause clears.
func admissionRejectedError(workspace, message string) error {
	return fmt.Errorf("workspace %q cannot start until the cause is fixed; rc keeps retrying: %s", workspace, message)
}

// reasonWorktreeInUse is the Workspace Ready reason for a writable mount whose
// Worktree another writer holds. The mount stays in spec and starts later.
const reasonWorktreeInUse = workspaceobj.ReasonWorktreeInUse

// worktreeInUseError ends a wait: the mount is accepted but pending.
type worktreeInUseError struct {
	workspace string
	message   string
}

func (e *worktreeInUseError) Error() string {
	return fmt.Sprintf("workspace %q mount is waiting: %s", e.workspace, e.message)
}

func finishTopologyChange(cmd *cobra.Command, kubeClient client.Client, result workspaceMountResult, noWait bool) error {
	err := reportStoppedProcesses(cmd, result.stoppedProcesses)
	if err != nil {
		return err
	}

	if len(result.writers) > 0 {
		_, err := fmt.Fprintf(cmd.ErrOrStderr(), "warning: the Worktree is held for writing by %s; workspace/%s reports Ready=False reason %s until it is released (check: rcctl workspace get %s)\n",
			strings.Join(result.writers, ", "), result.workspace.Name, reasonWorktreeInUse, result.workspace.Name)
		if err != nil {
			return fmt.Errorf("fprintf: %w", err)
		}
	}

	if noWait {
		_, err := fmt.Fprintf(cmd.ErrOrStderr(), "workspace/%s topology updated; runtime reconciliation pending\n", result.workspace.Name)
		if err != nil {
			return fmt.Errorf("fprintf: %w", err)
		}

		return nil
	}

	indicator := progress.Start(cmd.ErrOrStderr(), "waiting for Workspace mount update...")
	defer indicator.Stop()

	if result.workspace.Spec.DesiredState == workspacesv1alpha1.WorkspaceDesiredStateSuspended {
		err = waitWorkspaceGenerationSuspended(cmd.Context(), kubeClient, result.workspace, result.workspace.Generation)
		if err != nil {
			return err
		}

		indicator.Stop()

		_, err = fmt.Fprintf(cmd.ErrOrStderr(), "workspace/%s topology updated (suspended)\n", result.workspace.Name)
		if err != nil {
			return fmt.Errorf("fprintf: %w", err)
		}

		return nil
	}

	err = waitWorkspaceGenerationReady(cmd.Context(), kubeClient, result.workspace, result.workspace.Generation, indicator.Warn)
	if err != nil {
		if inUse, ok := errors.AsType[*worktreeInUseError](err); ok {
			indicator.Stop()

			_, printErr := fmt.Fprintf(cmd.ErrOrStderr(), "workspace/%s topology updated; %s (check: rcctl workspace get %s)\n", result.workspace.Name, inUse.message, result.workspace.Name)
			if printErr != nil {
				return fmt.Errorf("fprintf: %w", printErr)
			}

			return nil
		}

		return err
	}

	current := new(workspacesv1alpha1.Workspace)

	err = kubeClient.Get(cmd.Context(), client.ObjectKeyFromObject(result.workspace), current)
	if err != nil {
		return fmt.Errorf("get ready Workspace runtime: %w", err)
	}

	_, err = fmt.Fprintf(cmd.ErrOrStderr(), "workspace/%s runtime pod/%s Ready for generation %d\n", current.Name, current.Status.PodName, result.workspace.Generation)
	if err != nil {
		return fmt.Errorf("fprintf: %w", err)
	}

	return nil
}

func reportStoppedProcesses(cmd *cobra.Command, stopped []string) error {
	for _, name := range stopped {
		_, err := fmt.Fprintf(cmd.ErrOrStderr(), "execution/%s stopped\n", name)
		if err != nil {
			return fmt.Errorf("fprintf: %w", err)
		}
	}

	return nil
}

func topologyChangeFailure(cmd *cobra.Command, stopped []string, cause error) error {
	err := reportStoppedProcesses(cmd, stopped)
	if err != nil {
		return errors.Join(cause, err)
	}

	return cause
}

func boundedName(name string) string {
	if len(name) <= 63 {
		return strings.Trim(name, "-")
	}

	return strings.TrimRight(name[:63], "-")
}

func boolPointer(value bool) *bool {
	return &value
}
