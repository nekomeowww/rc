package worktrees

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/internal/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
)

// newOwnershipCommand exposes explicit persistence transitions; detach here is
// unrelated to the Git checkout --detach flag on worktree add.
func newOwnershipCommand(flags *kubeconfig.Flags, adopt bool) *cobra.Command {
	verb, description := "detach", "Make a Workspace-owned Worktree independent before deleting its owner"
	if adopt {
		verb, description = "adopt", "Make an independent Worktree cascade with a named Workspace"
	}

	var workspace string

	cmd := &cobra.Command{Use: verb + " NAME --workspace NAME", Short: description, Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if workspace == "" {
			return errors.New("--workspace is required")
		}

		clusterClient, namespace, err := cluster.Connect(flags)
		if err != nil {
			return err
		}

		err = changeWorktreeOwnership(cmd.Context(), clusterClient.Kube, namespace, args[0], workspace, adopt)
		if err != nil {
			return err
		}

		if adopt {
			_, err = fmt.Fprintf(cmd.ErrOrStderr(), "worktree/%s adopted by workspace/%s; it will cascade when that Workspace is deleted\n", args[0], workspace)
		} else {
			_, err = fmt.Fprintf(cmd.ErrOrStderr(), "worktree/%s detached from workspace/%s; it will be retained independently\n", args[0], workspace)
		}

		if err != nil {
			return fmt.Errorf("fprintf: %w", err)
		}

		return nil
	}}
	cmd.Flags().StringVar(&workspace, "workspace", "", "Explicit Workspace owner (required; never uses the current default)")

	return cmd
}

// changeWorktreeOwnership changes metadata only, preserving checkout, mounts,
// PVC, and holders. Optimistic locking rejects concurrent deletion or
// ownership changes rather than overwriting a newer object.
func changeWorktreeOwnership(ctx context.Context, kube client.Client, namespace, name, workspaceName string, adopt bool) error {
	worktree := new(repositoriesv1alpha1.Worktree)

	err := kube.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, worktree)
	if err != nil {
		return fmt.Errorf("get: %w", err)
	}

	workspace := new(workspacesv1alpha1.Workspace)

	err = kube.Get(ctx, client.ObjectKey{Namespace: namespace, Name: workspaceName}, workspace)
	if err != nil {
		return fmt.Errorf("get: %w", err)
	}

	if !workspace.DeletionTimestamp.IsZero() || !worktree.DeletionTimestamp.IsZero() {
		return errors.New("ownership cannot change while the Workspace or Worktree is being deleted")
	}

	if workspace.UID == "" {
		return fmt.Errorf("workspace %q has no UID", workspaceName)
	}

	if !worktreeobj.ReadyAtCurrentGeneration(worktree) {
		return fmt.Errorf("worktree %q must be Ready before changing ownership; finish its checkout first", name)
	}

	before := worktree.DeepCopy()

	err = updateWorktreeOwnership(worktree, workspace, adopt)
	if err != nil {
		return err
	}

	if adopt {
		err := worktreeobj.ProtectVolume(ctx, kube, worktree)
		if err != nil {
			return err
		}
	}

	controllerutil.AddFinalizer(worktree, worktreeobj.DeletionFinalizer)

	wrapErr := kube.Patch(ctx, worktree, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
	if wrapErr != nil {
		return fmt.Errorf("patch: %w", wrapErr)
	}

	return nil
}

func updateWorktreeOwnership(worktree *repositoriesv1alpha1.Worktree, workspace *workspacesv1alpha1.Workspace, adopt bool) error {
	if adopt {
		if worktreeobj.IsOwnedBy(worktree, workspace) && len(worktree.OwnerReferences) == 1 {
			return nil
		}

		if len(worktree.OwnerReferences) != 0 {
			return fmt.Errorf("worktree %q already has an owner; detach it explicitly first", worktree.Name)
		}

		worktree.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(workspace, workspacesv1alpha1.SchemeGroupVersion.WithKind("Workspace"))}
		// Do not add bootstrap hints when adopting a user-created checkout.
		return nil
	}

	if !worktreeobj.IsOwnedBy(worktree, workspace) || len(worktree.OwnerReferences) != 1 {
		return fmt.Errorf("worktree %q is not exclusively owned by this Workspace UID", worktree.Name)
	}

	worktree.OwnerReferences = nil
	// Ready checkouts no longer need the legacy bootstrap hint. Removing it also
	// prevents old clients' label-based cascade from deleting a detached asset.
	delete(worktree.Labels, worktreeobj.GeneratedForLabel)

	return nil
}
