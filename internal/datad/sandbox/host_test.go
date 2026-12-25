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

package sandbox_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/datad/sandbox"
	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
)

func TestServeHTTPListener(t *testing.T) {
	t.Parallel()

	t.Run("rejects missing SPIFFE credentials when secure", func(t *testing.T) {
		t.Parallel()

		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)

		defer func() { _ = ln.Close() }()

		err = sandbox.ServeHTTPListener(t.Context(), ln, http.NotFoundHandler(), sandbox.TLSConfig{}, nil)
		require.Error(t, err)
	})

	t.Run("serves insecure HTTP and waits for onShutdown on cancel", func(t *testing.T) {
		t.Parallel()

		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)

		var shutdownCalled atomic.Bool

		ctx, cancel := context.WithCancel(t.Context())
		errCh := make(chan error, 1)

		go func() {
			handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("ok"))
			})
			errCh <- sandbox.ServeHTTPListener(ctx, ln, handler, sandbox.TLSConfig{Insecure: true}, func() {
				time.Sleep(25 * time.Millisecond)
				shutdownCalled.Store(true)
			})
		}()

		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+ln.Addr().String()+"/ping", nil)
		require.NoError(t, err)

		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		assert.Equal(t, http.StatusOK, resp.StatusCode)

		cancel()
		require.NoError(t, <-errCh)
		assert.True(t, shutdownCalled.Load(), "ServeHTTPListener must wait for onShutdown before returning")
	})

	t.Run("serves SPIFFE mTLS", func(t *testing.T) {
		t.Parallel()

		td := spiffeid.RequireTrustDomainFromString("test.rc.internal")
		ca := providerspiffe.NewTestCA(t, td)
		gwID := spiffeid.RequireFromString("spiffe://test.rc.internal/ns/rc-system/sa/data-plane-gateway")
		wsID, err := providerspiffe.WorkspaceID(td, "default", "host-test")
		require.NoError(t, err)

		gwSrc := ca.CreateX509Source(t, gwID)
		wsSrc := ca.CreateX509Source(t, wsID)

		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)

		ctx, cancel := context.WithCancel(t.Context())
		errCh := make(chan error, 1)

		go func() {
			handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			})
			errCh <- sandbox.NewHost(nil, sandbox.WithShutdownTimeout(2*time.Second)).ServeHTTPListener(
				ctx,
				ln,
				handler,
				sandbox.TLSConfig{
					SPIFFESource:          wsSrc,
					AllowedClientSPIFFEID: gwID,
				},
				nil,
			)
		}()

		t.Cleanup(func() {
			cancel()
			require.NoError(t, <-errCh)
		})

		client := &http.Client{
			Transport: &http.Transport{
				TLSClientConfig:   providerspiffe.MTLSClientConfig(gwSrc, wsID, nil),
				ForceAttemptHTTP2: true,
			},
		}

		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+ln.Addr().String()+"/health", nil)
		require.NoError(t, err)

		resp, err := client.Do(req)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		assert.Equal(t, http.StatusNoContent, resp.StatusCode)
	})
}

