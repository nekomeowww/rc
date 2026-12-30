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

package hotmountctrl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/rcnode/nodestate"
	"github.com/nekomeowww/rc/pkg/cliargs"
	"golang.org/x/exp/collection/set"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	corev1 "k8s.io/api/core/v1"
	runtimeapi "k8s.io/cri-api/pkg/apis/runtime/v1"
)

// ContainerRuntime is the CRI surface the Controller needs: the host PID of a
// container, whose user namespace an idmapped mount uses, and running a
// command in it.
type ContainerRuntime interface {
	ContainerPID(ctx context.Context, containerID string) (int, error)
	ExecSync(ctx context.Context, containerID string, cmd []string, timeout time.Duration) (ExecResult, error)
}

// ExecResult is the result of a command run with ExecSync.
type ExecResult struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int32
}

// CRIClient is the ContainerRuntime of the node: it calls the CRI runtime
// service.
type CRIClient struct {
	conn    *grpc.ClientConn
	service runtimeapi.RuntimeServiceClient
}

// NewCRIClient connects to a CRI endpoint such as
// unix:///run/containerd/containerd.sock. The connection is made lazily.
func NewCRIClient(endpoint string) (*CRIClient, error) {
	if !strings.HasPrefix(endpoint, "unix://") {
		return nil, errors.New("CRI endpoint " + endpoint + " is not a unix:// address")
	}

	conn, err := grpc.NewClient(endpoint, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("create CRI client: %w", err)
	}

	return &CRIClient{
		conn:    conn,
		service: runtimeapi.NewRuntimeServiceClient(conn),
	}, nil
}

// Close closes the connection.
func (c *CRIClient) Close() error {
	err := c.conn.Close()
	if err != nil {
		return fmt.Errorf("close CRI connection: %w", err)
	}

	return nil
}

// NOTICE: CRI calls carry their own deadline, like the API calls of a pass
// (apiTimeout). rc-node holds the bus lock for a whole pass, so a runtime
// that never answers (a stuck Kata agent) would otherwise block every later
// pass and every CSI publish and unpublish on the node. ExecSync gets its
// command timeout plus execDeadlineGrace, so the runtime reports its own
// timeout first.
const (
	statusTimeout     = 10 * time.Second
	execDeadlineGrace = 5 * time.Second
)

// containerInfo is the verbose container info containerd returns under the
// "info" key of ContainerStatus.
//
// Source: https://github.com/containerd/containerd/blob/v2.2.0/internal/cri/server/container_status.go#L138-L150
// Source: https://github.com/containerd/containerd/blob/v2.2.0/internal/cri/server/container_status.go#L189-L195
// NOTICE: the verbose info is not part of the CRI API; CRI-O returns the PID
// under the same key and field name.
type containerInfo struct {
	Pid int `json:"pid"`
}

// ContainerPID returns the host PID of the container's init process.
func (c *CRIClient) ContainerPID(ctx context.Context, containerID string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()

	resp, err := c.service.ContainerStatus(ctx, &runtimeapi.ContainerStatusRequest{
		ContainerId: containerID,
		Verbose:     true,
	})
	if err != nil {
		return 0, fmt.Errorf("read status of container %s: %w", containerID, err)
	}

	var info containerInfo

	err = json.Unmarshal([]byte(resp.GetInfo()["info"]), &info)
	if err != nil {
		return 0, fmt.Errorf("decode verbose status of container %s: %w", containerID, err)
	}

	if info.Pid <= 0 {
		return 0, errors.New("container " + containerID + " has no running process")
	}

	return info.Pid, nil
}

// ExecSync runs cmd in the container and waits up to timeout.
func (c *CRIClient) ExecSync(ctx context.Context, containerID string, cmd []string, timeout time.Duration) (ExecResult, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout+execDeadlineGrace)
	defer cancel()

	resp, err := c.service.ExecSync(ctx, &runtimeapi.ExecSyncRequest{
		ContainerId: containerID,
		Cmd:         cmd,
		Timeout:     int64(timeout / time.Second),
	})
	if err != nil {
		return ExecResult{}, fmt.Errorf("exec in container %s: %w", containerID, err)
	}

	return ExecResult{
		Stdout:   resp.GetStdout(),
		Stderr:   resp.GetStderr(),
		ExitCode: resp.GetExitCode(),
	}, nil
}

