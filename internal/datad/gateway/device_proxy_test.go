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

package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

type deviceResolver struct{ target DeviceTarget }

func (r deviceResolver) ResolveDevice(context.Context, string, string) (DeviceTarget, error) {
	return r.target, nil
}

// ROOT CAUSE:
//
// An empty resolved token bypassed caller authentication before proxying Device
// control and stream requests. Empty tokens must deny access on both routes.
// Reference: https://github.com/nekomeowww/rc/pull/491
func TestDeviceProxyTokenAuth(t *testing.T) {
	t.Parallel()

	const expectedToken = "expected-token"

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(upstream.Close)
	addr := strings.TrimPrefix(upstream.URL, "http://")

	for _, tc := range []struct {
		name     string
		token    string
		provided string
		status   int
	}{
		{
			name:   "rejects missing credentials without a configured token",
			status: http.StatusUnauthorized,
		},
		{
			name:     "rejects wrong credentials without a configured token",
			provided: "wrong-token",
			status:   http.StatusUnauthorized,
		},
		{
			name:     "rejects matching credentials without a configured token",
			provided: expectedToken,
			status:   http.StatusUnauthorized,
		},
		{
			name:   "rejects missing credentials with a configured token",
			token:  expectedToken,
			status: http.StatusUnauthorized,
		},
		{
			name:     "rejects wrong credentials with a configured token",
			token:    expectedToken,
			provided: "wrong-token",
			status:   http.StatusUnauthorized,
		},
		{
			name:     "accepts matching credentials with a configured token",
			token:    expectedToken,
			provided: expectedToken,
			status:   http.StatusNoContent,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			srv := NewServer(nil, nil, WithDeviceResolver(deviceResolver{
				target: DeviceTarget{
					Ready:          true,
					AccessToken:    tc.token,
					ControlAddress: addr,
					StreamAddress:  addr,
				},
			}))

			for _, channel := range []string{"control", "stream"} {
				for _, queryToken := range []bool{false, true} {
					req := httptest.NewRequest(http.MethodGet, "/namespaces/default/devices/example/"+channel, nil)
					if queryToken {
						req.URL.RawQuery = "t=" + tc.provided
					} else {
						req.Header.Set("Authorization", "Bearer "+tc.provided)
					}

					rec := httptest.NewRecorder()
					srv.Handler().ServeHTTP(rec, req)

					assert.Equal(t, tc.status, rec.Code, "channel=%s query=%t", channel, queryToken)
				}
			}
		})
	}
}
