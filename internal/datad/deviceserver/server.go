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

package deviceserver

import (
	"context"
	"crypto/subtle"
	"errors"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
)

// ActivityTracker records endpoint and display stream activity timestamps so
// DeviceLifecycleService.GetStatus can report idleness to rc-manager.
type ActivityTracker struct {
	mu                 sync.RWMutex
	lastActivity       time.Time
	lastStreamActivity time.Time
	activeStreams      int32
}

// NewActivityTracker creates an ActivityTracker initialized at the current time.
func NewActivityTracker() *ActivityTracker {
	return &ActivityTracker{
		lastActivity: time.Now(),
	}
}

// Touch records non-stream activity, ignoring out-of-order timestamps earlier than
// the current last activity.
func (t *ActivityTracker) Touch(now time.Time) {
	t.mu.Lock()
	if now.After(t.lastActivity) {
		t.lastActivity = now
	}
	t.mu.Unlock()
}

// TouchStream records display stream activity, advancing both
// LastStreamActivityTime and LastActivityTime when now is newer than the
// currently recorded timestamps.
func (t *ActivityTracker) TouchStream(now time.Time) {
	t.mu.Lock()
	if now.After(t.lastStreamActivity) {
		t.lastStreamActivity = now
	}

	if now.After(t.lastActivity) {
		t.lastActivity = now
	}
	t.mu.Unlock()
}

// SetActiveStreams updates the connected display stream viewer count.
func (t *ActivityTracker) SetActiveStreams(count int32, now time.Time) {
	if count < 0 {
		count = 0
	}

	t.mu.Lock()
	t.activeStreams = count
	if count > 0 {
		if now.After(t.lastStreamActivity) {
			t.lastStreamActivity = now
		}

		if now.After(t.lastActivity) {
			t.lastActivity = now
		}
	}
	t.mu.Unlock()
}

// Snapshot returns the current activity timestamps and active stream count.
func (t *ActivityTracker) Snapshot() (time.Time, time.Time, int32) {
	t.mu.RLock()
	defer t.mu.RUnlock()

	return t.lastActivity, t.lastStreamActivity, t.activeStreams
}

type serverOptions struct {
	bearerToken          string
	allowUnauthenticated bool
	tracker              *ActivityTracker
	grpcOpts             []grpc.ServerOption
}

// ServerOption configures NewLifecycleServer or NewHardwareServer.
type ServerOption func(*serverOptions)

// WithBearerToken configures the expected bearer token for incoming RPCs.
func WithBearerToken(token string) ServerOption {
	return func(o *serverOptions) {
		o.bearerToken = strings.TrimSpace(token)
	}
}

// WithAllowUnauthenticated explicitly disables bearer token enforcement when no
// bearer token is configured. Without this option, server construction fails closed.
func WithAllowUnauthenticated() ServerOption {
	return func(o *serverOptions) {
		o.allowUnauthenticated = true
	}
}

// WithActivityTracker attaches a shared ActivityTracker to the server.
func WithActivityTracker(tracker *ActivityTracker) ServerOption {
	return func(o *serverOptions) {
		o.tracker = tracker
	}
}

// WithGRPCServerOptions appends additional grpc.ServerOption values.
func WithGRPCServerOptions(opts ...grpc.ServerOption) ServerOption {
	return func(o *serverOptions) {
		o.grpcOpts = append(o.grpcOpts, opts...)
	}
}

func buildGRPCServer(driver Driver, opts []ServerOption) (*grpc.Server, *ActivityTracker, error) {
	if driver == nil {
		return nil, nil, errors.New("device driver is required")
	}

	var cfg serverOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	if cfg.bearerToken == "" && !cfg.allowUnauthenticated {
		return nil, nil, errors.New("bearer token is required unless unauthenticated mode is explicitly enabled")
	}

	tracker := cfg.tracker
	if tracker == nil {
		tracker = NewActivityTracker()
	}

	grpcOpts := make([]grpc.ServerOption, 0, 2+len(cfg.grpcOpts))
	grpcOpts = append(grpcOpts,
		grpc.ChainUnaryInterceptor(bearerUnaryAuthInterceptor(cfg.bearerToken)),
		grpc.ChainStreamInterceptor(bearerStreamAuthInterceptor(cfg.bearerToken)),
	)
	grpcOpts = append(grpcOpts, cfg.grpcOpts...)

	return grpc.NewServer(grpcOpts...), tracker, nil
}

