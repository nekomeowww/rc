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

package execd

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsSimilarToHTTPRequest(t *testing.T) {
	t.Parallel()

	assert.False(t, IsSimilarToHTTPRequest(nil))

	withToken := httptest.NewRequest(http.MethodGet, "/custom", nil)
	withToken.Header.Set(AccessTokenHeader, "secret") //nolint:canonicalheader // OpenSandbox execd wire header constant
	assert.True(t, IsSimilarToHTTPRequest(withToken))

	const testFilesPath = "/files?path=/tmp/a"

	matched := []struct {
		method string
		target string
	}{
		{method: http.MethodGet, target: "/ping"},
		{method: http.MethodGet, target: "/pty"},
		{method: http.MethodPost, target: "/command"},
		{method: http.MethodGet, target: "/command/status/123"},
		{method: http.MethodPost, target: "/directories"},
		{method: http.MethodDelete, target: "/directories/tmp"},
		{method: http.MethodGet, target: "/files/info?path=/tmp/a"},
		{method: http.MethodDelete, target: testFilesPath},
	}
	for _, tc := range matched {
		req := httptest.NewRequest(tc.method, tc.target, nil)
		assert.True(t, IsSimilarToHTTPRequest(req), "expected %s %s to match execd", tc.method, tc.target)
	}

	unmatched := []struct {
		method string
		target string
	}{
		{method: http.MethodGet, target: "/health"},
		{method: http.MethodPost, target: "/init"},
		{method: http.MethodGet, target: testFilesPath},
		{method: http.MethodPost, target: testFilesPath},
		{method: http.MethodPost, target: "/process.Process/Start"},
	}
	for _, tc := range unmatched {
		req := httptest.NewRequest(tc.method, tc.target, nil)
		assert.False(t, IsSimilarToHTTPRequest(req), "expected %s %s not to match execd", tc.method, tc.target)
	}
}
