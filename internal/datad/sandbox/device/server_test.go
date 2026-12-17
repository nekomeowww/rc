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

package device_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/datad/sandbox/device"
	"github.com/nekomeowww/rc/pkg/apierrors"
	"github.com/nekomeowww/rc/pkg/deviceproto"
)

type fakeBackend struct {
	mu              sync.Mutex
	installedPath   string
	installedBundle string
	installedLaunch bool
	lastButton      deviceproto.ButtonRequest
	lastFold        deviceproto.FoldRequest
}

func (f *fakeBackend) FetchInfo(_ context.Context) (*deviceproto.DeviceInfo, error) {
	return &deviceproto.DeviceInfo{
		Name:     "duo1",
		Platform: "AppleiOS",
		Driver:   "Emulatorx86Sim",
		Model:    "iphone-duo",
		State:    "running",
	}, nil
}

func (f *fakeBackend) InstallApp(_ context.Context, path, bundleID string, launch bool) (*deviceproto.InstallAppResponse, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	f.mu.Lock()
	f.installedPath = path
	f.installedBundle = bundleID
	f.installedLaunch = launch
	f.mu.Unlock()

	return &deviceproto.InstallAppResponse{
		BundleID: bundleID,
		Launched: launch,
		Output:   string(data),
	}, nil
}

func (f *fakeBackend) LaunchApp(_ context.Context, _ deviceproto.LaunchAppRequest) error { return nil }
func (f *fakeBackend) Tap(_ context.Context, _ deviceproto.TapRequest) error             { return nil }
func (f *fakeBackend) Swipe(_ context.Context, _ deviceproto.SwipeRequest) error         { return nil }
func (f *fakeBackend) TypeText(_ context.Context, _ deviceproto.TypeRequest) error       { return nil }
func (f *fakeBackend) PressButton(_ context.Context, req deviceproto.ButtonRequest) error {
	f.mu.Lock()
	f.lastButton = req
	f.mu.Unlock()

	return nil
}

func (f *fakeBackend) SetFold(_ context.Context, req deviceproto.FoldRequest) error {
	f.mu.Lock()
	f.lastFold = req
	f.mu.Unlock()

	return nil
}

func (f *fakeBackend) Rotate(_ context.Context, _ deviceproto.RotateRequest) error { return nil }
func (f *fakeBackend) CaptureScreenshot(_ context.Context) ([]byte, error) {
	return []byte("png-bytes"), nil
}

func (f *fakeBackend) CaptureSnapshot(_ context.Context) ([]byte, error) {
	return []byte(`{"root":[]}`), nil
}

func (f *fakeBackend) FetchLogs(_ context.Context, _ string) ([]byte, error) {
	return []byte("ok"), nil
}

func (f *fakeBackend) FetchStreamSession(_ context.Context) (*deviceproto.StreamSessionResponse, error) {
	return &deviceproto.StreamSessionResponse{
		Transport:  "Auto",
		ControlURL: "http://127.0.0.1:7380/?t=ctrl",
		Port:       7380,
	}, nil
}

func (f *fakeBackend) Pause(_ context.Context) error  { return nil }
func (f *fakeBackend) Resume(_ context.Context) error { return nil }

