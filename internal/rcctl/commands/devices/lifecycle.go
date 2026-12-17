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
	"context"
	"fmt"

	"github.com/spf13/cobra"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
)

func newDesiredStateCommand(
	kubeconfigFlags *kubeconfig.Flags,
	use string,
	short string,
	targetState devicesv1alpha1.DeviceDesiredState,
) *cobra.Command {
	return &cobra.Command{
		Use:   use + " NAME",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			return setDesiredState(cmd.Context(), clusterClient.Kube, namespace, args[0], targetState, cmd)
		},
	}
}

func setDesiredState(
	ctx context.Context,
	kube client.Client,
	namespace string,
	name string,
	targetState devicesv1alpha1.DeviceDesiredState,
	cmd *cobra.Command,
) error {
	var dev devicesv1alpha1.Device

	err := kube.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &dev)
	if err != nil {
		return fmt.Errorf("get Device %s: %w", name, err)
	}

	dev.Spec.DesiredState = targetState

	err = kube.Update(ctx, &dev)
	if err != nil {
		return fmt.Errorf("update Device %s desiredState=%s: %w", name, targetState, err)
	}

	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Set Device %s/%s desiredState=%s\n", namespace, name, targetState)

	return nil
}

func newDeleteCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	return &cobra.Command{
		Use:   "delete NAME",
		Short: "Delete a Device and its owned runtime resources",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			dev := &devicesv1alpha1.Device{
				ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
					Name:      args[0],
					Namespace: namespace,
				},
			}

			err = clusterClient.Kube.Delete(cmd.Context(), dev)
			if err != nil {
				return fmt.Errorf("delete Device %s: %w", args[0], err)
			}

			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted Device %s/%s\n", namespace, args[0])

			return nil
		},
	}
}

func newAttachCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var alias string

	cmd := &cobra.Command{
		Use:   "attach NAME WORKSPACE",
		Short: "Attach a Device to a same-namespace Workspace",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			return attachWorkspace(cmd.Context(), clusterClient.Kube, namespace, args[0], args[1], alias, cmd)
		},
	}

	cmd.Flags().StringVar(&alias, "alias", "", "Alias exposed under /run/rc/devices/ inside the Workspace")

	return cmd
}

func attachWorkspace(
	ctx context.Context,
	kube client.Client,
	namespace string,
	deviceName string,
	workspaceName string,
	alias string,
	cmd *cobra.Command,
) error {
	var dev devicesv1alpha1.Device

	err := kube.Get(ctx, types.NamespacedName{Namespace: namespace, Name: deviceName}, &dev)
	if err != nil {
		return fmt.Errorf("get Device %s: %w", deviceName, err)
	}

	updated := false
	for i := range dev.Spec.Attachments {
		if dev.Spec.Attachments[i].WorkspaceName == workspaceName {
			dev.Spec.Attachments[i].Alias = alias
			updated = true

			break
		}
	}

	if !updated {
		dev.Spec.Attachments = append(dev.Spec.Attachments, devicesv1alpha1.DeviceWorkspaceAttachment{
			WorkspaceName: workspaceName,
			Alias:         alias,
		})
	}

	err = kube.Update(ctx, &dev)
	if err != nil {
		return fmt.Errorf("attach Device %s to Workspace %s: %w", deviceName, workspaceName, err)
	}

	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Attached Device %s/%s to Workspace %s\n", namespace, deviceName, workspaceName)

	return nil
}

func newDetachCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	return &cobra.Command{
		Use:   "detach NAME WORKSPACE",
		Short: "Detach a Device from a Workspace",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			return detachWorkspace(cmd.Context(), clusterClient.Kube, namespace, args[0], args[1], cmd)
		},
	}
}

func detachWorkspace(
	ctx context.Context,
	kube client.Client,
	namespace string,
	deviceName string,
	workspaceName string,
	cmd *cobra.Command,
) error {
	var dev devicesv1alpha1.Device

	err := kube.Get(ctx, types.NamespacedName{Namespace: namespace, Name: deviceName}, &dev)
	if err != nil {
		return fmt.Errorf("get Device %s: %w", deviceName, err)
	}

	filtered := make([]devicesv1alpha1.DeviceWorkspaceAttachment, 0, len(dev.Spec.Attachments))
	for _, att := range dev.Spec.Attachments {
		if att.WorkspaceName != workspaceName {
			filtered = append(filtered, att)
		}
	}

	dev.Spec.Attachments = filtered

	err = kube.Update(ctx, &dev)
	if err != nil {
		return fmt.Errorf("detach Device %s from Workspace %s: %w", deviceName, workspaceName, err)
	}

	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Detached Device %s/%s from Workspace %s\n", namespace, deviceName, workspaceName)

	return nil
}