// revalidate reads the detached mount point in every running container of
// the Workspace Pod that mounts the attachment's bus volume, so Kata and
// gVisor drop their view of the mount. A stopped container has no view left.
//
// NOTICE: under Kata, each container mounts its own virtiofs submount of a
// bus volume, so the runtime container and the Docker sidecar see the mount
// point through different guest superblocks. Each superblock caches its own
// dentry and inode of the mount point, and the guest sends FUSE FORGET for
// the detached file system only once every one of them is invalidated;
// until then virtiofsd keeps a file descriptor to it. The lookup only runs
// in the container whose superblock it invalidates, so every container
// that mounts the bus gets one.
// Source: https://github.com/torvalds/linux/blob/v6.18/fs/fuse/dir.c#L198-L284
// Source: https://github.com/torvalds/linux/blob/v6.18/fs/fuse/inode.c#L1755-L1765
// Reference: evidence note of ADR 0018, "Kata with Docker".
func (h host) revalidate(ctx context.Context, pod *corev1.Pod, a *nodestate.Attachment) error {
	for _, target := range revalidationTargets(pod, a) {
		cmd := cliargs.New(target.rcKube, hotmount.RevalidateSubcommand).
			String(hotmount.RevalidateFlagPath, target.path).
			Strings()

		result, err := h.runtime.ExecSync(ctx, target.containerID, cmd, execTimeout)
		if err != nil {
			return fmt.Errorf("container %s: %w", target.container, err)
		}

		if result.ExitCode != 0 {
			return errors.New("container " + target.container + ": exit code " + strconv.Itoa(int(result.ExitCode)) + ": " + strings.TrimSpace(string(result.Stderr)))
		}
	}

	return nil
}

// revalidationTarget is a running container that mounts a bus volume, and
// the mount point of an attachment inside it.
type revalidationTarget struct {
	container   string
	containerID string
	rcKube      string
	path        string
}

// revalidationTargets returns the running containers of pod, regular and
// restartable init containers, that mount the bus volume of the detached
// attachment's role without a sub path, with its mount point in each of
// them.
func revalidationTargets(pod *corev1.Pod, detached *nodestate.Attachment) []revalidationTarget {
	if pod == nil {
		return nil
	}

	volumes := set.Of[string]()
	for _, v := range pod.Spec.Volumes {
		if v.CSI != nil && v.CSI.Driver == hotmount.DriverName && v.CSI.VolumeAttributes[hotmount.AttributeRole] == detached.Role {
			volumes.Insert(v.Name)
		}
	}

	statuses := make(map[string]corev1.ContainerStatus)
	for _, status := range slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses) {
		statuses[status.Name] = status
	}

	var targets []revalidationTarget

	for _, container := range slices.Concat(pod.Spec.InitContainers, pod.Spec.Containers) {
		status, ok := statuses[container.Name]
		if !ok || status.State.Running == nil {
			continue
		}

		// The container ID is <runtime>://<id>.
		_, id, ok := strings.Cut(status.ContainerID, "://")
		if !ok || id == "" {
			continue
		}

		for _, mount := range container.VolumeMounts {
			if !volumes.Contains(mount.Name) || mount.SubPath != "" || mount.SubPathExpr != "" {
				continue
			}

			targets = append(targets, revalidationTarget{
				container:   container.Name,
				containerID: id,
				rcKube:      containerRCKube(container),
				path:        path.Join(mount.MountPath, detached.Rel),
			})
		}
	}

	return targets
}

// containerRCKube returns the rc-kube executable of container. The manager
// injects rc-kube outside PATH and runs the runtime container and the
// Docker sidecar with its absolute path, so an absolute rc-kube command is
// the one to run; otherwise the image provides rc-kube on PATH.
func containerRCKube(container corev1.Container) string {
	if len(container.Command) > 0 {
		executable := container.Command[0]
		if path.IsAbs(executable) && path.Base(executable) == podmanifest.BridgeCommand {
			return executable
		}
	}

	return podmanifest.BridgeCommand
}
