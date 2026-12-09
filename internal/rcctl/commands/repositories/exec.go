package repositories

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/nekomeowww/rc/internal/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
	repositoryservice "github.com/nekomeowww/rc/internal/rcctl/repositories"
)

type execOptions struct {
	wait bool
}

// newExecCommand creates the repository exec command.
func newExecCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	commandOptions := &execOptions{wait: true}
	cmd := &cobra.Command{
		Use:   "exec REPOSITORY -- COMMAND [ARG...]",
		Short: "Execute an exact command in a repository",
		Args:  exactCommandArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRepositoryExec(cmd, kubeconfigFlags, *commandOptions, args[0], args[1:])
		},
	}

	cmd.Flags().BoolVar(&commandOptions.wait, "wait", true, "Wait for completion and write command output")

	return cmd
}

func exactCommandArgs(cmd *cobra.Command, args []string) error {
	if cmd.ArgsLenAtDash() != 1 {
		return errors.New("expected exactly one Repository name before --")
	}

	if len(args) < 2 {
		return errors.New("expected a command after --")
	}

	return nil
}

func runRepositoryExec(
	cmd *cobra.Command,
	kubeconfigFlags *kubeconfig.Flags,
	options execOptions,
	repositoryName string,
	command []string,
) error {
	clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
	if err != nil {
		return err
	}

	execClient := &repositoryservice.ExecClient{Client: clusterClient.Kube, Kubernetes: clusterClient.Kubernetes}

	exec, err := execClient.Start(cmd.Context(), repositoryservice.ExecRequest{
		Namespace:  namespace,
		Repository: repositoryName,
		Command:    command,
	})
	if err != nil {
		return err
	}

	_, err = fmt.Fprintf(cmd.ErrOrStderr(), "repositoryexec.repositories.rc.ayaka.io/%s created\n", exec.Name)
	if err != nil {
		return fmt.Errorf("fprintf: %w", err)
	}

	if !options.wait {
		_, err = fmt.Fprintln(cmd.OutOrStdout(), exec.Name)
		if err != nil {
			return fmt.Errorf("fprintln: %w", err)
		}

		return nil
	}

	return execClient.Wait(cmd.Context(), exec, cmd.OutOrStdout())
}
