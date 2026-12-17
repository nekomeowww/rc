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
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
)

func newAttachCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var (
		workspaceName string
		alias         string
	)

	cmd := &cobra.Command{
		Use:   "attach NAME",
		Short: "Attach a Device to a Workspace",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(workspaceName) == "" {
				return errors.New("--workspace is required")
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

			patch := client.MergeFrom(dev.DeepCopy())
			for _, att := range dev.Spec.Attachments {
				if att.WorkspaceName == workspaceName {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "device/%s already attached to workspace/%s\n", dev.Name, workspaceName)
					return nil
				}
			}

			dev.Spec.Attachments = append(dev.Spec.Attachments, devicesv1alpha1.DeviceWorkspaceAttachment{
				WorkspaceName: workspaceName,
				Alias:         alias,
			})

			err = clusterClient.Kube.Patch(cmd.Context(), &dev, patch)
			if err != nil {
				return fmt.Errorf("patch Device %s/%s attachments: %w", namespace, dev.Name, err)
			}

			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "device/%s attached to workspace/%s\n", dev.Name, workspaceName)

			return nil
		},
	}

	cmd.Flags().StringVar(&workspaceName, "workspace", "", "Same-namespace Workspace name (required)")
	cmd.Flags().StringVar(&alias, "alias", "", "Optional alias inside the Workspace")

	return cmd
}

func newDetachCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var workspaceName string

	cmd := &cobra.Command{
		Use:   "detach NAME",
		Short: "Detach a Device from a Workspace",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(workspaceName) == "" {
				return errors.New("--workspace is required")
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

			patch := client.MergeFrom(dev.DeepCopy())

			dev.Spec.Attachments = slices.DeleteFunc(dev.Spec.Attachments, func(att devicesv1alpha1.DeviceWorkspaceAttachment) bool {
				return att.WorkspaceName == workspaceName
			})

			err = clusterClient.Kube.Patch(cmd.Context(), &dev, patch)
			if err != nil {
				return fmt.Errorf("patch Device %s/%s attachments: %w", namespace, dev.Name, err)
			}

			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "device/%s detached from workspace/%s\n", dev.Name, workspaceName)

			return nil
		},
	}

	cmd.Flags().StringVar(&workspaceName, "workspace", "", "Same-namespace Workspace name (required)")

	return cmd
}

func newStateCommand(kubeconfigFlags *kubeconfig.Flags, desired devicesv1alpha1.DeviceDesiredState) *cobra.Command {
	use := "start NAME"
	short := "Start or resume a Device"

	switch desired {
	case devicesv1alpha1.DeviceDesiredStatePaused:
		use = "pause NAME"
		short = "Freeze a running Device at 0% CPU for sub-300ms resume"
	case devicesv1alpha1.DeviceDesiredStateSuspended:
		use = "stop NAME"
		short = "Suspend a running Device while retaining state"
	case devicesv1alpha1.DeviceDesiredStateRunning:
	}

	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return fmt.Errorf("connect to cluster: %w", err)
			}

			var dev devicesv1alpha1.Device

			err = clusterClient.Kube.Get(cmd.Context(), types.NamespacedName{Namespace: namespace, Name: args[0]}, &dev)
			if err != nil {
				return fmt.Errorf("get Device %s/%s: %w", namespace, args[0], err)
			}

			patch := client.MergeFrom(dev.DeepCopy())

			dev.Spec.DesiredState = desired

			err = clusterClient.Kube.Patch(cmd.Context(), &dev, patch)
			if err != nil {
				return fmt.Errorf("patch Device %s/%s desiredState: %w", namespace, dev.Name, err)
			}

			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "device/%s desiredState=%s\n", dev.Name, desired)

			return nil
		},
	}
}

func newDeleteCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	return &cobra.Command{
		Use:   "delete NAME",
		Short: "Delete a Device and its owned runtime resources",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return fmt.Errorf("connect to cluster: %w", err)
			}

			dev := &devicesv1alpha1.Device{
				Name:      args[0],
				Namespace: namespace,
			}

			err = clusterClient.Kube.Delete(cmd.Context(), dev)
			if err != nil {
				return fmt.Errorf("delete Device %s/%s: %w", namespace, args[0], err)
			}

			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "device/%s deletion requested\n", args[0])

			return nil
		},
	}
}
