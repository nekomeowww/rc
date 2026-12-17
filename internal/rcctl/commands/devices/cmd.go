/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package devices

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
	"github.com/nekomeowww/rc/pkg/output"
)

// Register attaches `rcctl devices` and its subcommands to the root command.
func Register(root *cobra.Command, kubeconfigFlags *kubeconfig.Flags) {
	cmd := &cobra.Command{
		Use:     "devices",
		Aliases: []string{"device"},
		Short:   "Manage virtual and physical Devices",
	}

	cmd.AddCommand(
		newListPossibleCommand(kubeconfigFlags),
		newListCommand(kubeconfigFlags),
		newGetCommand(kubeconfigFlags),
		newCreateCommand(kubeconfigFlags),
		newDesiredStateCommand(kubeconfigFlags, "start", "Start or resume a Device", devicesv1alpha1.DeviceDesiredStateRunning),
		newDesiredStateCommand(kubeconfigFlags, "pause", "Freeze a running Device at ~0% CPU for sub-second resume", devicesv1alpha1.DeviceDesiredStatePaused),
		newDesiredStateCommand(kubeconfigFlags, "stop", "Suspend a running Device while retaining writable state", devicesv1alpha1.DeviceDesiredStateSuspended),
		newDeleteCommand(kubeconfigFlags),
		newAttachCommand(kubeconfigFlags),
		newDetachCommand(kubeconfigFlags),
	)

	root.AddCommand(cmd)
}

func newListPossibleCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var outOpts output.Options

	cmd := &cobra.Command{
		Use:   "list-possible",
		Short: "List DeviceDefinitions supported by the cluster",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			err := outOpts.Validate(false)
			if err != nil {
				return err
			}

			clusterClient, _, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			return runListPossible(cmd.Context(), clusterClient.Kube, outOpts, cmd)
		},
	}

	outOpts.AddFlags(cmd, false)

	return cmd
}

func runListPossible(ctx context.Context, kube client.Client, outOpts output.Options, cmd *cobra.Command) error {
	var list devicesv1alpha1.DeviceDefinitionList

	err := kube.List(ctx, &list)
	if err != nil {
		return fmt.Errorf("list DeviceDefinitions: %w", err)
	}

	slices.SortFunc(list.Items, func(a, b devicesv1alpha1.DeviceDefinition) int {
		return cmp.Compare(a.Name, b.Name)
	})

	rows := make([][]any, 0, len(list.Items))
	for _, def := range list.Items {
		osLabel := strings.TrimSpace(def.Spec.OS.Name + " " + def.Spec.OS.Version)
		if def.Spec.OS.Build != "" {
			osLabel += " (" + def.Spec.OS.Build + ")"
		}

		epNames := make([]string, 0, len(def.Spec.Endpoints))
		for _, ep := range def.Spec.Endpoints {
			epNames = append(epNames, fmt.Sprintf("%s:%d", ep.Name, ep.Port))
		}

		rows = append(rows, []any{
			def.Name,
			string(def.Spec.Platform),
			string(def.Spec.Driver.Kind()),
			def.Spec.Model,
			osLabel,
			output.ValueOrDash(strings.Join(epNames, ",")),
		})
	}

	table := output.Table{
		Columns: []output.Column{
			{Name: "NAME"},
			{Name: "PLATFORM"},
			{Name: "DRIVER"},
			{Name: "MODEL"},
			{Name: "OS"},
			{Name: "ENDPOINTS"},
		},
		Rows: rows,
	}

	return outOpts.PrintList(cmd.OutOrStdout(), &list, kube.Scheme(), table)
}

func newListCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var outOpts output.Options

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List Devices in the current namespace",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			err := outOpts.Validate(false)
			if err != nil {
				return err
			}

			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			var list devicesv1alpha1.DeviceList

			err = clusterClient.Kube.List(cmd.Context(), &list, client.InNamespace(namespace))
			if err != nil {
				return fmt.Errorf("list Devices: %w", err)
			}

			slices.SortFunc(list.Items, func(a, b devicesv1alpha1.Device) int {
				return cmp.Compare(a.Name, b.Name)
			})

			rows := make([][]any, 0, len(list.Items))
			for _, dev := range list.Items {
				rows = append(rows, []any{
					dev.Name,
					output.ValueOrDash(string(dev.Status.Phase)),
					output.ValueOrDash(string(dev.Status.Platform)),
					output.ValueOrDash(string(dev.Status.DriverKind)),
					dev.Spec.DefinitionRef.Name,
					output.ValueOrDash(dev.Status.RuntimePodName),
					output.ValueOrDash(formatEndpointStatusList(dev.Status.Endpoints)),
				})
			}

			table := output.Table{
				Columns: []output.Column{
					{Name: "NAME"},
					{Name: "PHASE"},
					{Name: "PLATFORM"},
					{Name: "DRIVER"},
					{Name: "DEFINITION"},
					{Name: "POD"},
					{Name: "ENDPOINTS"},
				},
				Rows: rows,
			}

			return outOpts.PrintList(cmd.OutOrStdout(), &list, clusterClient.Kube.Scheme(), table)
		},
	}

	outOpts.AddFlags(cmd, false)

	return cmd
}

func newGetCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var outOpts output.Options

	cmd := &cobra.Command{
		Use:   "get NAME",
		Short: "Show details of a Device",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			err := outOpts.Validate(false)
			if err != nil {
				return err
			}

			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			var dev devicesv1alpha1.Device

			err = clusterClient.Kube.Get(cmd.Context(), types.NamespacedName{Namespace: namespace, Name: args[0]}, &dev)
			if err != nil {
				return fmt.Errorf("get Device %s: %w", args[0], err)
			}

			fields := []output.Field{
				{Name: "Name", Value: dev.Name},
				{Name: "Namespace", Value: dev.Namespace},
				{Name: "Phase", Value: output.ValueOrDash(string(dev.Status.Phase))},
				{Name: "Platform", Value: output.ValueOrDash(string(dev.Status.Platform))},
				{Name: "Driver", Value: output.ValueOrDash(string(dev.Status.DriverKind))},
				{Name: "Definition", Value: dev.Spec.DefinitionRef.Name},
				{Name: "Pod", Value: output.ValueOrDash(dev.Status.RuntimePodName)},
				{Name: "Service", Value: output.ValueOrDash(dev.Status.ServiceName)},
				{Name: "Endpoints", Value: output.ValueOrDash(formatEndpointStatusList(dev.Status.Endpoints))},
			}

			return outOpts.PrintDetails(cmd.OutOrStdout(), &dev, clusterClient.Kube.Scheme(), fields)
		},
	}

	outOpts.AddFlags(cmd, false)

	return cmd
}

func formatEndpointStatusList(endpoints []devicesv1alpha1.DeviceEndpointStatus) string {
	parts := make([]string, 0, len(endpoints))
	for _, ep := range endpoints {
		parts = append(parts, ep.Name+":"+strconv.Itoa(int(ep.Port)))
	}

	return strings.Join(parts, ",")
}
