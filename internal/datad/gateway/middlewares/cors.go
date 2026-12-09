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

// Package middlewares provides reusable Echo v5 middlewares for the Data Plane
// Gateway (CORS, per-IP request rate limiting, and smooth response bandwidth
// shaping).
package middlewares

import (
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"

	"github.com/nekomeowww/rc/pkg/envd"
	"github.com/nekomeowww/rc/pkg/execd"
)

const defaultCORSMaxAge = 600

// CORSOptions configures optional parameters for NewCORS.
type CORSOptions struct {
	skipper       middleware.Skipper
	allowMethods  []string
	allowHeaders  []string
	exposeHeaders []string
	maxAge        int
}

// NewCORSOptions returns a CORSOptions builder pre-populated with Data Plane
// Gateway defaults (standard HTTP methods, execd/envd token headers, and
// ConnectRPC/gRPC-Web headers).
func NewCORSOptions() *CORSOptions {
	return &CORSOptions{
		allowMethods: []string{
			http.MethodGet,
			http.MethodHead,
			http.MethodPost,
			http.MethodPut,
			http.MethodPatch,
			http.MethodDelete,
			http.MethodOptions,
		},
		allowHeaders: []string{
			"Accept",
			"Authorization",
			"Content-Type",
			"Origin",
			"X-Requested-With",
			envd.AccessTokenHeader,
			execd.AccessTokenHeader,
			"Connect-Protocol-Version",
			"Connect-Timeout-Ms",
			"Connect-Content-Encoding",
			"Connect-Accept-Encoding",
			"X-Grpc-Web",
			"X-User-Agent",
		},
		exposeHeaders: []string{
			"Content-Length",
			"Content-Type",
			"Grpc-Status",
			"Grpc-Message",
			"Connect-Error-Code",
			"Retry-After",
		},
		maxAge: defaultCORSMaxAge,
	}
}

// WithSkipper sets a custom Echo Skipper for the CORS middleware.
func (o *CORSOptions) WithSkipper(skipper middleware.Skipper) *CORSOptions {
	o.skipper = skipper
	return o
}

// WithAllowMethods overrides the allowed HTTP methods.
func (o *CORSOptions) WithAllowMethods(methods ...string) *CORSOptions {
	o.allowMethods = methods
	return o
}

// WithAllowHeaders overrides the allowed request headers.
func (o *CORSOptions) WithAllowHeaders(headers ...string) *CORSOptions {
	o.allowHeaders = headers
	return o
}

// WithExposeHeaders overrides the exposed response headers.
func (o *CORSOptions) WithExposeHeaders(headers ...string) *CORSOptions {
	o.exposeHeaders = headers
	return o
}

// WithMaxAge overrides the preflight cache duration in seconds.
func (o *CORSOptions) WithMaxAge(seconds int) *CORSOptions {
	o.maxAge = seconds
	return o
}

// NewCORS returns an Echo v5 CORS middleware backed by Echo's built-in
// middleware.CORSWithConfig. Empty/whitespace origins are trimmed and ignored.
func NewCORS(allowedOrigins []string, opts ...*CORSOptions) echo.MiddlewareFunc {
	cfg := NewCORSOptions()

	for _, opt := range opts {
		if opt != nil {
			cfg = opt
		}
	}

	cleaned := make([]string, 0, len(allowedOrigins))

	for _, origin := range allowedOrigins {
		if trimmed := strings.TrimSpace(origin); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}

	return middleware.CORSWithConfig(middleware.CORSConfig{
		Skipper:       cfg.skipper,
		AllowOrigins:  cleaned,
		AllowMethods:  cfg.allowMethods,
		AllowHeaders:  cfg.allowHeaders,
		ExposeHeaders: cfg.exposeHeaders,
		MaxAge:        cfg.maxAge,
	})
}
