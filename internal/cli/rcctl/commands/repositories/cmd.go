package repositories

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/cli/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/cli/rcctl/command"
	"github.com/nekomeowww/rc/internal/cli/rcctl/kubeconfig"
	clioutput "github.com/nekomeowww/rc/pkg/output"
)

type repositoryListRow struct {
	name    string
	ready   bool
	remote  string
	ref     string
	volume  string
	updated string
}

// NewCommand creates the Repository command group.
func NewCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "repo",
		Aliases: []string{"repository"},
		Short:   "Manage repositories",
		GroupID: command.RepositoriesGroup,
	}
}

func newListCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	return command.NewListCommand(kubeconfigFlags, "List Repositories in the current namespace", runRepositoryList)
}

func newGetCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	return command.NewGetCommand(kubeconfigFlags, "Repository", func() *repositoriesv1alpha1.Repository { return new(repositoriesv1alpha1.Repository) }, repositoryDetailFields)
}

func newDeleteCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	return &cobra.Command{
		Use:     "delete NAME",
		Aliases: []string{"remove", "rm"},
		Short:   "Delete a Repository and its owned storage and Jobs",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			return runRepositoryDelete(cmd.Context(), clusterClient.Kube, namespace, args[0])
		},
	}
}

func runRepositoryDelete(ctx context.Context, kubeClient client.Client, namespace string, name string) error {
	repository := &repositoriesv1alpha1.Repository{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
	}

	err := kubeClient.Delete(ctx, repository)
	if err != nil {
		return fmt.Errorf("delete Repository: %w", err)
	}

	return nil
}

func runRepositoryList(ctx context.Context, writer io.Writer, kubeClient client.Client, namespace string, options clioutput.Options) error {
	list := new(repositoriesv1alpha1.RepositoryList)

	err := kubeClient.List(ctx, list, client.InNamespace(namespace))
	if err != nil {
		return fmt.Errorf("list Repositories: %w", err)
	}

	list.Items = repositoryListItems(list.Items)

	rows := make([][]any, 0, len(list.Items))

	for _, row := range repositoryListRows(list.Items) {
		rows = append(rows, []any{row.name, row.ready, row.remote, row.ref, row.volume, row.updated})
	}

	return options.PrintList(writer, list, kubeClient.Scheme(), clioutput.Table{
		Columns: []clioutput.Column{
			{Name: "NAME", MaxWidth: 32}, {Name: "READY"}, {Name: "REMOTE", MinWidth: 12, MaxWidth: 48, Flexible: true},
			{Name: "REF", MaxWidth: 32}, {Name: "VOLUME", MaxWidth: 32, Wide: true}, {Name: "UPDATED"},
		},
		Rows: rows,
	})
}

func repositoryListItems(repositories []repositoriesv1alpha1.Repository) []repositoriesv1alpha1.Repository {
	items := slices.Clone(repositories)
	slices.SortFunc(items, func(left repositoriesv1alpha1.Repository, right repositoriesv1alpha1.Repository) int {
		return strings.Compare(left.Name, right.Name)
	})

	return items
}

func repositoryListRows(repositories []repositoriesv1alpha1.Repository) []repositoryListRow {
	rows := make([]repositoryListRow, 0, len(repositories))

	for index := range repositories {
		repository := &repositories[index]

		updated := "-"

		if repository.Status.LastUpdatedAt != nil {
			updated = repository.Status.LastUpdatedAt.UTC().Format(time.RFC3339)
		}

		rows = append(rows, repositoryListRow{
			name: repository.Name, ready: meta.IsStatusConditionTrue(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady),
			remote: valueOrDash(repository.Spec.Remote.URL), ref: valueOrDash(repository.Spec.Ref),
			volume: valueOrDash(repository.Status.VolumeClaimName), updated: updated,
		})
	}

	slices.SortFunc(rows, func(left repositoryListRow, right repositoryListRow) int {
		return strings.Compare(left.name, right.name)
	})

	return rows
}

func repositoryDetailFields(repository *repositoriesv1alpha1.Repository) []clioutput.Field {
	credential := "-"
	if repository.Spec.Remote.CredentialRef != nil {
		credential = clioutput.ValueOrDash(repository.Spec.Remote.CredentialRef.Name)
	}

	submodules := "disabled"
	if repository.Spec.Submodules != nil {
		submodules = "direct"
		if repository.Spec.Submodules.Recursive {
			submodules = "recursive"
		}
	}

	return []clioutput.Field{
		{Name: "Name", Value: repository.Name},
		{Name: "Namespace", Value: repository.Namespace},
		{Name: "Created", Value: clioutput.Timestamp(repository.CreationTimestamp)},
		{Name: "Ready", Value: meta.IsStatusConditionTrue(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)},
		{Name: "Remote", Value: clioutput.ValueOrDash(repository.Spec.Remote.URL)},
		{Name: "Ref", Value: clioutput.ValueOrDash(repository.Spec.Ref)},
		{Name: "Credential", Value: credential},
		{Name: "Allow insecure HTTP", Value: repository.Spec.Remote.AllowInsecureHTTP},
		{Name: "Submodules", Value: submodules},
		{Name: "Storage class", Value: clioutput.ValueOrDash(repository.Spec.Storage.StorageClassName)},
		{Name: "Size", Value: repository.Spec.Storage.Size.String()},
		{Name: "Volume", Value: clioutput.ValueOrDash(repository.Status.VolumeClaimName)},
		{Name: "Last updated", Value: clioutput.OptionalTimestamp(repository.Status.LastUpdatedAt)},
		{Name: "Conditions", Value: clioutput.Conditions(repository.Status.Conditions)},
	}
}

func valueOrDash(value string) string {
	if value == "" {
		return "-"
	}

	return value
}
