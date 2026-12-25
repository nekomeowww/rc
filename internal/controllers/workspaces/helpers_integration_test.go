//go:build integration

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

package workspaces_test

import (
	"net/http"
	"strings"
	"sync"
)

// requestRecorder records the requests for one core/v1 resource, such as
// "secrets", that a client sends to the API server, through every transport
// built from the wrapped rest.Config.
type requestRecorder struct {
	resource string

	mu       sync.Mutex
	requests []*http.Request
}

func newRequestRecorder(resource string) *requestRecorder {
	return &requestRecorder{resource: resource}
}

func (r *requestRecorder) wrap(base http.RoundTripper) http.RoundTripper {
	return roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		path := req.URL.Path
		if strings.HasPrefix(path, "/api/v1/") &&
			(strings.HasSuffix(path, "/"+r.resource) || strings.Contains(path, "/"+r.resource+"/")) {
			r.mu.Lock()
			r.requests = append(r.requests, req.Clone(req.Context()))
			r.mu.Unlock()
		}

		return base.RoundTrip(req)
	})
}

func (r *requestRecorder) recorded() []*http.Request {
	r.mu.Lock()
	defer r.mu.Unlock()

	return append([]*http.Request(nil), r.requests...)
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
