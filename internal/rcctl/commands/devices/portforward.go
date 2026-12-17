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
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/rcctl/command"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
)

func newPortForwardCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var localPort int32

	cmd := &cobra.Command{
		Use:     "port-forward NAME [ENDPOINT|LOCAL:REMOTE|PORT]",
		Aliases: []string{"pf"},
		Short:   "Forward a local port to a Device Pod endpoint (defaults to the first advertised endpoint)",
		Example: `  # Forward the default display stream endpoint
  rcctl devices port-forward ios-dev

  # Forward a named endpoint from Device.status.endpoints to a custom local port
  rcctl devices port-forward ios-dev stream --local-port 7380

  # Forward an explicit local:remote port pair
  rcctl devices port-forward ios-dev 5555:5555`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			targetArg := ""
			if len(args) == 2 {
				targetArg = args[1]
			}

			if cmd.Flags().Changed("local-port") {
				if localPort < 1 || localPort > 65535 {
					return fmt.Errorf("invalid --local-port %d (expected 1-65535)", localPort)
				}

				if strings.Contains(targetArg, ":") {
					return errors.New("cannot combine --local-port with an explicit LOCAL:REMOTE port specification")
				}
			}

			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			var dev devicesv1alpha1.Device

			err = clusterClient.Kube.Get(cmd.Context(), client.ObjectKey{Namespace: namespace, Name: args[0]}, &dev)
			if err != nil {
				return fmt.Errorf("get Device %q: %w", args[0], err)
			}

			if dev.Status.RuntimePodName == "" {
				return fmt.Errorf("device %q has no running Pod (phase=%s)", args[0], dev.Status.Phase)
			}

			portSpec, err := resolvePortForwardSpec(&dev, targetArg, localPort)
			if err != nil {
				return err
			}

			sigCtx, cancel := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer cancel()

			return command.ForwardPodPort(
				sigCtx,
				clusterClient,
				namespace,
				dev.Status.RuntimePodName,
				portSpec,
				cmd.OutOrStdout(),
				cmd.ErrOrStderr(),
			)
		},
	}

	cmd.Flags().Int32Var(&localPort, "local-port", 0, "Local port to bind when forwarding a named endpoint (defaults to the remote port)")

	return cmd
}

func resolvePortForwardSpec(dev *devicesv1alpha1.Device, target string, localPort int32) (string, error) {
	if localPort < 0 || localPort > 65535 {
		return "", fmt.Errorf("invalid --local-port %d (expected 1-65535)", localPort)
	}

	if strings.Contains(target, ":") {
		if localPort != 0 {
			return "", errors.New("cannot combine --local-port with an explicit LOCAL:REMOTE port specification")
		}

		local, remote, err := parsePortPair(target)
		if err != nil {
			return "", err
		}

		return fmt.Sprintf("%d:%d", local, remote), nil
	}

	var remotePort int32

	switch target {
	case "":
		if len(dev.Status.Endpoints) == 0 {
			return "", fmt.Errorf("device %q advertises no endpoints; pass an explicit LOCAL:REMOTE port", dev.Name)
		}

		remotePort = dev.Status.Endpoints[0].Port
	default:
		for _, ep := range dev.Status.Endpoints {
			if ep.Name == target {
				remotePort = ep.Port

				break
			}
		}

		if remotePort == 0 {
			parsed, err := strconv.ParseInt(target, 10, 32)
			if err == nil {
				if parsed < 1 || parsed > 65535 {
					return "", fmt.Errorf("invalid port %q (expected 1-65535)", target)
				}

				remotePort = int32(parsed)
			} else {
				return "", fmt.Errorf("endpoint %q not found on Device %q (available: %s)", target, dev.Name, formatEndpointStatusList(dev.Status.Endpoints))
			}
		}
	}

	if localPort == 0 {
		localPort = remotePort
	}

	return fmt.Sprintf("%d:%d", localPort, remotePort), nil
}

func parsePortPair(raw string) (int32, int32, error) {
	localRaw, remoteRaw, found := strings.Cut(raw, ":")
	if !found || strings.Contains(remoteRaw, ":") {
		return 0, 0, fmt.Errorf("invalid port mapping %q (expected LOCAL:REMOTE)", raw)
	}

	local, err := parsePortNumber(localRaw)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid local port in %q: %w", raw, err)
	}

	remote, err := parsePortNumber(remoteRaw)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid remote port in %q: %w", raw, err)
	}

	return local, remote, nil
}

func parsePortNumber(raw string) (int32, error) {
	parsed, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 32)
	if err != nil || parsed < 1 || parsed > 65535 {
		return 0, fmt.Errorf("port %q must be between 1 and 65535", raw)
	}

	return int32(parsed), nil
}

func newLogsCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var (
		follow    bool
		tailLines int64
		container string
	)

	cmd := &cobra.Command{
		Use:   "logs NAME",
		Short: "Stream logs from a Device runtime Pod",
		Example: `  # Print recent Device logs
  rcctl devices logs ios-dev --tail 100

  # Follow live logs from a specific sidecar container
  rcctl devices logs ios-dev -f -c gateway-connector`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			return runDeviceLogs(cmd.Context(), clusterClient, namespace, args[0], container, follow, tailLines, cmd.OutOrStdout())
		},
	}

	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "Stream logs continuously")
	cmd.Flags().Int64Var(&tailLines, "tail", 200, "Number of recent log lines to show")
	cmd.Flags().StringVarP(&container, "container", "c", "device", "Container name inside the Device Pod")

	return cmd
}

func runDeviceLogs(
	ctx context.Context,
	clusterClient *cluster.Client,
	namespace string,
	name string,
	container string,
	follow bool,
	tailLines int64,
	out io.Writer,
) error {
	var dev devicesv1alpha1.Device

	err := clusterClient.Kube.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &dev)
	if err != nil {
		return fmt.Errorf("get Device %q: %w", name, err)
	}

	if dev.Status.RuntimePodName == "" {
		return fmt.Errorf("device %q has no active Pod (phase=%s)", name, dev.Status.Phase)
	}

	logOpts := &corev1.PodLogOptions{
		Container: container,
		Follow:    follow,
	}
	if tailLines > 0 {
		logOpts.TailLines = &tailLines
	}

	stream, err := clusterClient.Kubernetes.CoreV1().Pods(namespace).GetLogs(dev.Status.RuntimePodName, logOpts).Stream(ctx)
	if err != nil {
		return fmt.Errorf("stream logs for Pod %q: %w", dev.Status.RuntimePodName, err)
	}

	defer func() { _ = stream.Close() }()

	_, err = io.Copy(out, stream)
	if err != nil {
		return fmt.Errorf("copy logs: %w", err)
	}

	return nil
}
