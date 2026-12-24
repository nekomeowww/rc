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

package command

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/portforward"
)

type fakePortForwarder struct {
	forwardFunc func() error
	ports       []portforward.ForwardedPort
	portsErr    error
}

func (f *fakePortForwarder) ForwardPorts() error {
	return f.forwardFunc()
}

func (f *fakePortForwarder) GetPorts() ([]portforward.ForwardedPort, error) {
	return f.ports, f.portsErr
}

func TestPodPortForwardURL(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		host     string
		expected string
	}{
		{
			name:     "standard host",
			host:     "https://apiserver.example.com:6443",
			expected: "https://apiserver.example.com:6443/api/v1/namespaces/dev/pods/device-0/portforward",
		},
		{
			name:     "preserves cluster proxy base path",
			host:     "https://rancher.example.com/k8s/clusters/c-abc123",
			expected: "https://rancher.example.com/k8s/clusters/c-abc123/api/v1/namespaces/dev/pods/device-0/portforward",
		},
		{
			name:     "preserves base path with trailing slash",
			host:     "https://proxy.example.com/clusters/main/",
			expected: "https://proxy.example.com/clusters/main/api/v1/namespaces/dev/pods/device-0/portforward",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			clientset, err := kubernetes.NewForConfig(&rest.Config{Host: tc.host})
			require.NoError(t, err)

			u, err := podPortForwardURL(clientset, "dev", "device-0")
			require.NoError(t, err)
			assert.Equal(t, tc.expected, u.String())
		})
	}

	t.Run("rejects nil clientset", func(t *testing.T) {
		t.Parallel()

		_, err := podPortForwardURL(nil, "dev", "device-0")
		require.Error(t, err)
	})

	t.Run("rejects clientset without RESTClient", func(t *testing.T) {
		t.Parallel()

		_, err := podPortForwardURL(fake.NewClientset(), "dev", "device-0")
		require.Error(t, err)
	})
}

func TestForwardPodPortWith(t *testing.T) {
	t.Parallel()

	t.Run("closes stopCh when context is cancelled", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(context.Background())

		err := forwardPodPortWith(ctx, func(stopCh, _ chan struct{}) (podPortForwarder, error) {
			return &fakePortForwarder{
				forwardFunc: func() error {
					cancel()
					<-stopCh

					return nil
				},
			}, nil
		})
		require.NoError(t, err)
	})

	t.Run("propagates ForwardPorts error", func(t *testing.T) {
		t.Parallel()

		expectedErr := errors.New("spdy dial failed")
		err := forwardPodPortWith(context.Background(), func(_, _ chan struct{}) (podPortForwarder, error) {
			return &fakePortForwarder{
				forwardFunc: func() error {
					return expectedErr
				},
			}, nil
		})
		require.ErrorIs(t, err, expectedErr)
	})
}

func TestStartEphemeralPortForwardWith(t *testing.T) {
	t.Parallel()

	t.Run("returns local port and stops cleanly", func(t *testing.T) {
		t.Parallel()

		stopped := false

		localPort, stop, err := startEphemeralPortForwardWith(context.Background(), func(stopCh, readyCh chan struct{}) (podPortForwarder, error) {
			return &fakePortForwarder{
				forwardFunc: func() error {
					close(readyCh)
					<-stopCh

					stopped = true

					return nil
				},
				ports: []portforward.ForwardedPort{
					{
						Local:  41234,
						Remote: 44775,
					},
				},
			}, nil
		}, 5*time.Second, defaultPortForwardStopTimeout)

		require.NoError(t, err)
		assert.Equal(t, uint16(41234), localPort)

		stop()
		stop() // idempotent
		assert.True(t, stopped)
	})

	t.Run("returns descriptive error when GetPorts returns empty slice with nil error", func(t *testing.T) {
		t.Parallel()

		_, _, err := startEphemeralPortForwardWith(context.Background(), func(stopCh, readyCh chan struct{}) (podPortForwarder, error) {
			return &fakePortForwarder{
				forwardFunc: func() error {
					close(readyCh)
					<-stopCh

					return nil
				},
				ports: nil,
			}, nil
		}, 5*time.Second, defaultPortForwardStopTimeout)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "no forwarded ports returned")
		assert.NotContains(t, err.Error(), "%!w(<nil>)")
	})

	t.Run("propagates GetPorts error", func(t *testing.T) {
		t.Parallel()

		expectedErr := errors.New("ports unavailable")

		_, _, err := startEphemeralPortForwardWith(context.Background(), func(stopCh, readyCh chan struct{}) (podPortForwarder, error) {
			return &fakePortForwarder{
				forwardFunc: func() error {
					close(readyCh)
					<-stopCh

					return nil
				},
				portsErr: expectedErr,
			}, nil
		}, 5*time.Second, defaultPortForwardStopTimeout)

		require.ErrorIs(t, err, expectedErr)
	})

	// ROOT CAUSE:
	//
	// Cancelling ctx closes stopCh, so the forwarder returns before the
	// readiness select runs. The select then picked errCh or readyCtx.Done at
	// random and sometimes reported "port-forwarder exited before becoming
	// ready" instead of the cancellation (about 2 in 300 runs).
	//
	// The errCh branch now checks readyCtx.Err first.
	t.Run("aborts immediately on context cancellation without waiting for readyTimeout", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		start := time.Now()
		_, _, err := startEphemeralPortForwardWith(ctx, func(stopCh, _ chan struct{}) (podPortForwarder, error) {
			return &fakePortForwarder{
				forwardFunc: func() error {
					<-stopCh

					return nil
				},
			}, nil
		}, 15*time.Second, defaultPortForwardStopTimeout)

		require.Error(t, err)
		require.ErrorIs(t, err, context.Canceled)
		assert.Less(t, time.Since(start), 2*time.Second)
	})

	// ROOT CAUSE:
	//
	// startEphemeralPortForwardWith's stop helper waited unconditionally on <-doneCh.
	// If ForwardPorts stalled in a hung SPDY dial or ignored stopCh, readiness timeout
	// or context cancellation blocked CLI return indefinitely.
	//
	// Bounding the wait in stop ensures startEphemeralPortForwardWith returns promptly
	// even when ForwardPorts does not exit after stopCh is closed.
	t.Run("returns within bounded time when ForwardPorts stalls past timeout", func(t *testing.T) {
		t.Parallel()

		release := make(chan struct{})
		defer close(release)

		start := time.Now()
		_, _, err := startEphemeralPortForwardWith(context.Background(), func(_, _ chan struct{}) (podPortForwarder, error) {
			return &fakePortForwarder{
				forwardFunc: func() error {
					<-release

					return nil
				},
			}, nil
		}, 50*time.Millisecond, 50*time.Millisecond)

		require.Error(t, err)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Less(t, time.Since(start), time.Second)
	})

	t.Run("propagates ForwardPorts failure before readiness", func(t *testing.T) {
		t.Parallel()

		expectedErr := errors.New("connection refused")

		_, _, err := startEphemeralPortForwardWith(context.Background(), func(_, _ chan struct{}) (podPortForwarder, error) {
			return &fakePortForwarder{
				forwardFunc: func() error {
					return expectedErr
				},
			}, nil
		}, 5*time.Second, defaultPortForwardStopTimeout)

		require.ErrorIs(t, err, expectedErr)
	})

	t.Run("rejects out of range remote ports", func(t *testing.T) {
		t.Parallel()

		for _, port := range []int32{0, -1, 65536} {
			_, _, err := StartEphemeralPortForward(context.Background(), nil, "default", "pod-0", port)
			require.Error(t, err)
		}
	})
}
