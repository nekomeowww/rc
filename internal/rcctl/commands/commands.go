package commands

import (
	"github.com/spf13/cobra"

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

// Register attaches every top-level rcctl command.
func Register(root *cobra.Command, kubeconfigFlags *kubeconfig.Flags) {
	maintenance.Register(root, kubeconfigFlags)
	credentials.Register(root, kubeconfigFlags)
	repositories.Register(root, kubeconfigFlags)
	worktrees.Register(root, kubeconfigFlags)
	environments.Register(root, kubeconfigFlags)
	workspacecommands.Register(root, kubeconfigFlags)
	devicecommands.Register(root, kubeconfigFlags)
	executions.Register(root, kubeconfigFlags)
}
