package repositories

import (
	"github.com/spf13/cobra"

	"github.com/nekomeowww/rc/internal/cli/rcctl/commands/repositories/clonerepository"
	"github.com/nekomeowww/rc/internal/cli/rcctl/commands/repositories/execrepository"
	"github.com/nekomeowww/rc/internal/cli/rcctl/commands/repositories/syncrepository"
	"github.com/nekomeowww/rc/internal/cli/rcctl/kubeconfig"
)

// Register attaches Repository commands to the root command.
func Register(root *cobra.Command, kubeconfigFlags *kubeconfig.Flags) {
	command := NewCommand()
	command.AddCommand(syncrepository.NewCommand(kubeconfigFlags))
	command.AddCommand(clonerepository.NewCommand(kubeconfigFlags))
	command.AddCommand(execrepository.NewCommand(kubeconfigFlags))
	command.AddCommand(newListCommand(kubeconfigFlags))
	command.AddCommand(newGetCommand(kubeconfigFlags))
	command.AddCommand(newDeleteCommand(kubeconfigFlags))
	root.AddCommand(command)
}
