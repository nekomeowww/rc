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

package deviceproto_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/pkg/deviceproto"
)

func TestClient(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Second)

	mux := http.NewServeMux()
	mux.HandleFunc(deviceproto.PathInfo, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer secret-tok", r.Header.Get("Authorization"))

		_ = json.NewEncoder(w).Encode(deviceproto.DeviceInfo{
			Name:     "duo1",
			Platform: "AppleiOS",
			Driver:   "Emulatorx86Sim",
			Model:    "iphone-duo",
			State:    "running",
			Foldable: true,
		})
	})
	mux.HandleFunc(deviceproto.PathActivity, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(deviceproto.ActivityResponse{
			LastActivity:       &now,
			LastStreamActivity: &now,
			ActiveStreams:      1,
		})
	})
	mux.HandleFunc(deviceproto.PathInstallApp, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			assert.Equal(t, "App.tar.gz", r.URL.Query().Get("filename"))
			assert.Equal(t, "true", r.URL.Query().Get("launch"))

			_ = json.NewEncoder(w).Encode(deviceproto.InstallAppResponse{
				BundleID: "com.example.app",
				Launched: true,
			})

			return
		}

		w.WriteHeader(http.StatusMethodNotAllowed)
	})
	mux.HandleFunc(deviceproto.PathButton, func(w http.ResponseWriter, r *http.Request) {
		var req deviceproto.ButtonRequest
		if assert.NoError(t, json.NewDecoder(r.Body).Decode(&req)) {
			assert.Equal(t, "side", req.Button)
			assert.Equal(t, int32(1200), req.DurationMS)
		}

		w.WriteHeader(http.StatusNoContent)
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	client := deviceproto.NewClient(srv.URL, deviceproto.WithToken("secret-tok"))

	t.Run("fetches device info with bearer auth", func(t *testing.T) {
		t.Parallel()
		info, err := client.FetchInfo(t.Context())
		require.NoError(t, err)
		assert.Equal(t, "duo1", info.Name)
		assert.True(t, info.Foldable)
	})

	t.Run("fetches activity timestamps", func(t *testing.T) {
		t.Parallel()
		act, err := client.FetchActivity(t.Context())
		require.NoError(t, err)
		require.NotNil(t, act.LastActivity)
		assert.Equal(t, now, *act.LastActivity)
		assert.Equal(t, int32(1), act.ActiveStreams)
	})

	t.Run("uploads and installs an app archive", func(t *testing.T) {
		t.Parallel()
		resp, err := client.UploadAndInstallApp(t.Context(), deviceproto.UploadInstallRequest{
			Filename: "App.tar.gz",
			Body:     strings.NewReader("fake-archive"),
			BundleID: "com.example.app",
			Launch:   true,
		})
		require.NoError(t, err)
		assert.Equal(t, "com.example.app", resp.BundleID)
		assert.True(t, resp.Launched)
	})

	t.Run("sends a hardware button press", func(t *testing.T) {
		t.Parallel()
		err := client.SendButton(t.Context(), deviceproto.ButtonRequest{
			Button:     "side",
			DurationMS: 1200,
		})
		require.NoError(t, err)
	})
}
