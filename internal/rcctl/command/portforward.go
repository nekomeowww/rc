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
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/transport/spdy"

	"github.com/nekomeowww/rc/internal/rcctl/cluster"
)

const (
	// DefaultPortForwardReadyTimeout bounds how long StartEphemeralPortForward waits
	// for the SPDY tunnel to become ready when the caller context has no shorter deadline.
	DefaultPortForwardReadyTimeout = 15 * time.Second

	// defaultPortForwardStopTimeout bounds how long StartEphemeralPortForward's stop
	// cleanup waits for ForwardPorts to exit after closing stopCh.
	defaultPortForwardStopTimeout = time.Second
)

type podPortForwarder interface {
	ForwardPorts() error
	GetPorts() ([]portforward.ForwardedPort, error)
}

type podPortForwarderFactory func(stopCh, readyCh chan struct{}) (podPortForwarder, error)

// ForwardPodPort runs a foreground SPDY port-forward to namespace/podName using
// portSpec (for example "7380:7380") until ctx is cancelled or the tunnel fails.
func ForwardPodPort(
	ctx context.Context,
	clusterClient *cluster.Client,
	namespace string,
	podName string,
	portSpec string,
	out io.Writer,
	errOut io.Writer,
) error {
	factory, err := newPodPortForwarderFactory(clusterClient, namespace, podName, portSpec, out, errOut)
	if err != nil {
		return err
	}

	return forwardPodPortWith(ctx, factory)
}

// StartEphemeralPortForward opens a background SPDY port-forward from an
// ephemeral local port (0:remotePort) to namespace/podName and waits until the
// tunnel is ready or ctx is cancelled. Callers must invoke the returned stop
// function when finished.
func StartEphemeralPortForward(
	ctx context.Context,
	clusterClient *cluster.Client,
	namespace string,
	podName string,
	remotePort int32,
) (uint16, func(), error) {
	if remotePort < 1 || remotePort > 65535 {
		return 0, nil, fmt.Errorf("invalid remote port %d (expected 1-65535)", remotePort)
	}

	portSpec := fmt.Sprintf("0:%d", remotePort)

	factory, err := newPodPortForwarderFactory(clusterClient, namespace, podName, portSpec, io.Discard, io.Discard)
	if err != nil {
		return 0, nil, err
	}

	localPort, stop, err := startEphemeralPortForwardWith(ctx, factory, DefaultPortForwardReadyTimeout, defaultPortForwardStopTimeout)
	if err != nil {
		return 0, nil, fmt.Errorf("port-forward to Pod %q:%d: %w", podName, remotePort, err)
	}

	return localPort, stop, nil
}

func newPodPortForwarderFactory(
	clusterClient *cluster.Client,
	namespace string,
	podName string,
	portSpec string,
	out io.Writer,
	errOut io.Writer,
) (podPortForwarderFactory, error) {
	if clusterClient == nil || clusterClient.Config == nil {
		return nil, errors.New("cluster client configuration is required")
	}

	serverURL, err := podPortForwardURL(clusterClient.Kubernetes, namespace, podName)
	if err != nil {
		return nil, err
	}

	transport, upgrader, err := spdy.RoundTripperFor(clusterClient.Config)
	if err != nil {
		return nil, fmt.Errorf("create SPDY transport: %w", err)
	}

	dialer := spdy.NewDialer(
		upgrader,
		&http.Client{
			Transport: transport,
			Timeout:   DefaultPortForwardReadyTimeout,
		},
		http.MethodPost,
		serverURL,
	)

	return func(stopCh, readyCh chan struct{}) (podPortForwarder, error) {
		forwarder, err := portforward.New(dialer, []string{portSpec}, stopCh, readyCh, out, errOut)
		if err != nil {
			return nil, fmt.Errorf("create port-forwarder: %w", err)
		}

		return forwarder, nil
	}, nil
}

func podPortForwardURL(clientset kubernetes.Interface, namespace, podName string) (*url.URL, error) {
	if clientset == nil {
		return nil, errors.New("kubernetes clientset is required")
	}

	restClient := clientset.CoreV1().RESTClient()
	if restClient == nil {
		return nil, errors.New("kubernetes REST client is unavailable")
	}

	if concrete, ok := restClient.(*rest.RESTClient); ok && concrete == nil {
		return nil, errors.New("kubernetes REST client is unavailable")
	}

	return restClient.Post().
		Resource("pods").
		Namespace(namespace).
		Name(podName).
		SubResource("portforward").
		URL(), nil
}

func forwardPodPortWith(ctx context.Context, newForwarder podPortForwarderFactory) error {
	stopCh := make(chan struct{})
	readyCh := make(chan struct{})

	forwarder, err := newForwarder(stopCh, readyCh)
	if err != nil {
		return err
	}

	var stopOnce sync.Once

	closeStop := func() {
		stopOnce.Do(func() {
			close(stopCh)
		})
	}

	doneCh := make(chan struct{})
	defer close(doneCh)

	go func() {
		select {
		case <-ctx.Done():
			closeStop()
		case <-doneCh:
		}
	}()

	return forwarder.ForwardPorts()
}

func startEphemeralPortForwardWith(
	ctx context.Context,
	newForwarder podPortForwarderFactory,
	readyTimeout time.Duration,
	stopTimeout time.Duration,
) (uint16, func(), error) {
	stopCh := make(chan struct{})
	readyCh := make(chan struct{})

	forwarder, err := newForwarder(stopCh, readyCh)
	if err != nil {
		return 0, nil, err
	}

	var stopOnce sync.Once

	closeStop := func() {
		stopOnce.Do(func() {
			close(stopCh)
		})
	}

	doneCh := make(chan struct{})
	errCh := make(chan error, 1)

	go func() {
		defer close(doneCh)

		errCh <- forwarder.ForwardPorts()
	}()

	go func() {
		select {
		case <-ctx.Done():
			closeStop()
		case <-doneCh:
		}
	}()

	if stopTimeout <= 0 {
		stopTimeout = defaultPortForwardStopTimeout
	}

	stop := func() {
		closeStop()

		timer := time.NewTimer(stopTimeout)
		defer timer.Stop()

		select {
		case <-doneCh:
		case <-timer.C:
		}
	}

	readyCtx := ctx

	var cancelReady context.CancelFunc
	if readyTimeout > 0 {
		readyCtx, cancelReady = context.WithTimeout(ctx, readyTimeout)
		defer cancelReady()
	}

	select {
	case <-readyCh:
		ports, err := forwarder.GetPorts()
		if err != nil {
			stop()

			return 0, nil, fmt.Errorf("resolve forwarded local port: %w", err)
		}

		if len(ports) == 0 {
			stop()

			return 0, nil, errors.New("resolve forwarded local port: no forwarded ports returned")
		}

		return ports[0].Local, stop, nil
	case err := <-errCh:
		closeStop()

		// Cancelling ctx closes stopCh, so the forwarder can exit before this
		// select sees readyCtx.Done. Report the cancellation, not the exit.
		ctxErr := readyCtx.Err()
		if ctxErr != nil {
			return 0, nil, fmt.Errorf("wait for port-forward readiness: %w", ctxErr)
		}

		if err == nil {
			return 0, nil, errors.New("port-forwarder exited before becoming ready")
		}

		return 0, nil, err
	case <-readyCtx.Done():
		stop()

		return 0, nil, fmt.Errorf("wait for port-forward readiness: %w", readyCtx.Err())
	}
}
