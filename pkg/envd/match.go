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

package envd

import (
	"net/http"
	"strings"
)

// IsSimilarToHTTPRequest reports whether r heuristically resembles an E2B envd
// HTTP/ConnectRPC request based on its authentication header, signed file query,
// or endpoint path.
func IsSimilarToHTTPRequest(r *http.Request) bool {
	if r == nil {
		return false
	}

	if r.Header.Get(AccessTokenHeader) != "" {
		return true
	}

	if r.URL == nil {
		return false
	}

	if r.URL.Query().Get("signature") != "" {
		return true
	}

	path := r.URL.Path

	switch {
	case path == "/health",
		path == "/init",
		path == "/envs",
		path == "/metrics",
		strings.HasPrefix(path, "/process."),
		strings.HasPrefix(path, "/filesystem."),
		path == "/files" && (r.Method == http.MethodGet || r.Method == http.MethodPost):
		return true
	default:
		return false
	}
}
