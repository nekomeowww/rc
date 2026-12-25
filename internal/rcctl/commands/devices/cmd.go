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
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/samber/lo"
	"github.com/spf13/cobra"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/rcctl/cli"
	"github.com/nekomeowww/rc/internal/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
	"github.com/nekomeowww/rc/pkg/output"
)

// Register attaches `rcctl devices` and its subcommands to the root command.
func Register(root *cobra.Command, kubeconfigFlags *kubeconfig.Flags) {
	cmd := &cobra.Command{
		Use:     "devices",
		Aliases: []string{"device"},
		GroupID: cli.DevicesGroup,
		Short:   "Manage virtual and physical Devices",
		Example: `  # Discover cluster-supported device profiles
  rcctl devices list-possible

  # Create a device attached to a Workspace and forward its display stream
  rcctl devices create ios-dev -d iphone-duo-ios-27-2 --workspace ws-dev
  rcctl devices port-forward ios-dev stream

  # Control physical hardware chassis (rotate, fold, buttons)
  rcctl devices rotate ios-dev landscape-left
  rcctl devices button ios-dev side

  # Install an iOS app bundle with assisted signing
  rcctl devices install ios-dev -s ./build/MyApp.app --launch`,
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
		newPortForwardCommand(kubeconfigFlags),
		newLogsCommand(kubeconfigFlags),
		newHardwareInfoCommand(kubeconfigFlags),
		newButtonCommand(kubeconfigFlags),
		newFoldCommand(kubeconfigFlags),
		newRotateCommand(kubeconfigFlags),
		newInstallCommand(kubeconfigFlags),
	)

	root.AddCommand(cmd)
}

func newListPossibleCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var outOpts output.Options

	cmd := &cobra.Command{
		Use:     "list-possible",
		Aliases: []string{"catalog"},
		Short:   "List DeviceDefinitions supported by the cluster",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			err := outOpts.Validate(true)
			if err != nil {
				return err
			}

			clusterClient, _, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			return runListPossible(cmd.Context(), clusterClient.Kube, outOpts, cmd.OutOrStdout())
		},
	}

	outOpts.AddFlags(cmd, true)

	return cmd
}

func runListPossible(ctx context.Context, kube client.Client, outOpts output.Options, out io.Writer) error {
	var list devicesv1alpha1.DeviceDefinitionList

	err := kube.List(ctx, &list)
	if err != nil {
		return fmt.Errorf("list DeviceDefinitions: %w", err)
	}

	if len(list.Items) == 0 && (outOpts.Format == "" || outOpts.Format == output.FormatTable || outOpts.Format == output.FormatWide) {
		_, _ = fmt.Fprintln(out, "No DeviceDefinitions found in cluster. Apply a DeviceDefinition manifest to publish supported device profiles.")

		return nil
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

		epNames := lo.Map(def.Spec.Endpoints, func(ep devicedef.EndpointSpec, _ int) string {
			return fmt.Sprintf("%s:%d", ep.Name, ep.Port)
		})

		rows = append(rows, []any{
			def.Name,
			string(def.Spec.Platform),
			string(def.Spec.Driver.Kind()),
			def.Spec.Model,
			output.ValueOrDash(def.Spec.OS.Architecture),
			osLabel,
			output.ValueOrDash(strings.Join(epNames, ",")),
			output.ValueOrDash(def.Spec.Image),
		})
	}

	table := output.Table{
		Columns: []output.Column{
			{Name: "NAME"},
			{Name: "PLATFORM"},
			{Name: "DRIVER"},
			{Name: "MODEL"},
			{Name: "ARCH"},
			{Name: "OS"},
			{Name: "ENDPOINTS"},
			{
				Name: "IMAGE",
				Wide: true,
			},
		},
		Rows: rows,
	}

	return outOpts.PrintList(out, &list, kube.Scheme(), table)
}

func newListCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var (
		outOpts       output.Options
		allNamespaces bool
	)

	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List Devices in the current namespace (or across all namespaces with -A)",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			err := outOpts.Validate(true)
			if err != nil {
				return err
			}

			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			return runListDevices(cmd.Context(), clusterClient.Kube, namespace, allNamespaces, outOpts, cmd.OutOrStdout())
		},
	}

	cmd.Flags().BoolVarP(&allNamespaces, "all-namespaces", "A", false, "List Devices across all namespaces")
	outOpts.AddFlags(cmd, true)

	return cmd
}

