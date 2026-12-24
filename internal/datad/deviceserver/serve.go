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
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"google.golang.org/grpc"

	"github.com/nekomeowww/rc/pkg/x86sim"
)

// shutdownTimeout bounds each step of Shutdown.
const shutdownTimeout = 5 * time.Second

// BuildServerOptions returns the options of one device gRPC server: the
// activity tracker, and the bearer token or, when token is empty and
// allowUnauthenticated is set, unauthenticated access.
func BuildServerOptions(token string, allowUnauthenticated bool, tracker *ActivityTracker) []ServerOption {
	opts := []ServerOption{
		WithActivityTracker(tracker),
	}
	if token != "" {
		opts = append(opts, WithBearerToken(token))
	} else if allowUnauthenticated {
		opts = append(opts, WithAllowUnauthenticated())
	}

	return opts
}

// ReadTokenFile reads a bearer token file. A missing path or file yields an
// empty token only when allowUnauthenticated is set.
func ReadTokenFile(path string, allowUnauthenticated bool) (string, error) {
	trimmedPath := strings.TrimSpace(path)
	if trimmedPath == "" {
		if allowUnauthenticated {
			return "", nil
		}

		return "", errors.New("token file path is required unless --allow-unauthenticated is set")
	}

	data, err := os.ReadFile(trimmedPath) //nolint:gosec // operator-configured token path
	if err != nil {
		if os.IsNotExist(err) && allowUnauthenticated {
			return "", nil
		}

		return "", fmt.Errorf("read %s: %w", trimmedPath, err)
	}

	token := strings.TrimSpace(string(data))
	if token == "" && !allowUnauthenticated {
		return "", errors.New("token file " + trimmedPath + " is empty")
	}

	return token, nil
}

// RunAutoStart boots the guest and, when pauseWhenReady is set, pauses it once
// its home screen is ready. It reports failures to errOut.
func RunAutoStart(ctx context.Context, drv *X86SimDriver, pauseWhenReady bool, errOut io.Writer) {
	_, startErr := drv.Start(ctx)
	if startErr != nil {
		_, _ = fmt.Fprintf(errOut, "rc-kube serve-device: auto-start failed: %v\n", startErr)

		return
	}

	if !pauseWhenReady {
		return
	}

	waitErr := drv.WaitReady(ctx, x86sim.DefaultWaitHomeTimeout)
	if waitErr != nil {
		_, _ = fmt.Fprintf(errOut, "rc-kube serve-device: wait home before pause failed: %v\n", waitErr)

		return
	}

	_, pauseErr := drv.PauseIfUnclaimed(ctx)
	if pauseErr != nil {
		_, _ = fmt.Fprintf(errOut, "rc-kube serve-device: pause-when-ready failed: %v\n", pauseErr)
	}
}

// ParseAssetLinks parses repeated <source>=<target> asset link flags.
func ParseAssetLinks(rawLinks []string) ([]x86sim.AssetLink, error) {
	links := make([]x86sim.AssetLink, 0, len(rawLinks))
	for _, raw := range rawLinks {
		link, err := x86sim.ParseAssetLink(raw)
		if err != nil {
			return nil, err
		}

		links = append(links, link)
	}

	return links, nil
}

// Shutdown stops the gRPC servers, then the guest, each within the device
// shutdown timeout.
func Shutdown(drv *X86SimDriver, lifecycleSrv, hardwareSrv *grpc.Server) {
	// Stop gRPC servers first so no concurrent Start/hardware RPCs can race with guest teardown.
	stopGRPCServer(hardwareSrv)
	stopGRPCServer(lifecycleSrv)

	stopCtx, stopCancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer stopCancel()

	_, _ = drv.Stop(stopCtx)
}

func stopGRPCServer(srv *grpc.Server) {
	if srv == nil {
		return
	}

	done := make(chan struct{})
	go func() {
		srv.GracefulStop()
		close(done)
	}()

	timer := time.NewTimer(shutdownTimeout)
	defer timer.Stop()

	select {
	case <-done:
	case <-timer.C:
		srv.Stop()
		<-done
	}
}
