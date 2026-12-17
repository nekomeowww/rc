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
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/rcctl/command"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
	"github.com/nekomeowww/rc/internal/rcctl/progress"
)

func newDesiredStateCommand(
	kubeconfigFlags *kubeconfig.Flags,
	use string,
	short string,
	targetState devicesv1alpha1.DeviceDesiredState,
) *cobra.Command {
	var (
		wait    bool
		timeout time.Duration
	)

	cmd := &cobra.Command{
		Use:   use + " NAME",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if wait && timeout <= 0 {
				return errors.New("--timeout must be positive when --wait is set")
			}

			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			generation, err := setDesiredState(cmd.Context(), clusterClient.Kube, namespace, args[0], targetState, cmd)
			if err != nil || !wait {
				return err
			}

			return waitForDevicePhase(cmd.Context(), clusterClient.Kube, namespace, args[0], desiredStateToPhase(targetState), generation, timeout, cmd)
		},
	}

	cmd.Flags().BoolVar(&wait, "wait", false, "Wait until the Device reaches the target phase")
	cmd.Flags().DurationVar(&timeout, "timeout", 5*time.Minute, "Maximum time to wait when --wait is set")

	return cmd
}

func desiredStateToPhase(state devicesv1alpha1.DeviceDesiredState) devicesv1alpha1.DevicePhase {
	switch state {
	case devicesv1alpha1.DeviceDesiredStatePaused:
		return devicesv1alpha1.DevicePhasePaused
	case devicesv1alpha1.DeviceDesiredStateSuspended:
		return devicesv1alpha1.DevicePhaseSuspended
	case devicesv1alpha1.DeviceDesiredStateRunning:
		return devicesv1alpha1.DevicePhaseRunning
	default:
		return devicesv1alpha1.DevicePhaseRunning
	}
}

func waitForDevicePhase(
	ctx context.Context,
	kube client.Client,
	namespace string,
	name string,
	targetPhase devicesv1alpha1.DevicePhase,
	minGeneration int64,
	timeout time.Duration,
	cmd *cobra.Command,
) error {
	if timeout <= 0 {
		return errors.New("--timeout must be positive when --wait is set")
	}

	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	spinner := progress.Start(cmd.ErrOrStderr(), fmt.Sprintf("Waiting for Device %s to reach %s", name, targetPhase))
	defer spinner.Stop()

	err := command.WaitUntil(waitCtx, command.DefaultPollInterval, func(pollCtx context.Context) (bool, error) {
		var current devicesv1alpha1.Device

		getErr := kube.Get(pollCtx, client.ObjectKey{Namespace: namespace, Name: name}, &current)
		if getErr != nil {
			return false, fmt.Errorf("get Device %q: %w", name, getErr)
		}

		if minGeneration > 0 && current.Status.ObservedGeneration < minGeneration {
			return false, nil
		}

		if current.Status.Phase == targetPhase {
			return true, nil
		}

		if current.Status.Phase == devicesv1alpha1.DevicePhaseFailed {
			return false, fmt.Errorf("device %s failed: %s", name, deviceFailureMessage(&current))
		}

		return false, nil
	})
	if err != nil {
		if waitCtx.Err() != nil {
			return fmt.Errorf("timed out waiting for Device %q to reach %s: %w", name, targetPhase, waitCtx.Err())
		}

		return err
	}

	spinner.Stop()

	return nil
}

func setDesiredState(
	ctx context.Context,
	kube client.Client,
	namespace string,
	name string,
	targetState devicesv1alpha1.DeviceDesiredState,
	cmd *cobra.Command,
) (int64, error) {
	var updatedGeneration int64

	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var dev devicesv1alpha1.Device

		getErr := kube.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &dev)
		if getErr != nil {
			return fmt.Errorf("get Device %s: %w", name, getErr)
		}

		dev.Spec.DesiredState = targetState

		updateErr := kube.Update(ctx, &dev)
		if updateErr != nil {
			return fmt.Errorf("update Device %s: %w", name, updateErr)
		}

		updatedGeneration = dev.Generation

		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("update Device %s desiredState=%s: %w", name, targetState, err)
	}

	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Set Device %s/%s desiredState=%s\n", namespace, name, targetState)

	return updatedGeneration, nil
}

func newDeleteCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var (
		wait    bool
		timeout time.Duration
	)

	cmd := &cobra.Command{
		Use:     "delete NAME",
		Aliases: []string{"rm"},
		Short:   "Delete a Device and its owned runtime resources",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if wait && timeout <= 0 {
				return errors.New("--timeout must be positive when --wait is set")
			}

			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			return runDeleteDevice(cmd.Context(), clusterClient.Kube, namespace, args[0], wait, timeout, cmd.OutOrStdout())
		},
	}

	cmd.Flags().BoolVar(&wait, "wait", false, "Wait until the Device resource is removed")
	cmd.Flags().DurationVar(&timeout, "timeout", 2*time.Minute, "Maximum time to wait when --wait is set")

	return cmd
}

func runDeleteDevice(
	ctx context.Context,
	kube client.Client,
	namespace string,
	name string,
	wait bool,
	timeout time.Duration,
	out io.Writer,
) error {
	if wait && timeout <= 0 {
		return errors.New("--timeout must be positive when --wait is set")
	}

	dev := &devicesv1alpha1.Device{
		ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
			Name:      name,
			Namespace: namespace,
		},
	}

	err := kube.Delete(ctx, dev)
	if err != nil {
		return fmt.Errorf("delete Device %q: %w", name, err)
	}

	if wait {
		waitCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		err = command.WaitUntil(waitCtx, command.DefaultPollInterval, func(pollCtx context.Context) (bool, error) {
			var existing devicesv1alpha1.Device

			getErr := kube.Get(pollCtx, client.ObjectKey{Namespace: namespace, Name: name}, &existing)
			if getErr != nil {
				if apierrors.IsNotFound(getErr) {
					return true, nil
				}

				return false, fmt.Errorf("get Device %q: %w", name, getErr)
			}

			return false, nil
		})
		if err != nil {
			if waitCtx.Err() != nil {
				return fmt.Errorf("timed out waiting for Device %q deletion: %w", name, waitCtx.Err())
			}

			return err
		}
	}

	_, _ = fmt.Fprintf(out, "Deleted Device %s/%s\n", namespace, name)

	return nil
}

func newAttachCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var alias string

	cmd := &cobra.Command{
		Use:   "attach NAME WORKSPACE",
		Short: "Attach a Device to a same-namespace Workspace",
		Long: `Attach a Device to a same-namespace Workspace without exposing Kubernetes credentials.

The controller hot-syncs a projected Secret into the Workspace at /run/rc/devices/
without restarting the Workspace Pod:
  /run/rc/devices/manifest.json   JSON list of attached devices, ClusterIP service addresses, and native endpoints
  /run/rc/devices/token-<alias>   Per-device scoped bearer token`,
		Example: `  # Attach ios-dev to ws-dev under alias "primary"
  rcctl devices attach ios-dev ws-dev --alias primary`,
		Args: cobra.ExactArgs(2),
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
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var dev devicesv1alpha1.Device

		getErr := kube.Get(ctx, client.ObjectKey{Namespace: namespace, Name: deviceName}, &dev)
		if getErr != nil {
			return fmt.Errorf("get Device %s: %w", deviceName, getErr)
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

		return kube.Update(ctx, &dev)
	})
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
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var dev devicesv1alpha1.Device

		getErr := kube.Get(ctx, client.ObjectKey{Namespace: namespace, Name: deviceName}, &dev)
		if getErr != nil {
			return fmt.Errorf("get Device %s: %w", deviceName, getErr)
		}

		filtered := make([]devicesv1alpha1.DeviceWorkspaceAttachment, 0, len(dev.Spec.Attachments))
		for _, att := range dev.Spec.Attachments {
			if att.WorkspaceName != workspaceName {
				filtered = append(filtered, att)
			}
		}

		dev.Spec.Attachments = filtered

		return kube.Update(ctx, &dev)
	})
	if err != nil {
		return fmt.Errorf("detach Device %s from Workspace %s: %w", deviceName, workspaceName, err)
	}

	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Detached Device %s/%s from Workspace %s\n", namespace, deviceName, workspaceName)

	return nil
}