func TestServer(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	tracker := device.NewActivityTracker(func() time.Time { return now })
	backend := &fakeBackend{}

	srv := device.NewServer(
		backend,
		device.WithAccessToken("tok-123"),
		device.WithActivityTracker(tracker),
	)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	client := deviceproto.NewClient(ts.URL, deviceproto.WithToken("tok-123"))

	t.Run("rejects unauthorized requests", func(t *testing.T) {
		t.Parallel()

		asserts := assert.New(t)
		requires := require.New(t)

		unauth := deviceproto.NewClient(ts.URL)
		_, authErr := unauth.FetchInfo(t.Context())
		requires.Error(authErr)

		body, err := json.Marshal(apierrors.Unauthorized("invalid or missing bearer token"))
		requires.NoError(err)
		asserts.EqualError(authErr, fmt.Sprintf("GET %s failed (%d): %s", deviceproto.PathInfo, http.StatusUnauthorized, body))
	})

	t.Run("health endpoint stays public", func(t *testing.T) {
		t.Parallel()

		asserts := assert.New(t)
		requires := require.New(t)

		resp, err := http.Get(ts.URL + deviceproto.PathHealth)
		requires.NoError(err)

		defer func() { _ = resp.Body.Close() }()

		asserts.Equal(http.StatusOK, resp.StatusCode)
	})

	t.Run("uploads and installs an app and tracks activity", func(t *testing.T) {
		t.Parallel()

		asserts := assert.New(t)
		requires := require.New(t)

		res, err := client.UploadAndInstallApp(t.Context(), deviceproto.UploadInstallRequest{
			Filename: "Lobot.ipa",
			Body:     strings.NewReader("payload"),
			BundleID: "com.lobehub.lobot",
			Launch:   true,
		})
		requires.NoError(err)
		requires.NotNil(res)
		asserts.Equal("com.lobehub.lobot", res.BundleID)
		asserts.True(res.Launched)
		asserts.Equal("payload", res.Output)
	})

	t.Run("handles button and fold controls", func(t *testing.T) {
		t.Parallel()

		asserts := assert.New(t)
		requires := require.New(t)

		requires.NoError(client.SendButton(t.Context(), deviceproto.ButtonRequest{
			Button:     "volup",
			DurationMS: 500,
		}))
		backend.mu.Lock()
		gotBtn := backend.lastButton
		backend.mu.Unlock()
		asserts.Equal("volup", gotBtn.Button)
		asserts.Equal(int32(500), gotBtn.DurationMS)

		angle := int32(90)
		requires.NoError(client.SendFold(t.Context(), deviceproto.FoldRequest{Angle: &angle}))
		backend.mu.Lock()
		gotFold := backend.lastFold
		backend.mu.Unlock()
		requires.NotNil(gotFold.Angle)
		asserts.Equal(int32(90), *gotFold.Angle)
	})

	t.Run("tracks active stream sessions for idle keepalive", func(t *testing.T) {
		t.Parallel()

		asserts := assert.New(t)
		requires := require.New(t)

		release := tracker.BeginStream()
		act, err := client.FetchActivity(t.Context())
		requires.NoError(err)
		requires.NotNil(act)
		asserts.Equal(int32(1), act.ActiveStreams)

		release()

		act, err = client.FetchActivity(t.Context())
		requires.NoError(err)
		requires.NotNil(act)
		asserts.Equal(int32(0), act.ActiveStreams)
	})
}

// ROOT CAUSE:
//
// An empty configured token bypassed authentication entirely. API requests must
// fail closed until a token is configured, while health checks stay public.
// Reference: https://github.com/nekomeowww/rc/pull/491
func TestServerTokenAuth(t *testing.T) {
	t.Parallel()

	const expectedToken = "expected-token"

	for _, tc := range []struct {
		name          string
		token         string
		authorization string
		status        int
	}{
		{
			name:   "rejects missing credentials without a configured token",
			status: http.StatusUnauthorized,
		},
		{
			name:          "rejects wrong credentials without a configured token",
			authorization: "Bearer wrong-token",
			status:        http.StatusUnauthorized,
		},
		{
			name:          "rejects matching credentials without a configured token",
			authorization: "Bearer " + expectedToken,
			status:        http.StatusUnauthorized,
		},
		{
			name:   "rejects missing credentials with a configured token",
			token:  expectedToken,
			status: http.StatusUnauthorized,
		},
		{
			name:          "rejects wrong credentials with a configured token",
			token:         expectedToken,
			authorization: "Bearer wrong-token",
			status:        http.StatusUnauthorized,
		},
		{
			name:          "accepts matching credentials with a configured token",
			token:         expectedToken,
			authorization: "Bearer " + expectedToken,
			status:        http.StatusOK,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			asserts := assert.New(t)

			srv := device.NewServer(&fakeBackend{}, device.WithAccessToken(tc.token))
			req := httptest.NewRequest(http.MethodGet, deviceproto.PathInfo, nil)
			req.Header.Set("Authorization", tc.authorization)

			{
				rec := httptest.NewRecorder()
				srv.Handler().ServeHTTP(rec, req)
				asserts.Equal(tc.status, rec.Code, "authenticate API requests")
			}

			{
				rec := httptest.NewRecorder()
				srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, deviceproto.PathHealth, nil))
				asserts.Equal(http.StatusOK, rec.Code, "keep health checks public")
			}
		})
	}
}
