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
	"errors"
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

const testFoldableModel = "iphone-duo"

type stubDriver struct {
	mu          sync.Mutex
	state       devicev1alpha1.GuestState
	foldable    bool
	posture     devicev1alpha1.FoldPosture
	hingeAngle  int32
	orientation devicev1alpha1.Orientation
	buttons     []devicev1alpha1.HardwareButton
	lastForce   bool
	failErr     error
}

func (s *stubDriver) State() (devicev1alpha1.GuestState, string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.state, ""
}

func (s *stubDriver) Start(_ context.Context) (devicev1alpha1.GuestState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.failErr != nil {
		return s.state, s.failErr
	}

	s.state = devicev1alpha1.GuestState_GUEST_STATE_RUNNING

	return s.state, nil
}

func (s *stubDriver) Stop(_ context.Context, opts ...StopOption) (devicev1alpha1.GuestState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.failErr != nil {
		return s.state, s.failErr
	}

	s.lastForce = applyStopOptions(opts).force
	s.state = devicev1alpha1.GuestState_GUEST_STATE_STOPPED

	return s.state, nil
}

func (s *stubDriver) Reboot(_ context.Context, opts ...StopOption) (devicev1alpha1.GuestState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.failErr != nil {
		return s.state, s.failErr
	}

	s.lastForce = applyStopOptions(opts).force
	s.state = devicev1alpha1.GuestState_GUEST_STATE_RUNNING

	return s.state, nil
}

func (s *stubDriver) Pause(_ context.Context) (devicev1alpha1.GuestState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.failErr != nil {
		return s.state, s.failErr
	}

	s.state = devicev1alpha1.GuestState_GUEST_STATE_PAUSED

	return s.state, nil
}

func (s *stubDriver) Resume(_ context.Context) (devicev1alpha1.GuestState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.failErr != nil {
		return s.state, s.failErr
	}

	s.state = devicev1alpha1.GuestState_GUEST_STATE_RUNNING

	return s.state, nil
}

func (s *stubDriver) HardwareInfo(_ context.Context) (*devicev1alpha1.GetHardwareInfoResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.failErr != nil {
		return nil, s.failErr
	}

	return &devicev1alpha1.GetHardwareInfoResponse{
		Model:             testFoldableModel,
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

	if s.failErr != nil {
		return s.failErr
	}

	s.buttons = append(s.buttons, button)

	return nil
}

func (s *stubDriver) SetFoldState(_ context.Context, posture devicev1alpha1.FoldPosture, angle *int32) (*devicev1alpha1.SetFoldStateResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.failErr != nil {
		return nil, s.failErr
	}

	if !s.foldable {
		return nil, ErrUnimplemented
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

	if s.failErr != nil {
		return nil, s.failErr
	}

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

func TestActivityTracker(t *testing.T) {
	t.Parallel()

	t.Run("ignores out-of-order timestamps", func(t *testing.T) {
		t.Parallel()

		tracker := NewActivityTracker()
		later := time.Now().Add(time.Minute)
		earlier := later.Add(-30 * time.Second)

		tracker.Touch(later)
		tracker.Touch(earlier)

		lastAct, _, _ := tracker.Snapshot()
		assert.Equal(t, later, lastAct)
	})

	t.Run("updates stream activity only when active stream count is positive", func(t *testing.T) {
		t.Parallel()

		tracker := NewActivityTracker()
		t1 := time.Now().Add(time.Minute)
		t2 := t1.Add(time.Minute)

		tracker.SetActiveStreams(2, t1)
		lastAct, lastStream, active := tracker.Snapshot()
		assert.Equal(t, t1, lastAct)
		assert.Equal(t, t1, lastStream)
		assert.Equal(t, int32(2), active)

		tracker.SetActiveStreams(0, t2)
		lastAct, lastStream, active = tracker.Snapshot()
		assert.Equal(t, t1, lastAct)
		assert.Equal(t, t1, lastStream)
		assert.Equal(t, int32(0), active)
	})

	t.Run("TouchStream advances stream and overall activity while ignoring stale timestamps", func(t *testing.T) {
		t.Parallel()

		tracker := NewActivityTracker()
		t1 := time.Now().Add(time.Minute)
		earlier := t1.Add(-10 * time.Second)
		t2 := t1.Add(time.Minute)

		tracker.TouchStream(t1)
		lastAct, lastStream, active := tracker.Snapshot()
		assert.Equal(t, t1, lastAct)
		assert.Equal(t, t1, lastStream)
		assert.Equal(t, int32(0), active)

		tracker.TouchStream(earlier)
		lastAct, lastStream, _ = tracker.Snapshot()
		assert.Equal(t, t1, lastAct)
		assert.Equal(t, t1, lastStream)

		tracker.TouchStream(t2)
		lastAct, lastStream, _ = tracker.Snapshot()
		assert.Equal(t, t2, lastAct)
		assert.Equal(t, t2, lastStream)
	})
}

func TestLifecycleServer(t *testing.T) {
	t.Parallel()

	t.Run("fails closed when driver is nil or bearer token is missing", func(t *testing.T) {
		t.Parallel()

		_, err := NewLifecycleServer(nil, WithBearerToken("tok"))
		require.Error(t, err)

		_, err = NewLifecycleServer(&stubDriver{})
		require.Error(t, err)

		_, err = NewLifecycleServer(&stubDriver{}, WithBearerToken("   "))
		require.Error(t, err)

		srv, err := NewLifecycleServer(&stubDriver{}, WithAllowUnauthenticated())
		require.NoError(t, err)
		require.NotNil(t, srv)
	})

	t.Run("enforces bearer scheme and drives lifecycle transitions", func(t *testing.T) {
		t.Parallel()

		drv := &stubDriver{state: devicev1alpha1.GuestState_GUEST_STATE_STOPPED}
		tracker := NewActivityTracker()

		srv, err := NewLifecycleServer(
			drv,
			WithBearerToken("internal-secret-token"),
			WithActivityTracker(tracker),
		)
		require.NoError(t, err)

		conn := startTestGRPCServer(t, srv)
		client := devicev1alpha1.NewDeviceLifecycleServiceClient(conn)

		// Missing token is rejected.
		_, err = client.GetStatus(context.Background(), &devicev1alpha1.GetStatusRequest{})
		require.Error(t, err)
		assert.Equal(t, codes.Unauthenticated, status.Code(err))

		// Raw token without "Bearer " prefix is rejected.
		rawCtx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "internal-secret-token")
		_, err = client.GetStatus(rawCtx, &devicev1alpha1.GetStatusRequest{})
		require.Error(t, err)
		assert.Equal(t, codes.Unauthenticated, status.Code(err))

		// Wrong token is rejected.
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

		rebootResp, err := client.Reboot(authCtx, &devicev1alpha1.RebootRequest{Force: true})
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_RUNNING, rebootResp.GetState())
		assert.True(t, drv.lastForce)

		stopResp, err := client.Stop(authCtx, &devicev1alpha1.StopRequest{Force: false})
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_STOPPED, stopResp.GetState())
		assert.False(t, drv.lastForce)
	})
}

