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

package gateway_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/nekomeowww/rc/internal/datad/gateway"
)

type deviceResolver struct{ target gateway.DeviceTarget }

func (r deviceResolver) ResolveDevice(context.Context, string, string) (gateway.DeviceTarget, error) {
	return r.target, nil
}

// ROOT CAUSE:
// An empty resolved token bypassed caller authentication before proxying Device
// control and stream requests. Empty tokens must deny access on both routes.
func TestDeviceProxyTokenAuth(t *testing.T) {
	t.Parallel()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(upstream.Close)
	addr := strings.TrimPrefix(upstream.URL, "http://")

	for _, token := range []string{"", "expected-token"} {
		t.Run("configured token "+token, func(t *testing.T) {
			t.Parallel()

			srv := gateway.NewServer(nil, nil, gateway.WithDeviceResolver(deviceResolver{
				target: gateway.DeviceTarget{Ready: true, AccessToken: token, ControlAddress: addr, StreamAddress: addr},
			}))

			for _, channel := range []string{"control", "stream"} {
				for _, provided := range []string{"", "wrong-token", "expected-token"} {
					for _, queryToken := range []bool{false, true} {
						req := httptest.NewRequest(http.MethodGet, "/namespaces/default/devices/example/"+channel, nil)
						if queryToken {
							req.URL.RawQuery = "t=" + provided
						} else {
							req.Header.Set("Authorization", "Bearer "+provided)
						}

						rec := httptest.NewRecorder()
						srv.Handler().ServeHTTP(rec, req)

						expected := http.StatusUnauthorized
						if token != "" && provided == token {
							expected = http.StatusNoContent
						}

						assert.Equal(t, expected, rec.Code, "channel=%s provided=%q query=%t", channel, provided, queryToken)
					}
				}
			}
		})
	}
}
