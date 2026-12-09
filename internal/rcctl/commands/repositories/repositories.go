package repositories

import (
	"github.com/spf13/cobra"

	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
)

// Register attaches Repository commands to the root command.
func Register(root *cobra.Command, kubeconfigFlags *kubeconfig.Flags) {
	command := NewCommand()
	command.AddCommand(newSyncCommand(kubeconfigFlags))
	command.AddCommand(newCloneCommand(kubeconfigFlags))
	command.AddCommand(newExecCommand(kubeconfigFlags))
	command.AddCommand(newListCommand(kubeconfigFlags))
	command.AddCommand(newGetCommand(kubeconfigFlags))
	command.AddCommand(newDeleteCommand(kubeconfigFlags))
	root.AddCommand(command)
}