func TestHardwareServer(t *testing.T) {
	t.Parallel()

	t.Run("fails closed when driver is nil or bearer token is missing", func(t *testing.T) {
		t.Parallel()

		_, err := NewHardwareServer(nil, WithBearerToken("tok"))
		require.Error(t, err)

		_, err = NewHardwareServer(&stubDriver{})
		require.Error(t, err)
	})

	t.Run("foldable device supports buttons, fold, and orientation", func(t *testing.T) {
		t.Parallel()

		drv := &stubDriver{
			foldable:    true,
			posture:     devicev1alpha1.FoldPosture_FOLD_POSTURE_UNFOLDED,
			hingeAngle:  180,
			orientation: devicev1alpha1.Orientation_ORIENTATION_PORTRAIT,
		}
		srv, err := NewHardwareServer(
			drv,
			WithBearerToken("device-token"),
			WithActivityTracker(NewActivityTracker()),
		)
		require.NoError(t, err)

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
		assert.Equal(t, []devicev1alpha1.HardwareButton{
			devicev1alpha1.HardwareButton_HARDWARE_BUTTON_SIDE,
		}, drv.buttons)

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

	t.Run("non-foldable device returns Unimplemented and does not touch activity tracker on error", func(t *testing.T) {
		t.Parallel()

		tracker := &ActivityTracker{
			lastActivity: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		}
		initialAct, _, _ := tracker.Snapshot()

		drv := &stubDriver{
			foldable: false,
		}
		srv, err := NewHardwareServer(
			drv,
			WithBearerToken("device-token"),
			WithActivityTracker(tracker),
		)
		require.NoError(t, err)

		conn := startTestGRPCServer(t, srv)
		client := devicev1alpha1.NewDeviceHardwareServiceClient(conn)
		authCtx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer device-token")

		_, err = client.SetFoldState(authCtx, &devicev1alpha1.SetFoldStateRequest{
			Posture: devicev1alpha1.FoldPosture_FOLD_POSTURE_FOLDED,
		})
		require.Error(t, err)
		assert.Equal(t, codes.Unimplemented, status.Code(err))

		afterAct, _, _ := tracker.Snapshot()
		assert.Equal(t, initialAct, afterAct)
	})

	t.Run("maps untyped driver errors to Internal rather than Unknown", func(t *testing.T) {
		t.Parallel()

		drv := &stubDriver{
			failErr: errors.New("simulator boom"),
		}
		srv, err := NewHardwareServer(drv, WithAllowUnauthenticated())
		require.NoError(t, err)

		conn := startTestGRPCServer(t, srv)
		client := devicev1alpha1.NewDeviceHardwareServiceClient(conn)

		_, err = client.PressButton(context.Background(), &devicev1alpha1.PressButtonRequest{
			Button: devicev1alpha1.HardwareButton_HARDWARE_BUTTON_HOME,
		})
		require.Error(t, err)
		assert.Equal(t, codes.Internal, status.Code(err))
	})
}
