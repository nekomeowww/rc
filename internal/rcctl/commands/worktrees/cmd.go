package worktrees

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/internal/rcctl/cli"
	repositoryclient "github.com/nekomeowww/rc/internal/rcctl/client/repositories"
	"github.com/nekomeowww/rc/internal/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	clioutput "github.com/nekomeowww/rc/pkg/output"
)

type addOptions struct {
	repository   string
	name         string
	branch       string
	resetBranch  string
	ref          string
	detach       bool
	orphan       bool
	noCheckout   bool
	lock         bool
	lockReason   string
	storageClass string
	size         string
	accessModes  []string
	wait         bool
	labels       cli.LabelOptions
}

type worktreeListRow struct {
	name       string
	ready      bool
	repository string
	volume     string
	path       string
}

// Register attaches Worktree commands to the root command.
func Register(root *cobra.Command, kubeconfigFlags *kubeconfig.Flags) {
	worktreeCommand := NewCommand()
	worktreeCommand.AddCommand(newAddCommand(kubeconfigFlags))
	worktreeCommand.AddCommand(newListCommand(kubeconfigFlags))
	worktreeCommand.AddCommand(newGetCommand(kubeconfigFlags))
	worktreeCommand.AddCommand(newRetryCommand(kubeconfigFlags))
	worktreeCommand.AddCommand(newDeleteCommand(kubeconfigFlags))
	worktreeCommand.AddCommand(newOwnershipCommand(kubeconfigFlags, false), newOwnershipCommand(kubeconfigFlags, true))
	worktreeCommand.AddCommand(newExecCommand(kubeconfigFlags))
	root.AddCommand(worktreeCommand)
}

func newDeleteCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	cmd := &cobra.Command{
		Use: "delete NAME", Aliases: []string{"remove", "rm"}, Short: "Delete an unmounted Worktree and its owned bootstrap resources", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			holders, err := runWorktreeDelete(cmd.Context(), clusterClient.Kube, namespace, args[0])
			if err != nil {
				return err
			}

			_, err = fmt.Fprintf(cmd.ErrOrStderr(), "worktree.repositories.rc.ayaka.io/%s deletion requested\n", args[0])
			if err != nil {
				return fmt.Errorf("fprintf: %w", err)
			}

			if len(holders) == 0 {
				return nil
			}

			names := lo.Map(holders, func(holder holdset.Holder, _ int) string { return holder.Kind + "/" + holder.Name })

			_, err = fmt.Fprintf(cmd.ErrOrStderr(), "deletion waits for %s to release it; check the DeletionBlocked condition with: kubectl get worktree %s -o wide\n", strings.Join(names, ", "), args[0])
			if err != nil {
				return fmt.Errorf("fprintf: %w", err)
			}

			return nil
		},
	}

	return cmd
}

