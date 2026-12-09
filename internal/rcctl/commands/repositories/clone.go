package repositories

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/rcctl/cluster"
	commandutil "github.com/nekomeowww/rc/internal/rcctl/command"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
	repositoryservice "github.com/nekomeowww/rc/internal/rcctl/repositories"
)

const defaultRepositorySize = "20Gi"

type cloneOptions struct {
	name                string
	storageClass        string
	size                string
	ref                 string
	credentialRef       string
	withSubmodules      bool
	recursiveSubmodules bool
	continueSubmodules  bool
	wait                bool
	labels              commandutil.LabelOptions
}

// newCloneCommand creates the Repository clone command.
func newCloneCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	options := &cloneOptions{wait: true}
	command := &cobra.Command{
		Use:   "clone URL",
		Short: "Create a Repository from a Git remote",
		Args:  cobra.ExactArgs(1),
		PreRunE: func(*cobra.Command, []string) error {
			return options.validate()
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRepositoryClone(cmd, kubeconfigFlags, *options, args[0])
		},
	}
	flags := command.Flags()
	flags.StringVar(&options.name, "name", "", "Repository metadata.name; derive it from the Git host and path when omitted")
	flags.StringVar(&options.storageClass, "storage-class", "", "StorageClass for the Repository parent PVC")
	flags.StringVar(&options.size, "size", defaultRepositorySize, "Requested size of the Repository parent PVC")
	flags.StringVar(&options.ref, "ref", "", "Full Git ref or commit to synchronize")
	flags.StringVar(&options.credentialRef, "credential-ref", "", "Credential resource name for the Git remote")
	flags.BoolVar(&options.withSubmodules, "with-submodules", false, "Initialize direct Git submodules")
	flags.BoolVar(&options.recursiveSubmodules, "recursive-submodules", false, "Initialize Git submodules recursively; implies --with-submodules")
	flags.BoolVar(&options.continueSubmodules, "continue-on-submodule-failure", false, "Keep the parent checkout ready when a submodule cannot be updated")
	flags.BoolVar(&options.wait, "wait", true, "Wait for Repository bootstrap to complete")
	options.labels.AddFlags(flags)

	_ = command.MarkFlagRequired("storage-class")

	return command
}

func (options cloneOptions) validate() error {
	if options.name != "" {
		if errs := validation.IsDNS1123Subdomain(options.name); len(errs) > 0 {
			return fmt.Errorf("invalid Repository name %q: %s", options.name, errs[0])
		}
	}

	if options.continueSubmodules && !options.withSubmodules && !options.recursiveSubmodules {
		return errors.New("--continue-on-submodule-failure requires --with-submodules or --recursive-submodules")
	}

	_, err := options.labels.Resolve()
	if err != nil {
		return err
	}

	_, err = parseSize(options.size)

	return err
}

func runRepositoryClone(cmd *cobra.Command, kubeconfigFlags *kubeconfig.Flags, options cloneOptions, remoteURL string) error {
	size, err := parseSize(options.size)
	if err != nil {
		return err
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

	repositoryClient := &repositoryservice.RepositoryClient{Client: kubeClient}

	repository, err := repositoryClient.Clone(cmd.Context(), repositoryservice.CloneRequest{
		Namespace:           namespace,
		URL:                 remoteURL,
		Name:                options.name,
		Ref:                 options.ref,
		StorageClass:        options.storageClass,
		Size:                size,
		CredentialRef:       options.credentialRef,
		WithSubmodules:      options.withSubmodules,
		RecursiveSubmodules: options.recursiveSubmodules,
		ContinueSubmodules:  options.continueSubmodules,
		Labels:              labels,
	})
	if err != nil {
		return err
	}

	_, err = fmt.Fprintf(cmd.ErrOrStderr(), "repository.repositories.rc.ayaka.io/%s created\n", repository.Name)
	if err != nil {
		return fmt.Errorf("fprintf: %w", err)
	}

	if !options.wait {
		_, err = fmt.Fprintln(cmd.OutOrStdout(), repository.Name)
		if err != nil {
			return fmt.Errorf("fprintln: %w", err)
		}

		return nil
	}

	err = repositoryClient.Wait(cmd.Context(), repository, cmd.OutOrStdout())
	if err != nil {
		return err
	}

	current := new(repositoriesv1alpha1.Repository)

	err = kubeClient.Get(cmd.Context(), client.ObjectKeyFromObject(repository), current)
	if err != nil {
		return fmt.Errorf("get ready Repository: %w", err)
	}

	_, err = fmt.Fprintf(cmd.OutOrStdout(), "repository/%s ready pvc/%s\n", current.Name, current.Status.VolumeClaimName)
	if err != nil {
		return fmt.Errorf("fprintf: %w", err)
	}

	return nil
}

func parseSize(value string) (resource.Quantity, error) {
	if value == "" {
		return resource.Quantity{}, errors.New("--size is required")
	}

	parsed, err := resource.ParseQuantity(value)
	if err != nil {
		return resource.Quantity{}, fmt.Errorf("parse --size: %w", err)
	}

	if parsed.Sign() <= 0 {
		return resource.Quantity{}, errors.New("--size must be greater than zero")
	}

	return parsed, nil
}
