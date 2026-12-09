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
	"strings"
)

// IsSimilarToHTTPRequest reports whether r heuristically resembles an
// OpenSandbox execd HTTP request based on its authentication header or endpoint path.
func IsSimilarToHTTPRequest(r *http.Request) bool {
	if r == nil {
		return false
	}

	if r.Header.Get(AccessTokenHeader) != "" { //nolint:canonicalheader // OpenSandbox execd wire header constant
		return true
	}

	if r.URL == nil {
		return false
	}

	path := r.URL.Path

	switch {
	case path == "/ping",
		path == "/pty",
		path == "/command",
		strings.HasPrefix(path, "/command/"),
		path == "/directories",
		strings.HasPrefix(path, "/directories/"),
		strings.HasPrefix(path, "/files/"),
		path == "/files" && r.Method == http.MethodDelete:
		return true
	default:
		return false
	}
}
