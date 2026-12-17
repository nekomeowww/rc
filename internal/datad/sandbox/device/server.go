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

package device

import (
	"context"
	"crypto/subtle"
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

// Touch records non-stream activity.
func (t *ActivityTracker) Touch(now time.Time) {
	t.mu.Lock()
	t.lastActivity = now
	t.mu.Unlock()
}

// SetActiveStreams updates the connected display stream viewer count.
func (t *ActivityTracker) SetActiveStreams(count int32, now time.Time) {
	t.mu.Lock()
	t.activeStreams = count
	if count > 0 {
		t.lastStreamActivity = now
		t.lastActivity = now
	}
	t.mu.Unlock()
}

// Snapshot returns the current activity timestamps and active stream count.
func (t *ActivityTracker) Snapshot() (time.Time, time.Time, int32) {
	t.mu.RLock()
	defer t.mu.RUnlock()

	return t.lastActivity, t.lastStreamActivity, t.activeStreams
}

// LifecycleServer implements the strictly internal DeviceLifecycleService gRPC server.
type LifecycleServer struct {
	devicev1alpha1.UnimplementedDeviceLifecycleServiceServer

	driver  Driver
	tracker *ActivityTracker
}

// NewLifecycleGRPCServer creates an authenticated gRPC server exposing ONLY
// DeviceLifecycleService for controller-to-Pod coordination.
func NewLifecycleGRPCServer(internalToken string, driver Driver, tracker *ActivityTracker) *grpc.Server {
	if tracker == nil {
		tracker = NewActivityTracker()
	}

	srv := grpc.NewServer(grpc.UnaryInterceptor(bearerAuthInterceptor(internalToken)))
	devicev1alpha1.RegisterDeviceLifecycleServiceServer(srv, &LifecycleServer{
		driver:  driver,
		tracker: tracker,
	})

	return srv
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
		return nil, err
	}

	s.tracker.Touch(time.Now())

	return &devicev1alpha1.StartResponse{
		State: state,
	}, nil
}

func (s *LifecycleServer) Stop(ctx context.Context, req *devicev1alpha1.StopRequest) (*devicev1alpha1.StopResponse, error) {
	state, err := s.driver.Stop(ctx, req.GetForce())
	if err != nil {
		return nil, err
	}

	return &devicev1alpha1.StopResponse{
		State: state,
	}, nil
}

func (s *LifecycleServer) Reboot(ctx context.Context, req *devicev1alpha1.RebootRequest) (*devicev1alpha1.RebootResponse, error) {
	state, err := s.driver.Reboot(ctx, req.GetForce())
	if err != nil {
		return nil, err
	}

	s.tracker.Touch(time.Now())

	return &devicev1alpha1.RebootResponse{
		State: state,
	}, nil
}

func (s *LifecycleServer) Pause(ctx context.Context, _ *devicev1alpha1.PauseRequest) (*devicev1alpha1.PauseResponse, error) {
	state, err := s.driver.Pause(ctx)
	if err != nil {
		return nil, err
	}

	return &devicev1alpha1.PauseResponse{
		State: state,
	}, nil
}

func (s *LifecycleServer) Resume(ctx context.Context, _ *devicev1alpha1.ResumeRequest) (*devicev1alpha1.ResumeResponse, error) {
	state, err := s.driver.Resume(ctx)
	if err != nil {
		return nil, err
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

// NewHardwareGRPCServer creates an authenticated gRPC server exposing
// DeviceHardwareService (physical buttons, fold posture, orientation).
func NewHardwareGRPCServer(deviceToken string, driver Driver, tracker *ActivityTracker) *grpc.Server {
	if tracker == nil {
		tracker = NewActivityTracker()
	}

	srv := grpc.NewServer(grpc.UnaryInterceptor(bearerAuthInterceptor(deviceToken)))
	devicev1alpha1.RegisterDeviceHardwareServiceServer(srv, &HardwareServer{
		driver:  driver,
		tracker: tracker,
	})

	return srv
}

func (s *HardwareServer) GetHardwareInfo(ctx context.Context, _ *devicev1alpha1.GetHardwareInfoRequest) (*devicev1alpha1.GetHardwareInfoResponse, error) {
	s.tracker.Touch(time.Now())

	return s.driver.HardwareInfo(ctx)
}

func (s *HardwareServer) PressButton(ctx context.Context, req *devicev1alpha1.PressButtonRequest) (*devicev1alpha1.PressButtonResponse, error) {
	s.tracker.Touch(time.Now())

	var hold time.Duration
	if req.GetHoldDuration() != nil {
		hold = req.GetHoldDuration().AsDuration()
	}

	err := s.driver.PressButton(ctx, req.GetButton(), hold)
	if err != nil {
		return nil, err
	}

	return &devicev1alpha1.PressButtonResponse{}, nil
}

func (s *HardwareServer) SetFoldState(ctx context.Context, req *devicev1alpha1.SetFoldStateRequest) (*devicev1alpha1.SetFoldStateResponse, error) {
	s.tracker.Touch(time.Now())

	return s.driver.SetFoldState(ctx, req.GetPosture(), req.HingeAngle)
}

func (s *HardwareServer) SetOrientation(ctx context.Context, req *devicev1alpha1.SetOrientationRequest) (*devicev1alpha1.SetOrientationResponse, error) {
	s.tracker.Touch(time.Now())

	return s.driver.SetOrientation(ctx, req.GetOrientation())
}

func bearerAuthInterceptor(expectedToken string) grpc.UnaryServerInterceptor {
	expected := strings.TrimSpace(expectedToken)

	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if expected == "" {
			return handler(ctx, req)
		}

		md, ok := metadata.FromIncomingContext(ctx)
		if !ok {
			return nil, status.Error(codes.Unauthenticated, "missing authorization metadata")
		}

		values := md.Get("authorization")
		if len(values) == 0 {
			return nil, status.Error(codes.Unauthenticated, "missing authorization header")
		}

		provided := strings.TrimSpace(strings.TrimPrefix(values[0], "Bearer "))
		if subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) != 1 {
			return nil, status.Error(codes.Unauthenticated, "invalid bearer token")
		}

		return handler(ctx, req)
	}
}
