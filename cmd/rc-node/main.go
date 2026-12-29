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

// Command rc-node is the rc node plugin (ADR 0018). It runs privileged on
// every Linux node as a DaemonSet, serves the CSI driver of the Workspace
// hot-mount bus, attaches and detaches Worktree hot mounts in the Workspace
// Pods of its node, and releases terminating carrier Pods.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/go-logr/logr"
	"github.com/spf13/cobra"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/klog/v2"

	"github.com/nekomeowww/rc/internal/rcnode"
	"github.com/nekomeowww/rc/internal/version"
)

const nodeNameEnv = "NODE_NAME"

func main() {
	os.Exit(run())
}

func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	err := newCommand().ExecuteContext(ctx)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "rc-node: error: %v\n", err)

		return 2
	}

	return 0
}

func newCommand() *cobra.Command {
	cfg := rcnode.Config{
		NodeName:    os.Getenv(nodeNameEnv),
		CSIEndpoint: "unix:///csi/csi.sock",
		KubeletDir:  "/var/lib/kubelet",
		StateDir:    "/var/lib/rc/node",
		CRIEndpoint: "unix:///run/containerd/containerd.sock",
	}

	command := &cobra.Command{
		Use:   "rc-node",
		Short: "Serve the rc hot-mount CSI driver and Worktree hot mounts on a node",
		Long: `rc-node serves the CSI Identity and Node services of the driver
hotmounts.workspaces.rc.ayaka.io and reconciles the Worktree hot mounts of the
Workspace Pods on one node (ADR 0018).

It must run privileged with hostPID, as root, with:
  - the kubelet directory (--kubelet-dir) mounted at the same path as on the
    host, with Bidirectional mount propagation;
  - the state directory (--state-dir) on a host path, so records survive a
    restart;
  - the CRI socket (--cri-endpoint);
  - the CSI socket directory (--csi-endpoint) shared with
    node-driver-registrar, usually the host path
    <kubelet-dir>/plugins/hotmounts.workspaces.rc.ayaka.io;
  - the host directories of hostPath or local PersistentVolumes used as
    Worktrees, at the same path as on the host.

The state directory holds buses/<pod-uid>/<role> (the bus directories),
records/<pod-uid>.json (the mounts rc-node attached), and
volumes/<volume-id>.json (the published bus volumes).

It needs get, list, and watch on Pods, patch on pods/status, get on
PersistentVolumeClaims and PersistentVolumes, and create and patch on
events.events.k8s.io.`,
		Version:       version.Version,
		SilenceErrors: true,
		SilenceUsage:  true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			logger := logr.FromSlogHandler(slog.NewJSONHandler(os.Stderr, nil))
			klog.SetLogger(logger)

			restConfig, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
				clientcmd.NewDefaultClientConfigLoadingRules(),
				&clientcmd.ConfigOverrides{},
			).ClientConfig()
			if err != nil {
				return fmt.Errorf("load Kubernetes client configuration: %w", err)
			}

			cfg.RESTConfig = restConfig
			cfg.Log = logger

			return rcnode.Run(cmd.Context(), cfg)
		},
	}

	flags := command.Flags()
	flags.StringVar(&cfg.NodeName, "node-name", cfg.NodeName, "Name of the node rc-node serves (default from $"+nodeNameEnv+")")
	flags.StringVar(&cfg.CSIEndpoint, "csi-endpoint", cfg.CSIEndpoint, "unix:// address the CSI Identity and Node services listen on")
	flags.StringVar(&cfg.KubeletDir, "kubelet-dir", cfg.KubeletDir, "kubelet root directory, at the same path as on the host")
	flags.StringVar(&cfg.StateDir, "state-dir", cfg.StateDir, "Directory for bus directories and mount records")
	flags.StringVar(&cfg.CRIEndpoint, "cri-endpoint", cfg.CRIEndpoint, "unix:// address of the CRI runtime service")
	flags.StringVar(&cfg.HealthListen, "health-listen", "", "Address of the /healthz endpoint, for example :18081 (empty disables it)")

	return command
}