// runWorktreeDelete refuses while a Workspace spec mounts the Worktree, then
// requests deletion. It takes no reservation: the controller closes the
// Worktree's admission fence and waits for admitted holders, publishing what
// it waits for as DeletionBlocked. It returns the holders observed before
// the DELETE so the caller can say what deletion will wait for.
func runWorktreeDelete(ctx context.Context, kubeClient client.Client, namespace string, name string) ([]holdset.Holder, error) {
	worktree := new(repositoriesv1alpha1.Worktree)

	key := client.ObjectKey{Namespace: namespace, Name: name}

	err := kubeClient.Get(ctx, key, worktree)
	if err != nil {
		return nil, fmt.Errorf("get Worktree %q: %w", name, err)
	}

	if !controllerutil.ContainsFinalizer(worktree, worktreeobj.DeletionFinalizer) {
		before := worktree.DeepCopy()
		controllerutil.AddFinalizer(worktree, worktreeobj.DeletionFinalizer)

		err := kubeClient.Patch(ctx, worktree, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
		if err != nil {
			return nil, fmt.Errorf("protect Worktree %q deletion: %w", name, err)
		}
	}

	refs, err := worktreeobj.ListMountReferences(ctx, kubeClient, namespace, name)
	if err != nil {
		return nil, err
	}

	if len(refs) > 0 {
		return nil, mountedWorktreeError(name, refs)
	}

	state, err := worktreeobj.Decode(worktree)
	if err != nil {
		return nil, err
	}

	err = kubeClient.Delete(ctx, worktree, client.Preconditions{UID: &worktree.UID})
	if err != nil {
		return nil, fmt.Errorf("delete Worktree %q: %w", name, err)
	}

	return state.Holders, nil
}

func mountedWorktreeError(name string, refs []worktreeobj.MountReference) error {
	workspaces := make([]string, 0, len(refs))
	unmountCommands := make([]string, 0, len(refs))

	for _, ref := range refs {
		if !slices.Contains(workspaces, ref.Workspace) {
			workspaces = append(workspaces, ref.Workspace)
		}

		unmountCommands = append(unmountCommands, fmt.Sprintf("rcctl workspace unmount %s %s", ref.Workspace, ref.Mount))
	}

	if len(workspaces) == 1 {
		return fmt.Errorf("worktree %q is mounted by Workspace %q; unmount it first with: %s", name, workspaces[0], strings.Join(unmountCommands, "; "))
	}

	return fmt.Errorf("worktree %q is mounted by Workspaces %q; unmount them first with: %s", name, strings.Join(workspaces, `", "`), strings.Join(unmountCommands, "; "))
}

func newRetryCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var (
		reclone bool
		wait    bool
	)

	cmd := &cobra.Command{
		Use:   "retry NAME",
		Short: "Retry bootstrap checkout for a failed Worktree",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			worktreeClient := &repositoryclient.WorktreeClient{
				Client:     clusterClient.Kube,
				Kubernetes: clusterClient.Kubernetes,
			}

			worktree, retryValue, err := worktreeClient.Retry(cmd.Context(), namespace, args[0], reclone)
			if err != nil {
				return err
			}

			if wait {
				err := worktreeClient.WaitForRetry(cmd.Context(), worktree, retryValue, cmd.ErrOrStderr())
				if err != nil {
					return err
				}

				_, err = fmt.Fprintf(cmd.OutOrStdout(), "worktree.repositories.rc.ayaka.io/%s ready\n", worktree.Name)
				if err != nil {
					return fmt.Errorf("fprintf: %w", err)
				}

				return nil
			}

			_, err = fmt.Fprintf(cmd.OutOrStdout(), "worktree.repositories.rc.ayaka.io/%s retry requested\n", worktree.Name)
			if err != nil {
				return fmt.Errorf("fprintf: %w", err)
			}

			return nil
		},
	}

	cmd.Flags().BoolVar(&reclone, "reclone", false, "Replace the unused child PVC from the parent Repository before retrying checkout")
	cmd.Flags().BoolVar(&wait, "wait", false, "Wait for the retried bootstrap checkout to complete")

	return cmd
}

func newListCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	return cli.NewListCommand(kubeconfigFlags, "List Worktrees in the current namespace", runWorktreeList)
}

func newGetCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	return cli.NewGetCommand(kubeconfigFlags, "Worktree", func() *repositoriesv1alpha1.Worktree { return new(repositoriesv1alpha1.Worktree) }, worktreeDetailFields)
}

func runWorktreeList(ctx context.Context, writer io.Writer, kubeClient client.Client, namespace string, options clioutput.Options) error {
	list := new(repositoriesv1alpha1.WorktreeList)

	err := kubeClient.List(ctx, list, client.InNamespace(namespace))
	if err != nil {
		return fmt.Errorf("list Worktrees: %w", err)
	}

	list.Items = worktreeListItems(list.Items)

	rows := make([][]any, 0, len(list.Items))

	for _, row := range worktreeListRows(list.Items) {
		rows = append(rows, []any{row.name, row.ready, row.repository, row.volume, row.path})
	}

	return options.PrintList(writer, list, kubeClient.Scheme(), clioutput.Table{
		Columns: []clioutput.Column{
			{Name: "NAME", MaxWidth: 32}, {Name: "READY"}, {Name: "REPOSITORY", MaxWidth: 32},
			{Name: "VOLUME", MaxWidth: 32, Wide: true}, {Name: "PATH", MinWidth: 12, MaxWidth: 48, Flexible: true},
		},
		Rows: rows,
	})
}

func worktreeListItems(input []repositoriesv1alpha1.Worktree) []repositoriesv1alpha1.Worktree {
	items := slices.Clone(input)
	slices.SortFunc(items, func(left repositoriesv1alpha1.Worktree, right repositoriesv1alpha1.Worktree) int {
		return strings.Compare(left.Name, right.Name)
	})

	return items
}

