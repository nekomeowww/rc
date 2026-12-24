// Package maintenance adapts read-only audit reports to rcctl.
package maintenance

import (
	"errors"
	"time"

	"github.com/spf13/cobra"

	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/rcctl/audit"
	"github.com/nekomeowww/rc/internal/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/rcctl/command"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
	clioutput "github.com/nekomeowww/rc/pkg/output"
)

const doctorCommand = "doctor"

// defaultManagerNamespace is the namespace of the default rc install.
const defaultManagerNamespace = "rc-system"

type scanOptions struct {
	policy        audit.Policy
	allNamespaces bool
	largePVC      string
	managerConfig audit.ManagerConfigRef
	output        clioutput.Options
}

// Register attaches the read-only doctor report.
func Register(root *cobra.Command, flags *kubeconfig.Flags) {
	root.AddCommand(newDoctorCommand(flags))
}

func newDoctorCommand(flags *kubeconfig.Flags) *cobra.Command {
	options := &scanOptions{policy: audit.DefaultPolicy()}
	cmd := &cobra.Command{
		Use:   doctorCommand,
		Short: "Audit rc references, storage, runtime health, deletion blockers and RuntimeDefinitions (read-only)",
		Long: `Audit rc references, storage, runtime health and deletion blockers (read-only).

doctor also checks RuntimeDefinitions with the resolver of this rcctl version,
so it can run before an upgrade. It reports Workspaces and Devices whose
highest-priority definitions tie, that conflict with the definition that applies
to them, or that several definitions select (only the highest-priority one
applies), definitions that are invalid or not Accepted, and a manager config that
still sets the removed docker.nodeSelector or docker.tolerations. It reads the
manager config from a ConfigMap; manager flags are not visible.`,
		Args: cobra.NoArgs,
	}
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		err := options.output.Validate(true)
		if err != nil {
			return err
		}

		report, err := options.read(cmd, flags)
		if err != nil {
			return err
		}

		return options.output.PrintValue(cmd.OutOrStdout(), report, reportTable(report))
	}
	options.addFlags(cmd)

	return cmd
}

func (options *scanOptions) addFlags(cmd *cobra.Command) {
	cmd.Flags().BoolVarP(&options.allNamespaces, "all-namespaces", "A", false, "Read all namespaces; missing permissions remain unknown")
	cmd.Flags().DurationVar(&options.policy.UnusedFor, "unused-for", options.policy.UnusedFor, "Minimum Worktree age and execution inactivity; not proof of data safety")
	cmd.Flags().DurationVar(&options.policy.UnhealthyFor, "unhealthy-for", options.policy.UnhealthyFor, "Minimum unhealthy condition duration")
	cmd.Flags().StringVar(&options.largePVC, "large-pvc", "100Gi", "Report PVC requests at or above this capacity (not actual usage)")
	cmd.Flags().StringVar(&options.managerConfig.Namespace, "manager-namespace", defaultManagerNamespace, "Namespace of the rc manager and its config ConfigMap")
	cmd.Flags().StringVar(&options.managerConfig.Name, "manager-configmap", managerconfig.DefaultConfigMapName, "Name of the manager config ConfigMap")
	cmd.Flags().StringVar(&options.managerConfig.Key, "manager-configmap-key", managerconfig.DefaultConfigMapKey, "Key of the manager config in the ConfigMap")
	options.output.AddFlags(cmd, true)
}

// read resolves the requested scope and obtains fresh evidence for doctor.
// Connection setup remains in the CLI; interpretation lives in audit.
func (options *scanOptions) read(cmd *cobra.Command, flags *kubeconfig.Flags) (audit.Report, error) {
	quantity, err := command.ParsePositiveSize(options.largePVC)
	if err != nil {
		return audit.Report{}, errors.New("--large-pvc must be a positive Kubernetes capacity quantity")
	}

	options.policy.LargePVCBytes = quantity.Value()

	connection, namespace, err := connect(flags, options.allNamespaces)
	if err != nil {
		return audit.Report{}, err
	}

	report, err := audit.Scan(cmd.Context(), connection.Kube, namespace, options.policy, time.Now())
	if err != nil {
		return audit.Report{}, err
	}

	runtime, err := audit.ScanRuntime(cmd.Context(), connection.Kube, namespace, options.managerConfig)
	if err != nil {
		return audit.Report{}, err
	}

	report.Runtime = &runtime

	return report, nil
}

// connect builds the cluster client and resolves the scan namespace; an empty
// namespace selects all namespaces.
func connect(flags *kubeconfig.Flags, allNamespaces bool) (*cluster.Client, string, error) {
	connection, namespace, err := cluster.Connect(flags)
	if err != nil {
		return nil, "", err
	}

	if allNamespaces {
		namespace = ""
	}

	return connection, namespace, nil
}