func runListDevices(
	ctx context.Context,
	kube client.Client,
	namespace string,
	allNamespaces bool,
	outOpts output.Options,
	out io.Writer,
) error {
	listOpts := make([]client.ListOption, 0, 1)
	if !allNamespaces {
		listOpts = append(listOpts, client.InNamespace(namespace))
	}

	var list devicesv1alpha1.DeviceList

	err := kube.List(ctx, &list, listOpts...)
	if err != nil {
		return fmt.Errorf("list Devices: %w", err)
	}

	slices.SortFunc(list.Items, func(a, b devicesv1alpha1.Device) int {
		if a.Namespace != b.Namespace {
			return cmp.Compare(a.Namespace, b.Namespace)
		}

		return cmp.Compare(a.Name, b.Name)
	})

	now := time.Now()
	rows := make([][]any, 0, len(list.Items))

	for i := range list.Items {
		dev := &list.Items[i]

		row := make([]any, 0, 11)
		if allNamespaces {
			row = append(row, dev.Namespace)
		}

		row = append(row,
			dev.Name,
			output.ValueOrDash(string(dev.Status.Phase)),
			output.ValueOrDash(string(dev.Status.Platform)),
			output.ValueOrDash(string(dev.Status.DriverKind)),
			dev.Spec.DefinitionRef.Name,
			output.ValueOrDash(strings.Join(deviceWorkspaceNames(dev), ",")),
			output.ValueOrDash(formatEndpointStatusList(dev.Status.Endpoints)),
			output.ValueOrDash(dev.Status.RuntimePodName),
			output.ValueOrDash(dev.Status.ServiceName),
			output.FormatAge(dev.CreationTimestamp.Time, now),
		)
		rows = append(rows, row)
	}

	cols := make([]output.Column, 0, 11)
	if allNamespaces {
		cols = append(cols, output.Column{Name: "NAMESPACE"})
	}

	cols = append(cols,
		output.Column{Name: "NAME"},
		output.Column{Name: "PHASE"},
		output.Column{Name: "PLATFORM"},
		output.Column{Name: "DRIVER"},
		output.Column{Name: "DEFINITION"},
		output.Column{Name: "WORKSPACES"},
		output.Column{Name: "ENDPOINTS"},
		output.Column{
			Name: "POD",
			Wide: true,
		},
		output.Column{
			Name: "SERVICE",
			Wide: true,
		},
		output.Column{Name: "AGE"},
	)

	table := output.Table{
		Columns: cols,
		Rows:    rows,
	}

	return outOpts.PrintList(out, &list, kube.Scheme(), table)
}

func newGetCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	return cli.NewGetCommand(
		kubeconfigFlags,
		"Device",
		func() *devicesv1alpha1.Device {
			return new(devicesv1alpha1.Device)
		},
		deviceDetailFields,
	)
}

func deviceDetailFields(dev *devicesv1alpha1.Device) []output.Field {
	fields := []output.Field{
		{
			Name:  "Name",
			Value: dev.Name,
		},
		{
			Name:  "Namespace",
			Value: dev.Namespace,
		},
		{
			Name:  "Phase",
			Value: output.ValueOrDash(string(dev.Status.Phase)),
		},
		{
			Name:  "Platform",
			Value: output.ValueOrDash(string(dev.Status.Platform)),
		},
		{
			Name:  "Driver",
			Value: output.ValueOrDash(string(dev.Status.DriverKind)),
		},
		{
			Name:  "Definition",
			Value: dev.Spec.DefinitionRef.Name,
		},
		{
			Name:  "Pod",
			Value: output.ValueOrDash(dev.Status.RuntimePodName),
		},
		{
			Name:  "Service",
			Value: output.ValueOrDash(dev.Status.ServiceName),
		},
		{
			Name:  "Workspaces",
			Value: output.ValueOrDash(strings.Join(deviceWorkspaceNames(dev), ",")),
		},
		{
			Name:  "Endpoints",
			Value: output.ValueOrDash(formatEndpointStatusList(dev.Status.Endpoints)),
		},
	}

	fields = append(fields, cli.ResolvedRuntimeFields(
		dev.Status.Runtime,
		apimeta.FindStatusCondition(dev.Status.Conditions, devicesv1alpha1.DeviceConditionRuntimeResolved),
		apimeta.FindStatusCondition(dev.Status.Conditions, devicesv1alpha1.DeviceConditionOutdated),
	)...)

	if cond := apimeta.FindStatusCondition(dev.Status.Conditions, devicesv1alpha1.DeviceConditionReady); cond != nil {
		val := string(cond.Status)
		if cond.Reason != "" {
			val += " (" + cond.Reason + ")"
		}

		fields = append(fields, output.Field{
			Name:  "Ready",
			Value: val,
		})

		if cond.Status != metav1.ConditionTrue && cond.Message != "" {
			fields = append(fields, output.Field{
				Name:  "Message",
				Value: cond.Message,
			})
		}
	}

	return fields
}

func deviceWorkspaceNames(dev *devicesv1alpha1.Device) []string {
	if len(dev.Status.AttachedWorkspaces) > 0 {
		return dev.Status.AttachedWorkspaces
	}

	return lo.FilterMap(dev.Spec.Attachments, func(att devicesv1alpha1.DeviceWorkspaceAttachment, _ int) (string, bool) {
		return att.WorkspaceName, att.WorkspaceName != ""
	})
}

func formatEndpointStatusList(endpoints []devicesv1alpha1.DeviceEndpointStatus) string {
	parts := lo.Map(endpoints, func(ep devicesv1alpha1.DeviceEndpointStatus, _ int) string {
		return ep.Name + ":" + strconv.Itoa(int(ep.Port))
	})

	return strings.Join(parts, ",")
}
