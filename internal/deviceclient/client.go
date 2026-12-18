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

package deviceclient

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
)

const (
	// DefaultInternalLifecyclePort is the dedicated controller-only internal
	// gRPC port served by rc-kube inside Device Pods. It is never advertised in
	// Device.status.endpoints or exposed via the Workspace-facing Service.
	DefaultInternalLifecyclePort = 44774

	// DefaultHardwarePort is the DeviceHardwareService gRPC port served by
	// rc-kube inside Device Pods.
	DefaultHardwarePort = 44775

	defaultClientTimeout = 10 * time.Second
)

type clientOptions struct {
	timeout  time.Duration
	dialOpts []grpc.DialOption
}

// ClientOption configures a LifecycleClient.
type ClientOption func(*clientOptions)

// WithClientTimeout sets the default per-RPC timeout applied when the caller's
// context does not already carry an earlier deadline.
func WithClientTimeout(d time.Duration) ClientOption {
	return func(o *clientOptions) {
		if d > 0 {
			o.timeout = d
		}
	}
}

// WithDialOptions appends gRPC dial options used when connecting to Device Pods.
func WithDialOptions(opts ...grpc.DialOption) ClientOption {
	return func(o *clientOptions) {
		o.dialOpts = append(o.dialOpts, opts...)
	}
}

type stopOptions struct {
	force bool
}

// StopOption configures Stop behavior.
type StopOption func(*stopOptions)

// WithForce requests immediate termination without graceful guest shutdown.
func WithForce() StopOption {
	return func(o *stopOptions) {
		o.force = true
	}
}

func applyStopOptions(opts []StopOption) stopOptions {
	var cfg stopOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	return cfg
}

// LifecycleClient talks to rc-kube's isolated internal DeviceLifecycleService
// gRPC endpoint inside a Device Pod.
type LifecycleClient struct {
	timeout  time.Duration
	dialOpts []grpc.DialOption
}

// NewLifecycleClient constructs a LifecycleClient with optional timeout and
// gRPC dial options.
func NewLifecycleClient(opts ...ClientOption) *LifecycleClient {
	cfg := clientOptions{
		timeout: defaultClientTimeout,
	}

	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	// Prepend insecure credentials as the default so callers passing only
	// grpc.WithContextDialer still have transport credentials, while explicit
	// grpc.WithTransportCredentials in cfg.dialOpts overrides this default.
	dialOpts := make([]grpc.DialOption, 0, 1+len(cfg.dialOpts))
	dialOpts = append(dialOpts, grpc.WithTransportCredentials(insecure.NewCredentials()))
	dialOpts = append(dialOpts, cfg.dialOpts...)

	return &LifecycleClient{
		timeout:  cfg.timeout,
		dialOpts: dialOpts,
	}
}

// GetStatus queries the guest lifecycle state and activity timestamps from a Device Pod.
func (c *LifecycleClient) GetStatus(ctx context.Context, podIP, token string) (*devicev1alpha1.GetStatusResponse, error) {
	conn, err := c.dial(podIP)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()

	callCtx, cancel := c.prepareCallContext(ctx, token)
	defer cancel()

	client := devicev1alpha1.NewDeviceLifecycleServiceClient(conn)

	resp, err := client.GetStatus(callCtx, &devicev1alpha1.GetStatusRequest{})
	if err != nil {
		return nil, fmt.Errorf("get device status: %w", err)
	}

	return resp, nil
}

// Start boots the guest inside the Device Pod.
func (c *LifecycleClient) Start(ctx context.Context, podIP, token string) error {
	conn, err := c.dial(podIP)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	callCtx, cancel := c.prepareCallContext(ctx, token)
	defer cancel()

	client := devicev1alpha1.NewDeviceLifecycleServiceClient(conn)

	_, err = client.Start(callCtx, &devicev1alpha1.StartRequest{})
	if err != nil {
		return fmt.Errorf("start device: %w", err)
	}

	return nil
}

// Pause suspends the guest inside the Device Pod.
func (c *LifecycleClient) Pause(ctx context.Context, podIP, token string) error {
	conn, err := c.dial(podIP)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	callCtx, cancel := c.prepareCallContext(ctx, token)
	defer cancel()

	client := devicev1alpha1.NewDeviceLifecycleServiceClient(conn)

	_, err = client.Pause(callCtx, &devicev1alpha1.PauseRequest{})
	if err != nil {
		return fmt.Errorf("pause device: %w", err)
	}

	return nil
}

// Resume unfreezes a paused guest inside the Device Pod.
func (c *LifecycleClient) Resume(ctx context.Context, podIP, token string) error {
	conn, err := c.dial(podIP)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	callCtx, cancel := c.prepareCallContext(ctx, token)
	defer cancel()

	client := devicev1alpha1.NewDeviceLifecycleServiceClient(conn)

	_, err = client.Resume(callCtx, &devicev1alpha1.ResumeRequest{})
	if err != nil {
		return fmt.Errorf("resume device: %w", err)
	}

	return nil
}

// Stop terminates the guest inside the Device Pod.
func (c *LifecycleClient) Stop(ctx context.Context, podIP, token string, opts ...StopOption) error {
	conn, err := c.dial(podIP)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	callCtx, cancel := c.prepareCallContext(ctx, token)
	defer cancel()

	stopCfg := applyStopOptions(opts)
	client := devicev1alpha1.NewDeviceLifecycleServiceClient(conn)

	_, err = client.Stop(callCtx, &devicev1alpha1.StopRequest{
		Force: stopCfg.force,
	})
	if err != nil {
		return fmt.Errorf("stop device: %w", err)
	}

	return nil
}

func (c *LifecycleClient) dial(podIP string) (*grpc.ClientConn, error) {
	podIP = strings.TrimSpace(podIP)
	if podIP == "" {
		return nil, errors.New("device lifecycle pod IP is required")
	}

	target := net.JoinHostPort(podIP, strconv.Itoa(DefaultInternalLifecyclePort))

	conn, err := grpc.NewClient(target, c.dialOpts...)
	if err != nil {
		return nil, fmt.Errorf("dial device lifecycle %s: %w", target, err)
	}

	return conn, nil
}

func (c *LifecycleClient) prepareCallContext(ctx context.Context, token string) (context.Context, context.CancelFunc) {
	cancel := func() {}

	if c.timeout > 0 {
		deadline, hasDeadline := ctx.Deadline()
		if !hasDeadline || time.Until(deadline) > c.timeout {
			ctx, cancel = context.WithTimeout(ctx, c.timeout)
		}
	}

	if token != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
	}

	return ctx, cancel
}