func TestActivityMiddleware(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	supervisor := rcsupervisor.New(
		filepath.Join(tmp, "state"),
		2*time.Second,
		rcsupervisor.WithRoots(filepath.Join(tmp, "home"), filepath.Join(tmp, "workspace"), filepath.Join(tmp, "run")),
	)
	t.Cleanup(supervisor.Shutdown)

	initial := supervisor.LastActivity()

	e := echo.New()
	e.Use(sandbox.ActivityMiddleware(supervisor, "X-Protocol-Version", "1.0.0", "/health"))
	e.GET("/health", func(c *echo.Context) error {
		return c.NoContent(http.StatusOK)
	})
	e.GET("/work", func(c *echo.Context) error {
		return c.NoContent(http.StatusOK)
	})

	time.Sleep(5 * time.Millisecond)

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/health", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "1.0.0", rec.Header().Get("X-Protocol-Version"))
	assert.Equal(t, initial, supervisor.LastActivity(), "GET skipPath should not touch supervisor activity")

	time.Sleep(5 * time.Millisecond)

	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/work", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "1.0.0", rec.Header().Get("X-Protocol-Version"))
	assert.True(t, supervisor.LastActivity().After(initial), "non-skipped request should touch supervisor activity")

	t.Run("InFlightRequestKeepsActivityAdvancing", func(t *testing.T) {
		t.Parallel()

		streamTmp := t.TempDir()
		streamSupervisor := rcsupervisor.New(
			filepath.Join(streamTmp, "state"),
			2*time.Second,
			rcsupervisor.WithRoots(filepath.Join(streamTmp, "home"), filepath.Join(streamTmp, "workspace"), filepath.Join(streamTmp, "run")),
		)
		t.Cleanup(streamSupervisor.Shutdown)

		streamEcho := echo.New()
		streamEcho.Use(sandbox.ActivityMiddleware(streamSupervisor, "X-Protocol-Version", "1.0.0", "/health"))

		started := make(chan struct{})
		release := make(chan struct{})
		done := make(chan struct{})

		streamEcho.GET("/stream", func(c *echo.Context) error {
			close(started)
			<-release

			return c.NoContent(http.StatusOK)
		})

		go func() {
			defer close(done)

			streamRec := httptest.NewRecorder()
			streamEcho.ServeHTTP(streamRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/stream", nil))
			assert.Equal(t, http.StatusOK, streamRec.Code)
		}()

		<-started

		first := streamSupervisor.LastActivity()

		time.Sleep(10 * time.Millisecond)

		second := streamSupervisor.LastActivity()
		assert.True(t, second.After(first), "in-flight request should keep advancing supervisor activity")

		close(release)
		<-done

		settled := streamSupervisor.LastActivity()

		time.Sleep(10 * time.Millisecond)

		assert.Equal(t, settled, streamSupervisor.LastActivity(), "activity should stop advancing after request ends")
	})
}

func TestRuntimeEnv(t *testing.T) {
	t.Parallel()

	t.Run("falls back to supervisor roots then user home dir", func(t *testing.T) {
		t.Parallel()

		tmp := t.TempDir()
		supHome := filepath.Join(tmp, "sup-home")
		supWS := filepath.Join(tmp, "sup-ws")
		supervisor := rcsupervisor.New(
			filepath.Join(tmp, "state"),
			2*time.Second,
			rcsupervisor.WithRoots(supHome, supWS, filepath.Join(tmp, "run")),
		)
		t.Cleanup(supervisor.Shutdown)

		fromSup := sandbox.NewRuntimeEnv(supervisor, "", "")
		assert.Equal(t, supHome, fromSup.HomeDir)
		assert.Equal(t, supWS, fromSup.WorkspaceDir)

		explicit := sandbox.NewRuntimeEnv(supervisor, "/custom/home", "/custom/ws")
		assert.Equal(t, "/custom/home", explicit.HomeDir)
		assert.Equal(t, "/custom/ws", explicit.WorkspaceDir)

		noSup := sandbox.NewRuntimeEnv(nil, "", "")
		expectedHome, _ := os.UserHomeDir()
		assert.Equal(t, expectedHome, noSup.HomeDir)
		assert.Equal(t, expectedHome, noSup.WorkspaceDir)
	})

	t.Run("resolves paths consistently", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		homeDir := filepath.Join(root, "home", "agent")
		wsDir := filepath.Join(root, "workspace", "repo")
		absPath := filepath.Join(root, "etc", "hosts")

		env := sandbox.RuntimeEnv{
			HomeDir:      homeDir,
			WorkspaceDir: wsDir,
		}

		assert.Equal(t, homeDir, env.ResolvePath(""))
		assert.Equal(t, homeDir, env.ResolvePath("   "))
		assert.Equal(t, homeDir, env.ResolvePath("~"))
		assert.Equal(t, filepath.Join(homeDir, "notes", "a.txt"), env.ResolvePath("~/notes/a.txt"))
		assert.Equal(t, filepath.Join(wsDir, "src", "main.go"), env.ResolvePath("src/main.go"))
		assert.Equal(t, absPath, env.ResolvePath(absPath))

		homeOnly := sandbox.RuntimeEnv{HomeDir: homeDir}
		assert.Equal(t, filepath.Join(homeDir, "rel.txt"), homeOnly.ResolvePath("rel.txt"))
	})

	t.Run("selects default shell for platform", func(t *testing.T) {
		t.Parallel()

		var env sandbox.RuntimeEnv

		shell := env.DefaultShell()
		execShell, execArgs := env.ExecShellCommand("echo hi")

		if runtime.GOOS == "windows" {
			assert.Equal(t, "cmd.exe", shell)
			assert.Equal(t, "cmd.exe", execShell)
			assert.Equal(t, []string{"/C", "echo hi"}, execArgs)
		} else {
			assert.Equal(t, "/bin/sh", shell)
			assert.Equal(t, "/bin/sh", execShell)
			assert.Equal(t, []string{"-c", "echo hi"}, execArgs)
		}
	})
}
