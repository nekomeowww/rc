package command

import "github.com/spf13/cobra"

const CredentialsGroup = "credentials"

// RepositoriesGroup contains commands that manage Repository resources.
const RepositoriesGroup = "repositories"

// WorktreesGroup contains commands that manage Worktree resources.
const WorktreesGroup = "worktrees"

// EnvironmentsGroup contains reusable Workspace Environment commands.
const EnvironmentsGroup = "environments"

// WorkspacesGroup contains persistent development machine commands.
const WorkspacesGroup = "workspaces"

// DevicesGroup contains virtual and physical Device management commands.
const DevicesGroup = "devices"

// ExecutionsGroup contains command execution and process management commands.
const ExecutionsGroup = "executions"

// Register attaches command constructors to their direct parent.
func Register(parent *cobra.Command, constructors ...func() *cobra.Command) {
	for _, constructor := range constructors {
		parent.AddCommand(constructor())
	}
}