func worktreeListRows(items []repositoriesv1alpha1.Worktree) []worktreeListRow {
	rows := make([]worktreeListRow, 0, len(items))

	for index := range items {
		worktree := &items[index]
		rows = append(rows, worktreeListRow{
			name: worktree.Name, ready: meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady),
			repository: clioutput.ValueOrDash(worktree.Spec.RepositoryRef.Name), volume: clioutput.ValueOrDash(worktree.Status.VolumeClaimName),
			path: clioutput.ValueOrDash(worktree.Status.WorktreePath),
		})
	}

	slices.SortFunc(rows, func(left worktreeListRow, right worktreeListRow) int {
		return strings.Compare(left.name, right.name)
	})

	return rows
}

func worktreeDetailFields(worktree *repositoriesv1alpha1.Worktree) []clioutput.Field {
	storageClass := "-"
	size := "-"
	accessModes := "-"

	if worktree.Spec.Storage != nil {
		storageClass = clioutput.ValueOrDash(worktree.Spec.Storage.StorageClassName)

		if worktree.Spec.Storage.Size != nil {
			size = worktree.Spec.Storage.Size.String()
		}

		modes := make([]string, len(worktree.Spec.Storage.AccessModes))
		for index, mode := range worktree.Spec.Storage.AccessModes {
			modes[index] = string(mode)
		}

		accessModes = clioutput.ValueOrDash(strings.Join(modes, ", "))
	}

	ownership := "independent (retained)"
	if owner := worktreeobj.WorkspaceOwner(worktree); owner != nil {
		ownership = fmt.Sprintf("Workspace %s (UID %s; cascades)", owner.Name, owner.UID)
	} else if len(worktree.OwnerReferences) > 0 {
		ownership = "externally owned (inspect ownerReferences)"
	}

	return []clioutput.Field{
		{Name: "Name", Value: worktree.Name},
		{Name: "Namespace", Value: worktree.Namespace},
		{Name: "Ownership", Value: ownership},
		{Name: "Generated for (hint only)", Value: clioutput.ValueOrDash(worktree.Labels[worktreeobj.GeneratedForLabel])},
		{Name: "Created", Value: clioutput.Timestamp(worktree.CreationTimestamp)},
		{Name: "Ready", Value: meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)},
		{Name: "Repository", Value: clioutput.ValueOrDash(worktree.Spec.RepositoryRef.Name)},
		{Name: "Branch", Value: clioutput.ValueOrDash(worktree.Spec.Branch)},
		{Name: "Reset branch", Value: clioutput.ValueOrDash(worktree.Spec.ResetBranch)},
		{Name: "Ref", Value: clioutput.ValueOrDash(worktree.Spec.Ref)},
		{Name: "Detached", Value: worktree.Spec.Detach},
		{Name: "Orphan", Value: worktree.Spec.Orphan},
		{Name: "No checkout", Value: worktree.Spec.NoCheckout},
		{Name: "Locked", Value: worktree.Spec.Lock},
		{Name: "Lock reason", Value: clioutput.ValueOrDash(worktree.Spec.LockReason)},
		{Name: "Storage class", Value: storageClass},
		{Name: "Size", Value: size},
		{Name: "Access modes", Value: accessModes},
		{Name: "Source volume", Value: clioutput.ValueOrDash(worktree.Status.SourceVolumeClaimName)},
		{Name: "Volume", Value: clioutput.ValueOrDash(worktree.Status.VolumeClaimName)},
		{Name: "Path", Value: clioutput.ValueOrDash(worktree.Status.WorktreePath)},
		{Name: "Bootstrap Job", Value: clioutput.ValueOrDash(worktree.Status.JobName)},
		{Name: "Conditions", Value: clioutput.Conditions(worktree.Status.Conditions)},
	}
}

// NewCommand creates the Worktree command group.
func NewCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "worktree",
		Aliases: []string{"worktrees"},
		Short:   "Manage independent Git checkouts",
		GroupID: cli.WorktreesGroup,
	}
}

func newAddCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	options := new(addOptions)
	cmd := &cobra.Command{
		Use:   "add",
		Short: "Create a child PVC and isolated Git checkout",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runAdd(cmd, kubeconfigFlags, *options)
		},
	}
	flags := cmd.Flags()
	flags.StringVarP(&options.repository, "repo", "r", "", "Repository name, host/path, or Git URL")
	flags.StringVar(&options.name, "name", "", "Worktree metadata.name; derive it from branch/ref when omitted")
	flags.StringVarP(&options.branch, "branch", "b", "", "Create a new local branch")
	flags.StringVarP(&options.resetBranch, "reset-branch", "B", "", "Create or reset a local branch")
	flags.StringVar(&options.ref, "ref", "", "Commit-ish to check out")
	flags.BoolVarP(&options.detach, "detach", "d", false, "Create a detached HEAD checkout")
	flags.BoolVar(&options.orphan, "orphan", false, "Create an unborn branch")
	flags.BoolVar(&options.noCheckout, "no-checkout", false, "Initialize Git metadata without checking out files")
	flags.BoolVar(&options.lock, "lock", false, "Record lock intent for the isolated checkout")
	flags.StringVar(&options.lockReason, "reason", "", "Reason for the recorded lock intent")
	flags.StringVar(&options.storageClass, "storage-class", "", "Override the Repository StorageClass")
	flags.StringVar(&options.size, "size", "", "Override the child PVC size")
	flags.StringSliceVar(&options.accessModes, "access-mode", nil, "Override child PVC access modes (repeat or comma-separate)")
	flags.BoolVar(&options.wait, "wait", true, "Wait for the PVC clone and Git checkout bootstrap")
	options.labels.AddFlags(flags)

	_ = cmd.MarkFlagRequired("repo")

	return cmd
}

func runAdd(cmd *cobra.Command, kubeconfigFlags *kubeconfig.Flags, options addOptions) error {
	if options.name != "" {
		if problems := validation.IsDNS1123Subdomain(options.name); len(problems) > 0 {
			return fmt.Errorf("invalid Worktree name %q: %s", options.name, problems[0])
		}
	}

	labels, err := options.labels.Resolve()
	if err != nil {
		return err
	}

	clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
	if err != nil {
		return err
	}

	kubeClient := clusterClient.Kube

	size, err := parseSize(options.size)
	if err != nil {
		return err
	}

	accessModes, err := cli.ParseAccessModes(options.accessModes)
	if err != nil {
		return err
	}

	worktreeClient := &repositoryclient.WorktreeClient{Client: kubeClient, Kubernetes: clusterClient.Kubernetes}

	worktree, err := worktreeClient.Start(cmd.Context(), repositoryclient.WorktreeAddRequest{
		Namespace:    namespace,
		Repository:   options.repository,
		Name:         options.name,
		Branch:       options.branch,
		ResetBranch:  options.resetBranch,
		Ref:          options.ref,
		Detach:       options.detach,
		Orphan:       options.orphan,
		NoCheckout:   options.noCheckout,
		Lock:         options.lock,
		LockReason:   options.lockReason,
		StorageClass: options.storageClass,
		Size:         size,
		AccessModes:  accessModes,
		Labels:       labels,
	})
	if err != nil {
		return err
	}

	_, err = fmt.Fprintf(cmd.ErrOrStderr(), "worktree.repositories.rc.ayaka.io/%s created\n", worktree.Name)
	if err != nil {
		return fmt.Errorf("fprintf: %w", err)
	}

	if !options.wait {
		_, err = fmt.Fprintln(cmd.OutOrStdout(), worktree.Name)
		if err != nil {
			return fmt.Errorf("fprintln: %w", err)
		}

		return nil
	}

	err = worktreeClient.Wait(cmd.Context(), worktree, cmd.OutOrStdout())
	if err != nil {
		return err
	}

	current := new(repositoriesv1alpha1.Worktree)

	err = kubeClient.Get(cmd.Context(), client.ObjectKeyFromObject(worktree), current)
	if err != nil {
		return fmt.Errorf("get ready Worktree: %w", err)
	}

	_, err = fmt.Fprintf(cmd.OutOrStdout(), "worktree/%s ready pvc/%s path=%s\n", current.Name, current.Status.VolumeClaimName, current.Status.WorktreePath)
	if err != nil {
		return fmt.Errorf("fprintf: %w", err)
	}

	return nil
}

func parseSize(value string) (*resource.Quantity, error) {
	if value == "" {
		return nil, nil
	}

	parsed, err := resource.ParseQuantity(value)
	if err != nil {
		return nil, fmt.Errorf("parse --size: %w", err)
	}

	if parsed.Sign() <= 0 {
		return nil, errors.New("--size must be greater than zero")
	}

	return &parsed, nil
}