// LifecycleServer implements the strictly internal DeviceLifecycleService gRPC server.
type LifecycleServer struct {
	devicev1alpha1.UnimplementedDeviceLifecycleServiceServer

	driver  Driver
	tracker *ActivityTracker
}

// NewLifecycleServer creates an authenticated gRPC server exposing ONLY
// DeviceLifecycleService for controller-to-Pod coordination.
func NewLifecycleServer(driver Driver, opts ...ServerOption) (*grpc.Server, error) {
	srv, tracker, err := buildGRPCServer(driver, opts)
	if err != nil {
		return nil, err
	}

	devicev1alpha1.RegisterDeviceLifecycleServiceServer(srv, &LifecycleServer{
		driver:  driver,
		tracker: tracker,
	})

	return srv, nil
}

func (s *LifecycleServer) GetStatus(_ context.Context, _ *devicev1alpha1.GetStatusRequest) (*devicev1alpha1.GetStatusResponse, error) {
	state, msg := s.driver.State()
	lastAct, lastStream, activeStreams := s.tracker.Snapshot()

	resp := &devicev1alpha1.GetStatusResponse{
		State:         state,
		Message:       msg,
		ActiveStreams: activeStreams,
	}
	if !lastAct.IsZero() {
		resp.LastActivityTime = timestamppb.New(lastAct)
	}

	if !lastStream.IsZero() {
		resp.LastStreamActivityTime = timestamppb.New(lastStream)
	}

	return resp, nil
}

func (s *LifecycleServer) Start(ctx context.Context, _ *devicev1alpha1.StartRequest) (*devicev1alpha1.StartResponse, error) {
	state, err := s.driver.Start(ctx)
	if err != nil {
		return nil, toGRPCError(err)
	}

	s.tracker.Touch(time.Now())

	return &devicev1alpha1.StartResponse{
		State: state,
	}, nil
}

func (s *LifecycleServer) Stop(ctx context.Context, req *devicev1alpha1.StopRequest) (*devicev1alpha1.StopResponse, error) {
	var opts []StopOption
	if req.GetForce() {
		opts = append(opts, WithForce())
	}

	state, err := s.driver.Stop(ctx, opts...)
	if err != nil {
		return nil, toGRPCError(err)
	}

	return &devicev1alpha1.StopResponse{
		State: state,
	}, nil
}

func (s *LifecycleServer) Reboot(ctx context.Context, req *devicev1alpha1.RebootRequest) (*devicev1alpha1.RebootResponse, error) {
	var opts []StopOption
	if req.GetForce() {
		opts = append(opts, WithForce())
	}

	state, err := s.driver.Reboot(ctx, opts...)
	if err != nil {
		return nil, toGRPCError(err)
	}

	s.tracker.Touch(time.Now())

	return &devicev1alpha1.RebootResponse{
		State: state,
	}, nil
}

func (s *LifecycleServer) Pause(ctx context.Context, _ *devicev1alpha1.PauseRequest) (*devicev1alpha1.PauseResponse, error) {
	state, err := s.driver.Pause(ctx)
	if err != nil {
		return nil, toGRPCError(err)
	}

	return &devicev1alpha1.PauseResponse{
		State: state,
	}, nil
}

func (s *LifecycleServer) Resume(ctx context.Context, _ *devicev1alpha1.ResumeRequest) (*devicev1alpha1.ResumeResponse, error) {
	state, err := s.driver.Resume(ctx)
	if err != nil {
		return nil, toGRPCError(err)
	}

	s.tracker.Touch(time.Now())

	return &devicev1alpha1.ResumeResponse{
		State: state,
	}, nil
}

// HardwareServer implements DeviceHardwareService for physical chassis/bezel controls.
type HardwareServer struct {
	devicev1alpha1.UnimplementedDeviceHardwareServiceServer

	driver  Driver
	tracker *ActivityTracker
}

// NewHardwareServer creates an authenticated gRPC server exposing
// DeviceHardwareService (physical buttons, fold posture, orientation).
func NewHardwareServer(driver Driver, opts ...ServerOption) (*grpc.Server, error) {
	srv, tracker, err := buildGRPCServer(driver, opts)
	if err != nil {
		return nil, err
	}

	devicev1alpha1.RegisterDeviceHardwareServiceServer(srv, &HardwareServer{
		driver:  driver,
		tracker: tracker,
	})

	return srv, nil
}

