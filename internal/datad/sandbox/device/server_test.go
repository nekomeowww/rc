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
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"k8s.io/utils/ptr"

	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
)

type stubDriver struct {
	mu          sync.Mutex
	state       devicev1alpha1.GuestState
	foldable    bool
	posture     devicev1alpha1.FoldPosture
	hingeAngle  int32
	orientation devicev1alpha1.Orientation
	buttons     []devicev1alpha1.HardwareButton
}

func (s *stubDriver) State() (devicev1alpha1.GuestState, string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.state, ""
}

func (s *stubDriver) Start(_ context.Context) (devicev1alpha1.GuestState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.state = devicev1alpha1.GuestState_GUEST_STATE_RUNNING

	return s.state, nil
}

func (s *stubDriver) Stop(_ context.Context, _ bool) (devicev1alpha1.GuestState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.state = devicev1alpha1.GuestState_GUEST_STATE_STOPPED

	return s.state, nil
}

func (s *stubDriver) Reboot(_ context.Context, _ bool) (devicev1alpha1.GuestState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.state = devicev1alpha1.GuestState_GUEST_STATE_RUNNING

	return s.state, nil
}

func (s *stubDriver) Pause(_ context.Context) (devicev1alpha1.GuestState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.state = devicev1alpha1.GuestState_GUEST_STATE_PAUSED

	return s.state, nil
}

func (s *stubDriver) Resume(_ context.Context) (devicev1alpha1.GuestState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.state = devicev1alpha1.GuestState_GUEST_STATE_RUNNING

	return s.state, nil
}

func (s *stubDriver) HardwareInfo(_ context.Context) (*devicev1alpha1.GetHardwareInfoResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return &devicev1alpha1.GetHardwareInfoResponse{
		Model:             "iphone-duo",
		Foldable:          s.foldable,
		HingeMinAngle:     0,
		HingeMaxAngle:     180,
		CurrentHingeAngle: s.hingeAngle,
		Posture:           s.posture,
		Orientation:       s.orientation,
	}, nil
}

func (s *stubDriver) PressButton(_ context.Context, button devicev1alpha1.HardwareButton, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.buttons = append(s.buttons, button)

	return nil
}

func (s *stubDriver) SetFoldState(_ context.Context, posture devicev1alpha1.FoldPosture, angle *int32) (*devicev1alpha1.SetFoldStateResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.foldable {
		return nil, status.Error(codes.Unimplemented, "device is not foldable")
	}

	if angle != nil {
		s.hingeAngle = *angle
	}

	s.posture = posture

	return &devicev1alpha1.SetFoldStateResponse{
		Posture:           s.posture,
		CurrentHingeAngle: s.hingeAngle,
	}, nil
}

func (s *stubDriver) SetOrientation(_ context.Context, orientation devicev1alpha1.Orientation) (*devicev1alpha1.SetOrientationResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.orientation = orientation

	return &devicev1alpha1.SetOrientationResponse{
		Orientation: s.orientation,
	}, nil
}

func startTestGRPCServer(t *testing.T, srv *grpc.Server) *grpc.ClientConn {
	t.Helper()

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	go func() {
		_ = srv.Serve(lis)
	}()

	t.Cleanup(func() {
		srv.GracefulStop()

		_ = lis.Close()
	})

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)

	t.Cleanup(func() {
		_ = conn.Close()
	})

	return conn
}

