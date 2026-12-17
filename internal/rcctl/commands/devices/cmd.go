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

// Package devices implements the `rcctl devices` CLI subcommand tree.
package devices

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/rcctl/command"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
	"github.com/nekomeowww/rc/pkg/output"
)

// Register attaches the top-level `devices` command to root.
func Register(root *cobra.Command, kubeconfigFlags *kubeconfig.Flags) {
	devicesCmd := &cobra.Command{
		Use:     "devices",
		Aliases: []string{"device"},
		Short:   "Manage virtual and physical Devices",
		GroupID: command.DevicesGroup,
	}

	command.Register(
		devicesCmd,
		func() *cobra.Command { return newListPossibleCommand(kubeconfigFlags) },
		func() *cobra.Command { return newCreateCommand(kubeconfigFlags) },
		func() *cobra.Command { return newListCommand(kubeconfigFlags) },
		func() *cobra.Command { return newGetCommand(kubeconfigFlags) },
		func() *cobra.Command { return newInstallCommand(kubeconfigFlags) },
		func() *cobra.Command { return newAttachCommand(kubeconfigFlags) },
		func() *cobra.Command { return newDetachCommand(kubeconfigFlags) },
		func() *cobra.Command {
			return newStateCommand(kubeconfigFlags, devicesv1alpha1.DeviceDesiredStateRunning)
		},
		func() *cobra.Command {
			return newStateCommand(kubeconfigFlags, devicesv1alpha1.DeviceDesiredStatePaused)
		},
		func() *cobra.Command {
			return newStateCommand(kubeconfigFlags, devicesv1alpha1.DeviceDesiredStateSuspended)
		},
		func() *cobra.Command { return newDeleteCommand(kubeconfigFlags) },
		func() *cobra.Command { return newPortForwardCommand(kubeconfigFlags) },
	)

	root.AddCommand(devicesCmd)
}

func newListPossibleCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var outOpts output.Options

	cmd := &cobra.Command{
		Use:     "list-possible",
		Aliases: []string{"catalog", "definitions"},
		Short:   "List DeviceDefinitions supported by the cluster",
		RunE: func(cmd *cobra.Command, _ []string) error {
			err := outOpts.Validate(true)
			if err != nil {
				return fmt.Errorf("validate output format: %w", err)
			}

			clusterClient, _, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return fmt.Errorf("connect to cluster: %w", err)
			}

			var defs devicesv1alpha1.DeviceDefinitionList

			err = clusterClient.Kube.List(cmd.Context(), &defs)
			if err != nil {
				return fmt.Errorf("list DeviceDefinitions: %w", err)
			}

			rows := make([][]any, 0, len(defs.Items))
			for _, def := range defs.Items {
				osStr := strings.TrimSpace(def.Spec.OS.Name + " " + def.Spec.OS.Version)
				if def.Spec.OS.Build != "" {
					osStr += " (" + def.Spec.OS.Build + ")"
				}

				rows = append(rows, []any{
					def.Name,
					string(def.Spec.Platform),
					string(def.Spec.Driver),
					def.Spec.Model,
					osStr,
					string(def.Spec.FormFactor.Category),
					strconv.Itoa(len(def.Spec.Assets)),
				})
			}

			err = outOpts.PrintList(cmd.OutOrStdout(), &defs, clusterClient.Kube.Scheme(), output.Table{
				Columns: []output.Column{
					{Name: "NAME"},
					{Name: "PLATFORM"},
					{Name: "DRIVER"},
					{Name: "MODEL"},
					{Name: "OS"},
					{Name: "FORM"},
					{Name: "ASSETS"},
				},
				Rows: rows,
			})
			if err != nil {
				return fmt.Errorf("print DeviceDefinitions: %w", err)
			}

			return nil
		},
	}

	outOpts.AddFlags(cmd, true)

	return cmd
}

func newListCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var outOpts output.Options

	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List Devices in the current namespace",
		RunE: func(cmd *cobra.Command, _ []string) error {
			err := outOpts.Validate(true)
			if err != nil {
				return fmt.Errorf("validate output format: %w", err)
			}

			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return fmt.Errorf("connect to cluster: %w", err)
			}

			var list devicesv1alpha1.DeviceList

			err = clusterClient.Kube.List(cmd.Context(), &list, client.InNamespace(namespace))
			if err != nil {
				return fmt.Errorf("list Devices: %w", err)
			}

			err = outOpts.PrintList(cmd.OutOrStdout(), &list, clusterClient.Kube.Scheme(), buildDevicesTable(list.Items))
			if err != nil {
				return fmt.Errorf("print Devices: %w", err)
			}

			return nil
		},
	}

	outOpts.AddFlags(cmd, true)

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
				return fmt.Errorf("validate output format: %w", err)
			}

			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return fmt.Errorf("connect to cluster: %w", err)
			}

			var dev devicesv1alpha1.Device

			err = clusterClient.Kube.Get(cmd.Context(), types.NamespacedName{Namespace: namespace, Name: args[0]}, &dev)
			if err != nil {
				return fmt.Errorf("get Device %s/%s: %w", namespace, args[0], err)
			}

			fields := []output.Field{
				{Name: "Name", Value: dev.Name},
				{Name: "Namespace", Value: dev.Namespace},
				{Name: "Definition", Value: dev.Spec.DefinitionRef.Name},
				{Name: "Platform", Value: string(dev.Status.Platform)},
				{Name: "Driver", Value: string(dev.Status.Driver)},
				{Name: "Model", Value: dev.Status.Model},
				{Name: "Phase", Value: string(dev.Status.Phase)},
				{Name: "Pod", Value: dev.Status.RuntimePodName},
				{Name: "Pod IP", Value: dev.Status.RuntimePodIP},
				{Name: "Service", Value: dev.Status.ServiceName},
				{Name: "Control Endpoint", Value: dev.Status.ControlEndpoint},
				{Name: "Stream Endpoint", Value: dev.Status.StreamEndpoint},
				{Name: "Attached Workspaces", Value: strings.Join(dev.Status.AttachedWorkspaces, ", ")},
			}

			err = outOpts.PrintDetails(cmd.OutOrStdout(), &dev, clusterClient.Kube.Scheme(), fields)
			if err != nil {
				return fmt.Errorf("print Device details: %w", err)
			}

			return nil
		},
	}

	outOpts.AddFlags(cmd, false)

	return cmd
}

func buildDevicesTable(items []devicesv1alpha1.Device) output.Table {
	rows := make([][]any, 0, len(items))
	for _, dev := range items {
		ready := "False"
		if cond := meta.FindStatusCondition(dev.Status.Conditions, devicesv1alpha1.DeviceConditionReady); cond != nil {
			ready = string(cond.Status)
		}

		rows = append(rows, []any{
			dev.Name,
			ready,
			string(dev.Status.Phase),
			string(dev.Status.Platform),
			string(dev.Status.Driver),
			dev.Spec.DefinitionRef.Name,
			dev.Status.RuntimePodName,
		})
	}

	return output.Table{
		Columns: []output.Column{
			{Name: "NAME"},
			{Name: "READY"},
			{Name: "PHASE"},
			{Name: "PLATFORM"},
			{Name: "DRIVER"},
			{Name: "DEFINITION"},
			{Name: "POD"},
		},
		Rows: rows,
	}
}