func (s *HardwareServer) GetHardwareInfo(ctx context.Context, _ *devicev1alpha1.GetHardwareInfoRequest) (*devicev1alpha1.GetHardwareInfoResponse, error) {
	resp, err := s.driver.HardwareInfo(ctx)
	if err != nil {
		return nil, toGRPCError(err)
	}

	s.tracker.Touch(time.Now())

	return resp, nil
}

func (s *HardwareServer) PressButton(ctx context.Context, req *devicev1alpha1.PressButtonRequest) (*devicev1alpha1.PressButtonResponse, error) {
	var hold time.Duration
	if req.GetHoldDuration() != nil {
		hold = req.GetHoldDuration().AsDuration()
	}

	err := s.driver.PressButton(ctx, req.GetButton(), hold)
	if err != nil {
		return nil, toGRPCError(err)
	}

	s.tracker.Touch(time.Now())

	return &devicev1alpha1.PressButtonResponse{}, nil
}

func (s *HardwareServer) SetFoldState(ctx context.Context, req *devicev1alpha1.SetFoldStateRequest) (*devicev1alpha1.SetFoldStateResponse, error) {
	resp, err := s.driver.SetFoldState(ctx, req.GetPosture(), req.HingeAngle)
	if err != nil {
		return nil, toGRPCError(err)
	}

	s.tracker.Touch(time.Now())

	return resp, nil
}

func (s *HardwareServer) SetOrientation(ctx context.Context, req *devicev1alpha1.SetOrientationRequest) (*devicev1alpha1.SetOrientationResponse, error) {
	resp, err := s.driver.SetOrientation(ctx, req.GetOrientation())
	if err != nil {
		return nil, toGRPCError(err)
	}

	s.tracker.Touch(time.Now())

	return resp, nil
}

func toGRPCError(err error) error {
	if err == nil {
		return nil
	}

	if _, ok := status.FromError(err); ok {
		return err
	}

	switch {
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, err.Error()) //nolint:wrapcheck // gRPC status error must not be wrapped
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, err.Error()) //nolint:wrapcheck // gRPC status error must not be wrapped
	case errors.Is(err, ErrInvalidArgument):
		return status.Error(codes.InvalidArgument, err.Error()) //nolint:wrapcheck // gRPC status error must not be wrapped
	case errors.Is(err, ErrFailedPrecondition), errors.Is(err, ErrGuestNotRunning):
		return status.Error(codes.FailedPrecondition, err.Error()) //nolint:wrapcheck // gRPC status error must not be wrapped
	case errors.Is(err, ErrUnimplemented):
		return status.Error(codes.Unimplemented, err.Error()) //nolint:wrapcheck // gRPC status error must not be wrapped
	default:
		return status.Error(codes.Internal, err.Error()) //nolint:wrapcheck // gRPC status error must not be wrapped
	}
}

func validateBearerAuth(ctx context.Context, expected string) error {
	if expected == "" {
		return nil
	}

	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return status.Error(codes.Unauthenticated, "missing authorization metadata") //nolint:wrapcheck // gRPC status error must not be wrapped
	}

	values := md.Get("authorization")
	if len(values) == 0 {
		return status.Error(codes.Unauthenticated, "missing authorization header") //nolint:wrapcheck // gRPC status error must not be wrapped
	}

	rawToken, hasPrefix := strings.CutPrefix(values[0], "Bearer ")
	if !hasPrefix {
		return status.Error(codes.Unauthenticated, "authorization header must use Bearer scheme") //nolint:wrapcheck // gRPC status error must not be wrapped
	}

	provided := strings.TrimSpace(rawToken)
	if subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) != 1 {
		return status.Error(codes.Unauthenticated, "invalid bearer token") //nolint:wrapcheck // gRPC status error must not be wrapped
	}

	return nil
}

func bearerUnaryAuthInterceptor(expectedToken string) grpc.UnaryServerInterceptor {
	expected := strings.TrimSpace(expectedToken)

	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		err := validateBearerAuth(ctx, expected)
		if err != nil {
			return nil, err
		}

		return handler(ctx, req)
	}
}

func bearerStreamAuthInterceptor(expectedToken string) grpc.StreamServerInterceptor {
	expected := strings.TrimSpace(expectedToken)

	return func(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		err := validateBearerAuth(ss.Context(), expected)
		if err != nil {
			return err
		}

		return handler(srv, ss)
	}
}
