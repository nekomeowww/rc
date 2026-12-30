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
// Package csiserver serves the CSI Identity and Node services of the
// hot-mount bus driver (hotmount.DriverName). kubelet calls them through the
// socket node-driver-registrar registers. The services only publish and
// unpublish the two bus volumes of a Workspace Pod; the hot-mount reconciler
// attaches Worktree mounts below a published bus.
package csiserver

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"github.com/go-logr/logr"
	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/rcnode/hostmount"
	"github.com/nekomeowww/rc/internal/rcnode/nodestate"
	"github.com/nekomeowww/rc/internal/version"
	"google.golang.org/grpc"
	"google.golang.org/grpc/status"
)

// Config configures the CSI services.
type Config struct {
	// NodeName is the node ID NodeGetInfo reports.
	NodeName string
	// StateDir holds the bus directories.
	StateDir string
	Mounts   hostmount.Mounter
	Volumes  *nodestate.VolumeStore
	// BusLock is shared with the hot-mount reconciler.
	BusLock *nodestate.BusLock
	Log     logr.Logger
}

// New returns a gRPC server with the Identity and Node services registered
// and every call logged.
func New(cfg Config) *grpc.Server {
	server := grpc.NewServer(grpc.UnaryInterceptor(logCalls(cfg.Log)))
	csi.RegisterIdentityServer(server, identityServer{})
	csi.RegisterNodeServer(server, &nodeServer{
		nodeName: cfg.NodeName,
		busesDir: nodestate.BusesDir(cfg.StateDir),
		mounts:   cfg.Mounts,
		volumes:  cfg.Volumes,
		busLock:  cfg.BusLock,
	})

	return server
}

// Listen listens on a unix:// endpoint, replacing a socket a previous run
// left behind.
func Listen(endpoint string) (net.Listener, error) {
	socket, ok := strings.CutPrefix(endpoint, "unix://")
	if !ok || !filepath.IsAbs(socket) {
		return nil, errors.New("CSI endpoint " + endpoint + " is not a unix:// address with an absolute path")
	}

	err := os.MkdirAll(filepath.Dir(socket), 0o750)
	if err != nil {
		return nil, fmt.Errorf("create CSI socket directory: %w", err)
	}

	err = os.Remove(socket)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("remove stale CSI socket: %w", err)
	}

	var config net.ListenConfig

	listener, err := config.Listen(context.Background(), "unix", socket)
	if err != nil {
		return nil, fmt.Errorf("listen on CSI socket: %w", err)
	}

	return listener, nil
}

// volumeRequest is a CSI request that names a volume and its target path.
type volumeRequest interface {
	GetVolumeId() string
	GetTargetPath() string
}

// logCalls logs every CSI call kubelet makes: failures as errors, publishes
// and unpublishes at the default level, and the frequent probes and
// capability queries at V(4). It logs the method, volume ID, target path,
// and result, never the request, so the secrets field of a publish request
// cannot reach the log.
//
// Reference: https://github.com/kubernetes-csi/csi-driver-host-path/blob/bfacf5a315e76cbfe428bb2f1a2be8f3c97095f9/pkg/hostpath/server.go#L92-L115
func logCalls(log logr.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		resp, err := handler(ctx, req)

		values := []any{"method", info.FullMethod, "code", status.Code(err).String(), "duration", time.Since(start)}
		if v, ok := req.(volumeRequest); ok {
			values = append(values, "volumeID", v.GetVolumeId(), "targetPath", v.GetTargetPath())
		}

		switch {
		case err != nil:
			log.Error(err, "CSI call failed", values...)
		case strings.HasSuffix(info.FullMethod, "PublishVolume"):
			log.Info("Served CSI call", values...)
		default:
			log.V(4).Info("Served CSI call", values...)
		}

		return resp, err
	}
}

// identityServer is the CSI Identity service of the bus driver.
type identityServer struct {
	csi.UnimplementedIdentityServer
}

func (identityServer) GetPluginInfo(context.Context, *csi.GetPluginInfoRequest) (*csi.GetPluginInfoResponse, error) {
	vendorVersion := version.Version
	if vendorVersion == "" {
		vendorVersion = "dev"
	}

	return &csi.GetPluginInfoResponse{
		Name:          hotmount.DriverName,
		VendorVersion: vendorVersion,
	}, nil
}

// GetPluginCapabilities reports no capabilities: the driver has no
// Controller service and no topology.
func (identityServer) GetPluginCapabilities(context.Context, *csi.GetPluginCapabilitiesRequest) (*csi.GetPluginCapabilitiesResponse, error) {
	return &csi.GetPluginCapabilitiesResponse{}, nil
}

func (identityServer) Probe(context.Context, *csi.ProbeRequest) (*csi.ProbeResponse, error) {
	return &csi.ProbeResponse{}, nil
}
