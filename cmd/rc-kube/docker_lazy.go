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

package main

import (
	"github.com/spf13/cobra"

	"github.com/nekomeowww/rc/internal/rckube/dockerlazy"
)

// newDockerLazyCommand returns the `rc-kube docker-lazy` subcommand.
//
// Design:
//   - Implements user-space Unix socket activation for DinD sidecars running in
//     minimal containers (such as Alpine-based docker:27-dind) that have no
//     systemd init. Conceptually equivalent to systemd's docker.socket +
//     systemd-socket-proxyd, Podman's socket-activated API service, and
//     OrbStack's lazy Docker socket proxy:
//   - https://www.freedesktop.org/software/systemd/man/latest/systemd-socket-proxyd.html
//   - https://docs.docker.com/engine/daemon/systemd/
//   - https://docs.podman.io/en/latest/markdown/podman-system-service.1.html
//   - On container start, it binds the public socket (--listen) immediately in
//     milliseconds without waiting for dockerd or formatting any backing block
//     device, keeping idle Workspaces at ~0 dockerd memory and allowing the
//     Pod's main rc-kube container to start without blocking on a KEP-753
//     StartupProbe.
//   - On the first client connection, it serializes optional ext4 block-device
//     setup (--block-device -> --mount-path) and spawns dockerd on an internal
//     socket (--upstream), then transparently proxies every connection.
//   - Once started, dockerd stays alive until the sidecar receives SIGTERM
//     (Workspace suspension/shutdown) so long-running background containers
//     (such as `docker compose up -d` databases) are never killed while the
//     Workspace is active.
func newDockerLazyCommand() *cobra.Command {
	opts := dockerlazy.Options{
		Group:        1000,
		MountPath:    "/var/lib/docker",
		ReadyTimeout: dockerlazy.DefaultReadyTimeout,
	}

	cmd := &cobra.Command{
		Use:   "docker-lazy [flags] -- <daemon-command> [args...]",
		Short: "Socket-activate dockerd on first client connection",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return dockerlazy.Run(cmd.Context(), opts, args)
		},
	}

	cmd.Flags().StringVar(&opts.Listen, "listen", "", "Public Unix socket path to listen on")
	cmd.Flags().StringVar(&opts.Upstream, "upstream", "", "Internal Unix socket path that dockerd listens on")
	cmd.Flags().IntVar(&opts.Group, "group", opts.Group, "Group ID owning the public Unix socket")
	cmd.Flags().StringVar(&opts.BlockDevice, "block-device", "", "Optional raw block device to format (ext4) and mount before starting dockerd")
	cmd.Flags().StringVar(&opts.MountPath, "mount-path", opts.MountPath, "Mount point for --block-device")
	cmd.Flags().DurationVar(&opts.ReadyTimeout, "ready-timeout", opts.ReadyTimeout, "Maximum time to wait for dockerd to accept connections")

	_ = cmd.MarkFlagRequired("listen")
	_ = cmd.MarkFlagRequired("upstream")

	return cmd
}
