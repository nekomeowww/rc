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

package devicesv1

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
	"github.com/nekomeowww/rc/internal/datad/grpc/interceptors"
)

const (
	// DefaultInternalLifecyclePort is the dedicated controller-only internal
	// gRPC port served by rc-kube inside Device Pods. It is never advertised in
	// Device.status.endpoints or exposed via the Workspace-facing Service.
	DefaultInternalLifecyclePort = 44774

	defaultClientTimeout = 10 * time.Second
)

type options struct {
	timeout  time.Duration
	dialOpts []grpc.DialOption
}

// CallOption configures a Client.
type CallOption func(*options)

// WithClientTimeout sets the default per-RPC timeout applied when the caller's
// context does not already carry an earlier deadline.
func WithClientTimeout(d time.Duration) CallOption {
	return func(o *options) {
		if d > 0 {
			o.timeout = d
		}
	}
}

// WithDialOptions appends gRPC dial options used when connecting to Device Pods.
func WithDialOptions(opts ...grpc.DialOption) CallOption {
	return func(o *options) {
		o.dialOpts = append(o.dialOpts, opts...)
	}
}

// Client owns one connection to the internal DeviceLifecycleService of a Device Pod.
type Client struct {
	devicev1alpha1.DeviceLifecycleServiceClient

	conn *grpc.ClientConn
}

// NewClient binds all lifecycle calls to one Pod and its internal bearer token.
// The caller must close the client after the last RPC.
func NewClient(podIP, token string, callOpts ...CallOption) (*Client, error) {
	podIP = strings.TrimSpace(podIP)
	if podIP == "" {
		return nil, errors.New("device lifecycle pod IP is required")
	}

	opts := &options{
		timeout: defaultClientTimeout,
		// Explicit transport credentials supplied by the caller override this default.
		dialOpts: make([]grpc.DialOption, 0),
	}

	for _, opt := range callOpts {
		opt(opts)
	}

	target := net.JoinHostPort(podIP, strconv.Itoa(DefaultInternalLifecyclePort))

	conn, err := grpc.NewClient(target, append([]grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithChainUnaryInterceptor(interceptors.InvokeAuthorization(token)),
		grpc.WithChainUnaryInterceptor(interceptors.InvokeTimeout(opts.timeout)),
	}, opts.dialOpts...)...)
	if err != nil {
		return nil, fmt.Errorf("dial device lifecycle %s: %w", target, err)
	}

	return &Client{
		DeviceLifecycleServiceClient: devicev1alpha1.NewDeviceLifecycleServiceClient(conn),
		conn:                         conn,
	}, nil
}

// Close releases the Pod connection.
func (c *Client) Close() error {
	err := c.conn.Close()
	if err != nil {
		return fmt.Errorf("close device lifecycle connection: %w", err)
	}

	return nil
}
