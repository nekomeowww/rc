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

package echox

import (
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"
)

type routeEntry struct {
	method  string
	path    string
	handler echo.HandlerFunc
}

type mountEntry struct {
	prefix  string
	handler http.Handler
}

// Register collects Echo handlers and standard http.Handlers (such as
// ConnectRPC or grpc-gateway muxes) from decoupled modules and mounts them
// onto an Echo instance in one place.
type Register struct {
	routes      []routeEntry
	mounts      []mountEntry
	errorMapper ErrorMapper
}

// NewRegister creates an empty route Register.
func NewRegister() *Register {
	return &Register{}
}

// WithErrorMapper sets a default ErrorMapper applied to handlers registered via Handle.
func (r *Register) WithErrorMapper(mapper ErrorMapper) *Register {
	r.errorMapper = mapper
	return r
}

// Add registers a raw Echo handler for method and path.
func (r *Register) Add(method, path string, handler echo.HandlerFunc) *Register {
	if handler == nil {
		return r
	}

	r.routes = append(r.routes, routeEntry{
		method:  method,
		path:    path,
		handler: handler,
	})

	return r
}

// Handle registers a typed (Response, error) HandlerFunc for method and path.
func (r *Register) Handle(method, path string, fn HandlerFunc) *Register {
	if fn == nil {
		return r
	}

	return r.Add(method, path, WrapWithErrorMapper(fn, r.errorMapper))
}

// Mount registers a standard http.Handler under a path prefix (for example a
// ConnectRPC service path like "/process.Process/").
func (r *Register) Mount(prefix string, handler http.Handler) *Register {
	if handler == nil {
		return r
	}

	r.mounts = append(r.mounts, mountEntry{
		prefix:  prefix,
		handler: handler,
	})

	return r
}

// ApplyTo mounts all registered routes and http.Handlers onto e.
func (r *Register) ApplyTo(e *echo.Echo) {
	for _, rt := range r.routes {
		if rt.method == "" || rt.method == "*" {
			e.Any(rt.path, rt.handler)
			continue
		}

		e.Add(rt.method, rt.path, rt.handler)
	}

	for _, m := range r.mounts {
		pattern := strings.TrimRight(m.prefix, "/") + "/*"
		e.Any(pattern, echo.WrapHandler(m.handler))
	}
}