func TestLifecycleGRPCServerAuthAndTransitions(t *testing.T) {
	t.Parallel()

	drv := &stubDriver{state: devicev1alpha1.GuestState_GUEST_STATE_STOPPED}
	tracker := NewActivityTracker()
	srv := NewLifecycleGRPCServer("internal-secret-token", drv, tracker)
	conn := startTestGRPCServer(t, srv)

	client := devicev1alpha1.NewDeviceLifecycleServiceClient(conn)

	// Missing token MUST be rejected with Unauthenticated.
	_, err := client.GetStatus(context.Background(), &devicev1alpha1.GetStatusRequest{})
	require.Error(t, err)
	assert.Equal(t, codes.Unauthenticated, status.Code(err))

	// Wrong token MUST be rejected with Unauthenticated.
	badCtx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer wrong")
	_, err = client.GetStatus(badCtx, &devicev1alpha1.GetStatusRequest{})
	require.Error(t, err)
	assert.Equal(t, codes.Unauthenticated, status.Code(err))

	authCtx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer internal-secret-token")

	startResp, err := client.Start(authCtx, &devicev1alpha1.StartRequest{})
	require.NoError(t, err)
	assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_RUNNING, startResp.GetState())

	pauseResp, err := client.Pause(authCtx, &devicev1alpha1.PauseRequest{})
	require.NoError(t, err)
	assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_PAUSED, pauseResp.GetState())

	resumeResp, err := client.Resume(authCtx, &devicev1alpha1.ResumeRequest{})
	require.NoError(t, err)
	assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_RUNNING, resumeResp.GetState())

	rebootResp, err := client.Reboot(authCtx, &devicev1alpha1.RebootRequest{})
	require.NoError(t, err)
	assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_RUNNING, rebootResp.GetState())

	stopResp, err := client.Stop(authCtx, &devicev1alpha1.StopRequest{})
	require.NoError(t, err)
	assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_STOPPED, stopResp.GetState())
}

func TestHardwareGRPCServerControlsAndUnimplemented(t *testing.T) {
	t.Parallel()

	t.Run("foldable device supports buttons, fold, and orientation", func(t *testing.T) {
		t.Parallel()

		drv := &stubDriver{
			foldable:    true,
			posture:     devicev1alpha1.FoldPosture_FOLD_POSTURE_UNFOLDED,
			hingeAngle:  180,
			orientation: devicev1alpha1.Orientation_ORIENTATION_PORTRAIT,
		}
		srv := NewHardwareGRPCServer("device-token", drv, NewActivityTracker())
		conn := startTestGRPCServer(t, srv)

		client := devicev1alpha1.NewDeviceHardwareServiceClient(conn)
		authCtx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer device-token")

		info, err := client.GetHardwareInfo(authCtx, &devicev1alpha1.GetHardwareInfoRequest{})
		require.NoError(t, err)
		assert.True(t, info.GetFoldable())

		_, err = client.PressButton(authCtx, &devicev1alpha1.PressButtonRequest{
			Button: devicev1alpha1.HardwareButton_HARDWARE_BUTTON_SIDE,
		})
		require.NoError(t, err)
		assert.Equal(t, []devicev1alpha1.HardwareButton{devicev1alpha1.HardwareButton_HARDWARE_BUTTON_SIDE}, drv.buttons)

		foldResp, err := client.SetFoldState(authCtx, &devicev1alpha1.SetFoldStateRequest{
			Posture:    devicev1alpha1.FoldPosture_FOLD_POSTURE_FOLDED,
			HingeAngle: ptr.To[int32](0),
		})
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.FoldPosture_FOLD_POSTURE_FOLDED, foldResp.GetPosture())

		rotResp, err := client.SetOrientation(authCtx, &devicev1alpha1.SetOrientationRequest{
			Orientation: devicev1alpha1.Orientation_ORIENTATION_LANDSCAPE_LEFT,
		})
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.Orientation_ORIENTATION_LANDSCAPE_LEFT, rotResp.GetOrientation())
	})

	t.Run("non-foldable device returns Unimplemented for SetFoldState", func(t *testing.T) {
		t.Parallel()

		drv := &stubDriver{foldable: false}
		srv := NewHardwareGRPCServer("device-token", drv, NewActivityTracker())
		conn := startTestGRPCServer(t, srv)

		client := devicev1alpha1.NewDeviceHardwareServiceClient(conn)
		authCtx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer device-token")

		_, err := client.SetFoldState(authCtx, &devicev1alpha1.SetFoldStateRequest{
			Posture: devicev1alpha1.FoldPosture_FOLD_POSTURE_FOLDED,
		})
		require.Error(t, err)
		assert.Equal(t, codes.Unimplemented, status.Code(err))
	})
}
