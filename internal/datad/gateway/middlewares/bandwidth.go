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

package middlewares

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
	"golang.org/x/time/rate"

	"github.com/nekomeowww/rc/pkg/ratelimit"
)

// BandwidthLimitOptions configures optional parameters for NewBandwidthLimit.
type BandwidthLimitOptions struct {
	burst     int
	skipper   middleware.Skipper
	skipPaths []string
}

// NewBandwidthLimitOptions returns a BandwidthLimitOptions builder with
// sensible defaults.
func NewBandwidthLimitOptions() *BandwidthLimitOptions {
	return &BandwidthLimitOptions{}
}

// WithBurst overrides the token-bucket burst size in bytes.
func (o *BandwidthLimitOptions) WithBurst(bytes int) *BandwidthLimitOptions {
	o.burst = bytes
	return o
}

// WithSkipper sets a custom Echo Skipper.
func (o *BandwidthLimitOptions) WithSkipper(skipper middleware.Skipper) *BandwidthLimitOptions {
	o.skipper = skipper
	return o
}

// WithSkipPaths exempts the given exact URL paths from bandwidth shaping.
func (o *BandwidthLimitOptions) WithSkipPaths(paths ...string) *BandwidthLimitOptions {
	o.skipPaths = append(o.skipPaths, paths...)
	return o
}

// NewBandwidthLimit returns an Echo v5 middleware that smoothly shapes
// outgoing HTTP response streams to bytesPerSec using a per-request token
// bucket without dropping connections.
//
// The wrapped ResponseWriter implements Unwrap(), http.Flusher, and
// http.Hijacker so streaming responses (SSE, httputil.ReverseProxy) and
// WebSocket upgrades continue working transparently.
func NewBandwidthLimit(bytesPerSec int64, opts ...*BandwidthLimitOptions) echo.MiddlewareFunc {
	cfg := NewBandwidthLimitOptions()

	for _, opt := range opts {
		if opt != nil {
			cfg = opt
		}
	}

	if bytesPerSec <= 0 {
		return func(next echo.HandlerFunc) echo.HandlerFunc {
			return next
		}
	}

	burst := cfg.burst
	if burst <= 0 {
		burst = ratelimit.DefaultBandwidthBurst(bytesPerSec)
	}

	skipper := combineSkipper(cfg.skipper, cfg.skipPaths)

	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			if skipper != nil && skipper(c) {
				return next(c)
			}

			lim := rate.NewLimiter(rate.Limit(bytesPerSec), burst)
			rw := c.Response()
			tw := &throttledResponseWriter{
				ResponseWriter: rw,
				throttled:      ratelimit.WrapThrottledWriter(c.Request().Context(), rw, lim),
			}
			c.SetResponse(tw)

			return next(c)
		}
	}
}

type throttledResponseWriter struct {
	http.ResponseWriter

	throttled io.Writer
}

func (w *throttledResponseWriter) Write(val []byte) (int, error) {
	return w.throttled.Write(val) //nolint:wrapcheck // direct io.Writer delegation to pkg/ratelimit.ThrottledWriter
}

func (w *throttledResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *throttledResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("underlying ResponseWriter does not support hijacking")
	}

	return h.Hijack() //nolint:wrapcheck // direct http.Hijacker adapter
}

func (w *throttledResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
