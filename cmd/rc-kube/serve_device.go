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

package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	sandboxdevice "github.com/nekomeowww/rc/internal/datad/sandbox/device"
	"github.com/nekomeowww/rc/pkg/deviceproto"
)

func newServeDeviceCommand() *cobra.Command {
	var (
		listenAddr string
		streamPort int32
		tokenFile  string
	)

	cmd := &cobra.Command{
		Use:   "serve-device",
		Short: "Serve the in-Pod rc device control HTTP API",
		RunE: func(cmd *cobra.Command, _ []string) error {
			err := sandboxdevice.PrepareAssetLinks(os.Getenv("RC_DEVICE_ASSET_LINKS"))
			if err != nil {
				return fmt.Errorf("prepare device asset links: %w", err)
			}

			var token string

			if strings.TrimSpace(tokenFile) != "" {
				raw, err := os.ReadFile(strings.TrimSpace(tokenFile))
				if err != nil {
					return fmt.Errorf("read device access token %s: %w", tokenFile, err)
				}

				token = strings.TrimSpace(string(raw))
			}

			backend := sandboxdevice.NewX86SimBackend(sandboxdevice.X86SimConfig{
				DeviceName:      os.Getenv("RC_DEVICE_NAME"),
				Platform:        os.Getenv("RC_DEVICE_PLATFORM"),
				Driver:          os.Getenv("RC_DEVICE_DRIVER"),
				Model:           os.Getenv("RC_DEVICE_MODEL"),
				OSVersion:       os.Getenv("RC_DEVICE_OS_VERSION"),
				OSBuild:         os.Getenv("RC_DEVICE_OS_BUILD"),
				StreamPort:      streamPort,
				StreamTransport: os.Getenv("RC_DEVICE_STREAM_TRANSPORT"),
			})

			srv := sandboxdevice.NewServer(
				backend,
				sandboxdevice.WithAccessToken(token),
			)

			httpServer := &http.Server{
				Addr:              listenAddr,
				Handler:           srv.Handler(),
				ReadHeaderTimeout: 30 * time.Second,
			}

			errCh := make(chan error, 1)

			go func() {
				err := httpServer.ListenAndServe()
				if err != nil && !errors.Is(err, http.ErrServerClosed) {
					errCh <- err
				}

				close(errCh)
			}()

			select {
			case err := <-errCh:
				return err
			case <-cmd.Context().Done():
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()

				return httpServer.Shutdown(shutdownCtx)
			}
		},
	}

	cmd.Flags().StringVar(&listenAddr, "listen", fmt.Sprintf("0.0.0.0:%d", deviceproto.DefaultControlPort), "HTTP listen address for device control API")
	cmd.Flags().Int32Var(&streamPort, "stream-port", deviceproto.DefaultStreamPort, "In-Pod port for display streaming server")
	cmd.Flags().StringVar(&tokenFile, "token-file", "", "File containing bearer token for device control API")

	return cmd
}
