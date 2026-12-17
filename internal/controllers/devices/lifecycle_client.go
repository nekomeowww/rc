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
	"net"
	"strconv"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
)

const (
	// DefaultInternalLifecyclePort is the dedicated controller-only internal
	// gRPC port served by rc-kube inside Device Pods. It is never advertised in
	// Device.status.endpoints or exposed via the Workspace-facing Service.
	DefaultInternalLifecyclePort int32 = 44774
)

// LifecycleClient talks to rc-kube's isolated internal DeviceLifecycleService
// gRPC endpoint inside a Device Pod.
type LifecycleClient interface {
	GetStatus(ctx context.Context, podIP string, port int32, token string) (*devicev1alpha1.GetStatusResponse, error)
	Start(ctx context.Context, podIP string, port int32, token string) error
	Stop(ctx context.Context, podIP string, port int32, token string, force bool) error
	Reboot(ctx context.Context, podIP string, port int32, token string, force bool) error
	Pause(ctx context.Context, podIP string, port int32, token string) error
	Resume(ctx context.Context, podIP string, port int32, token string) error
}

// GRPCLifecycleClient is the default LifecycleClient backed by gRPC.
type GRPCLifecycleClient struct {
	dialOpts []grpc.DialOption
}

var _ LifecycleClient = (*GRPCLifecycleClient)(nil)

// NewGRPCLifecycleClient constructs a LifecycleClient using gRPC.
func NewGRPCLifecycleClient(opts ...grpc.DialOption) *GRPCLifecycleClient {
	if len(opts) == 0 {
		opts = []grpc.DialOption{
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		}
	}

	return &GRPCLifecycleClient{
		dialOpts: opts,
	}
}

func withInternalAuth(ctx context.Context, token string) context.Context {
	if token == "" {
		return ctx
	}

	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
}

func (c *GRPCLifecycleClient) GetStatus(ctx context.Context, podIP string, port int32, token string) (*devicev1alpha1.GetStatusResponse, error) {
	conn, err := c.dial(podIP, port)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()

	client := devicev1alpha1.NewDeviceLifecycleServiceClient(conn)

	return client.GetStatus(withInternalAuth(ctx, token), &devicev1alpha1.GetStatusRequest{})
}

func (c *GRPCLifecycleClient) Start(ctx context.Context, podIP string, port int32, token string) error {
	conn, err := c.dial(podIP, port)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	client := devicev1alpha1.NewDeviceLifecycleServiceClient(conn)
	_, err = client.Start(withInternalAuth(ctx, token), &devicev1alpha1.StartRequest{})

	return err
}

func (c *GRPCLifecycleClient) Stop(ctx context.Context, podIP string, port int32, token string, force bool) error {
	conn, err := c.dial(podIP, port)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	client := devicev1alpha1.NewDeviceLifecycleServiceClient(conn)
	_, err = client.Stop(withInternalAuth(ctx, token), &devicev1alpha1.StopRequest{
		Force: force,
	})

	return err
}

func (c *GRPCLifecycleClient) Reboot(ctx context.Context, podIP string, port int32, token string, force bool) error {
	conn, err := c.dial(podIP, port)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	client := devicev1alpha1.NewDeviceLifecycleServiceClient(conn)
	_, err = client.Reboot(withInternalAuth(ctx, token), &devicev1alpha1.RebootRequest{
		Force: force,
	})

	return err
}

func (c *GRPCLifecycleClient) Pause(ctx context.Context, podIP string, port int32, token string) error {
	conn, err := c.dial(podIP, port)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	client := devicev1alpha1.NewDeviceLifecycleServiceClient(conn)
	_, err = client.Pause(withInternalAuth(ctx, token), &devicev1alpha1.PauseRequest{})

	return err
}

func (c *GRPCLifecycleClient) Resume(ctx context.Context, podIP string, port int32, token string) error {
	conn, err := c.dial(podIP, port)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	client := devicev1alpha1.NewDeviceLifecycleServiceClient(conn)
	_, err = client.Resume(withInternalAuth(ctx, token), &devicev1alpha1.ResumeRequest{})

	return err
}

func (c *GRPCLifecycleClient) dial(podIP string, port int32) (*grpc.ClientConn, error) {
	if port <= 0 {
		port = DefaultInternalLifecyclePort
	}

	target := net.JoinHostPort(podIP, strconv.Itoa(int(port)))

	conn, err := grpc.NewClient(target, c.dialOpts...)
	if err != nil {
		return nil, fmt.Errorf("dial device lifecycle %s: %w", target, err)
	}

	return conn, nil
}
