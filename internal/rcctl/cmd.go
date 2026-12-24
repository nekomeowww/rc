package rcctl

import (
	"github.com/spf13/cobra"

	"github.com/nekomeowww/rc/internal/rcctl/command"
	"github.com/nekomeowww/rc/internal/rcctl/commands/credentials"
	devicecommands "github.com/nekomeowww/rc/internal/rcctl/commands/devices"
	"github.com/nekomeowww/rc/internal/rcctl/commands/environments"
	"github.com/nekomeowww/rc/internal/rcctl/commands/executions"
	"github.com/nekomeowww/rc/internal/rcctl/commands/maintenance"
	"github.com/nekomeowww/rc/internal/rcctl/commands/repositories"
	workspacecommands "github.com/nekomeowww/rc/internal/rcctl/commands/workspaces"
	"github.com/nekomeowww/rc/internal/rcctl/commands/worktrees"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
)

// NewCommand builds the rcctl command tree without connecting to Kubernetes.
func NewCommand() *cobra.Command {
	kubeconfigFlags := kubeconfig.NewFlags()
	root := &cobra.Command{
		Use:           "rcctl",
		Short:         "Manage rc resources",
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.AddGroup(&cobra.Group{ID: command.CredentialsGroup, Title: "Credential Commands:"})
	root.AddGroup(&cobra.Group{ID: command.RepositoriesGroup, Title: "Repository Commands:"})
	root.AddGroup(&cobra.Group{ID: command.WorktreesGroup, Title: "Worktree Commands:"})
	root.AddGroup(&cobra.Group{ID: command.EnvironmentsGroup, Title: "Environment Commands:"})
	root.AddGroup(&cobra.Group{ID: command.WorkspacesGroup, Title: "Workspace Commands:"})
	root.AddGroup(&cobra.Group{ID: command.DevicesGroup, Title: "Device Commands:"})
	root.AddGroup(&cobra.Group{ID: command.ExecutionsGroup, Title: "Execution Commands:"})
	kubeconfigFlags.AddFlags(root.PersistentFlags())

	// Attach every top-level rcctl command.
	maintenance.Register(root, kubeconfigFlags)
	credentials.Register(root, kubeconfigFlags)
	repositories.Register(root, kubeconfigFlags)
	worktrees.Register(root, kubeconfigFlags)
	environments.Register(root, kubeconfigFlags)
	workspacecommands.Register(root, kubeconfigFlags)
	devicecommands.Register(root, kubeconfigFlags)
	executions.Register(root, kubeconfigFlags)

	return root
}

// New returns a command ready for execution.
func New() (*cobra.Command, error) {
	return NewCommand(), nil
}
