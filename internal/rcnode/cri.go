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

package rcnode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	runtimeapi "k8s.io/cri-api/pkg/apis/runtime/v1"
)

// containerRuntime is the CRI surface rc-node needs: the host PID of a
// container, whose user namespace an idmapped mount uses, and running a
// command in it.
type containerRuntime interface {
	ContainerPID(ctx context.Context, containerID string) (int, error)
	ExecSync(ctx context.Context, containerID string, cmd []string, timeout time.Duration) (execResult, error)
}

// execResult is the outcome of a command run with ExecSync.
type execResult struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int32
}

// criClient calls the CRI runtime service of the node.
type criClient struct {
	conn    *grpc.ClientConn
	service runtimeapi.RuntimeServiceClient
}

// newCRIClient connects to a CRI endpoint such as
// unix:///run/containerd/containerd.sock. The connection is made lazily.
func newCRIClient(endpoint string) (*criClient, error) {
	if !strings.HasPrefix(endpoint, "unix://") {
		return nil, errors.New("CRI endpoint " + endpoint + " is not a unix:// address")
	}

	conn, err := grpc.NewClient(endpoint, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("create CRI client: %w", err)
	}

	return &criClient{
		conn:    conn,
		service: runtimeapi.NewRuntimeServiceClient(conn),
	}, nil
}

// Close closes the connection.
func (c *criClient) Close() error {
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
func (c *criClient) ContainerPID(ctx context.Context, containerID string) (int, error) {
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
func (c *criClient) ExecSync(ctx context.Context, containerID string, cmd []string, timeout time.Duration) (execResult, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout+execDeadlineGrace)
	defer cancel()

	resp, err := c.service.ExecSync(ctx, &runtimeapi.ExecSyncRequest{
		ContainerId: containerID,
		Cmd:         cmd,
		Timeout:     int64(timeout / time.Second),
	})
	if err != nil {
		return execResult{}, fmt.Errorf("exec in container %s: %w", containerID, err)
	}

	return execResult{
		Stdout:   resp.GetStdout(),
		Stderr:   resp.GetStderr(),
		ExitCode: resp.GetExitCode(),
	}, nil
}
