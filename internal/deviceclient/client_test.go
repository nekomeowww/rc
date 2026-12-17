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
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
)

type recordingLifecycleService struct {
	devicev1alpha1.UnimplementedDeviceLifecycleServiceServer

	mu            sync.Mutex
	expectedToken string
	lastAuth      string
	lastStopForce bool
	calls         []string
	delay         time.Duration
}

func (s *recordingLifecycleService) GetStatus(ctx context.Context, _ *devicev1alpha1.GetStatusRequest) (*devicev1alpha1.GetStatusResponse, error) {
	err := s.record(ctx, "GetStatus")
	if err != nil {
		return nil, err
	}

	return &devicev1alpha1.GetStatusResponse{
		State: devicev1alpha1.GuestState_GUEST_STATE_RUNNING,
	}, nil
}

func (s *recordingLifecycleService) Start(ctx context.Context, _ *devicev1alpha1.StartRequest) (*devicev1alpha1.StartResponse, error) {
	err := s.record(ctx, "Start")
	if err != nil {
		return nil, err
	}

	return &devicev1alpha1.StartResponse{
		State: devicev1alpha1.GuestState_GUEST_STATE_RUNNING,
	}, nil
}

func (s *recordingLifecycleService) Pause(ctx context.Context, _ *devicev1alpha1.PauseRequest) (*devicev1alpha1.PauseResponse, error) {
	err := s.record(ctx, "Pause")
	if err != nil {
		return nil, err
	}

	return &devicev1alpha1.PauseResponse{
		State: devicev1alpha1.GuestState_GUEST_STATE_PAUSED,
	}, nil
}

func (s *recordingLifecycleService) Resume(ctx context.Context, _ *devicev1alpha1.ResumeRequest) (*devicev1alpha1.ResumeResponse, error) {
	err := s.record(ctx, "Resume")
	if err != nil {
		return nil, err
	}

	return &devicev1alpha1.ResumeResponse{
		State: devicev1alpha1.GuestState_GUEST_STATE_RUNNING,
	}, nil
}

func (s *recordingLifecycleService) Stop(ctx context.Context, req *devicev1alpha1.StopRequest) (*devicev1alpha1.StopResponse, error) {
	err := s.record(ctx, "Stop")
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	s.lastStopForce = req.GetForce()
	s.mu.Unlock()

	return &devicev1alpha1.StopResponse{
		State: devicev1alpha1.GuestState_GUEST_STATE_STOPPED,
	}, nil
}

func (s *recordingLifecycleService) record(ctx context.Context, method string) error {
	s.mu.Lock()
	delay := s.delay
	expected := s.expectedToken
	s.calls = append(s.calls, method)

	var gotAuth string
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if vals := md.Get("authorization"); len(vals) > 0 {
			gotAuth = vals[0]
			s.lastAuth = gotAuth
		}
	}
	s.mu.Unlock()

	if expected != "" && gotAuth != "Bearer "+expected {
		return status.Error(codes.Unauthenticated, "invalid bearer token")
	}

	if delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()

		select {
		case <-timer.C:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	return nil
}

func startRecordingLifecycleServer(t *testing.T, svc *recordingLifecycleService, token string) (func(context.Context, string) (net.Conn, error), *[]string, *sync.Mutex) {
	t.Helper()

	svc.expectedToken = token

	srv := grpc.NewServer()
	devicev1alpha1.RegisterDeviceLifecycleServiceServer(srv, svc)

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	go func() {
		_ = srv.Serve(lis)
	}()

	t.Cleanup(func() {
		srv.GracefulStop()

		_ = lis.Close()
	})

	var (
		mu      sync.Mutex
		targets []string
	)

	dialer := func(ctx context.Context, addr string) (net.Conn, error) {
		mu.Lock()

		targets = append(targets, addr)
		mu.Unlock()

		return (&net.Dialer{}).DialContext(ctx, "tcp", lis.Addr().String())
	}

	return dialer, &targets, &mu
}

func TestLifecycleClient(t *testing.T) {
	t.Parallel()

	t.Run("rejects empty pod IP before dialing", func(t *testing.T) {
		t.Parallel()

		dialCalled := false
		client := NewLifecycleClient(
			WithDialOptions(grpc.WithContextDialer(func(_ context.Context, _ string) (net.Conn, error) {
				dialCalled = true

				return nil, assert.AnError
			})),
		)

		_, err := client.GetStatus(context.Background(), "", "secret")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "pod IP")
		assert.False(t, dialCalled)

		require.Error(t, client.Start(context.Background(), "   ", "secret"))
		require.Error(t, client.Pause(context.Background(), "", "secret"))
		require.Error(t, client.Resume(context.Background(), "", "secret"))
		require.Error(t, client.Stop(context.Background(), "", "secret"))
	})

	t.Run("dials default internal port with bearer token across all five RPCs", func(t *testing.T) {
		t.Parallel()

		svc := &recordingLifecycleService{}
		dialer, targets, targetsMu := startRecordingLifecycleServer(t, svc, "internal-token")

		client := NewLifecycleClient(
			WithDialOptions(grpc.WithContextDialer(dialer)),
		)

		resp, err := client.GetStatus(context.Background(), "10.0.0.12", "internal-token")
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_RUNNING, resp.GetState())

		require.NoError(t, client.Start(context.Background(), "10.0.0.12", "internal-token"))
		require.NoError(t, client.Pause(context.Background(), "10.0.0.12", "internal-token"))
		require.NoError(t, client.Resume(context.Background(), "10.0.0.12", "internal-token"))
		require.NoError(t, client.Stop(context.Background(), "10.0.0.12", "internal-token"))

		svc.mu.Lock()
		assert.False(t, svc.lastStopForce)
		assert.Equal(t, "Bearer internal-token", svc.lastAuth)
		svc.mu.Unlock()

		require.NoError(t, client.Stop(context.Background(), "10.0.0.12", "internal-token", WithForce()))

		svc.mu.Lock()
		assert.True(t, svc.lastStopForce)
		assert.Equal(t, []string{
			"GetStatus",
			"Start",
			"Pause",
			"Resume",
			"Stop",
			"Stop",
		}, svc.calls)
		svc.mu.Unlock()

		targetsMu.Lock()
		require.NotEmpty(t, *targets)

		for _, target := range *targets {
			assert.Equal(t, "10.0.0.12:44774", target)
		}
		targetsMu.Unlock()
	})

	t.Run("rejects wrong bearer token with Unauthenticated", func(t *testing.T) {
		t.Parallel()

		svc := &recordingLifecycleService{}
		dialer, _, _ := startRecordingLifecycleServer(t, svc, "expected-token")

		client := NewLifecycleClient(
			WithDialOptions(grpc.WithContextDialer(dialer)),
		)

		_, err := client.GetStatus(context.Background(), "10.0.0.12", "wrong-token")
		require.Error(t, err)
		assert.Equal(t, codes.Unauthenticated, status.Code(err))
	})

	t.Run("applies configured client timeout when context has no deadline", func(t *testing.T) {
		t.Parallel()

		svc := &recordingLifecycleService{
			delay: 250 * time.Millisecond,
		}
		dialer, _, _ := startRecordingLifecycleServer(t, svc, "tok")

		client := NewLifecycleClient(
			WithClientTimeout(40*time.Millisecond),
			WithDialOptions(grpc.WithContextDialer(dialer)),
		)

		_, err := client.GetStatus(context.Background(), "10.0.0.12", "tok")
		require.Error(t, err)
		assert.Equal(t, codes.DeadlineExceeded, status.Code(err))
	})
}
