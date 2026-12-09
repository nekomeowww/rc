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
	"net/http"
	"slices"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"

	"github.com/nekomeowww/rc/pkg/apierrors"
	"github.com/nekomeowww/rc/pkg/ratelimit"
)

const (
	defaultRateLimitExpiresIn  = 5 * time.Minute
	defaultRateLimitRetryAfter = "1"
)

// RateLimitOptions configures optional parameters for NewRateLimit.
type RateLimitOptions struct {
	burst               int
	expiresIn           time.Duration
	skipper             middleware.Skipper
	skipPaths           []string
	identifierExtractor middleware.Extractor
	retryAfter          string
}

// NewRateLimitOptions returns a RateLimitOptions builder with sensible defaults.
func NewRateLimitOptions() *RateLimitOptions {
	return &RateLimitOptions{
		expiresIn:  defaultRateLimitExpiresIn,
		retryAfter: defaultRateLimitRetryAfter,
	}
}

// WithBurst sets the maximum burst size for the token bucket.
func (o *RateLimitOptions) WithBurst(burst int) *RateLimitOptions {
	o.burst = burst
	return o
}

// WithExpiresIn sets how long idle visitor entries are retained in memory.
func (o *RateLimitOptions) WithExpiresIn(d time.Duration) *RateLimitOptions {
	o.expiresIn = d
	return o
}

// WithSkipper sets a custom Echo Skipper.
func (o *RateLimitOptions) WithSkipper(skipper middleware.Skipper) *RateLimitOptions {
	o.skipper = skipper
	return o
}

// WithSkipPaths exempts the given exact URL paths (for example "/healthz", "/readyz").
func (o *RateLimitOptions) WithSkipPaths(paths ...string) *RateLimitOptions {
	o.skipPaths = append(o.skipPaths, paths...)
	return o
}

// WithIdentifierExtractor overrides how a visitor identifier is extracted.
func (o *RateLimitOptions) WithIdentifierExtractor(extractor middleware.Extractor) *RateLimitOptions {
	o.identifierExtractor = extractor
	return o
}

// WithRetryAfter overrides the Retry-After header value sent on HTTP 429.
func (o *RateLimitOptions) WithRetryAfter(value string) *RateLimitOptions {
	o.retryAfter = value
	return o
}

// NewRateLimit returns an Echo v5 per-visitor request rate limiting middleware
// backed by Echo's built-in middleware.RateLimiterWithConfig and in-memory
// token-bucket store. Exceeded requests receive HTTP 429 with apierrors JSON.
func NewRateLimit(rps float64, opts ...*RateLimitOptions) echo.MiddlewareFunc {
	cfg := NewRateLimitOptions()

	for _, opt := range opts {
		if opt != nil {
			cfg = opt
		}
	}

	burst := cfg.burst
	if burst <= 0 {
		burst = max(int(rps), 1)
	}

	expiresIn := cfg.expiresIn
	if expiresIn <= 0 {
		expiresIn = defaultRateLimitExpiresIn
	}

	extractor := cfg.identifierExtractor
	if extractor == nil {
		extractor = defaultClientIPExtractor
	}

	skipper := combineSkipper(cfg.skipper, cfg.skipPaths)

	store := middleware.NewRateLimiterMemoryStoreWithConfig(middleware.RateLimiterMemoryStoreConfig{
		Rate:      rps,
		Burst:     burst,
		ExpiresIn: expiresIn,
	})

	return middleware.RateLimiterWithConfig(middleware.RateLimiterConfig{
		Skipper:             skipper,
		Store:               store,
		IdentifierExtractor: extractor,
		DenyHandler: func(c *echo.Context, _ string, _ error) error {
			if cfg.retryAfter != "" {
				c.Response().Header().Set("Retry-After", cfg.retryAfter)
			}

			return c.JSON(http.StatusTooManyRequests, apierrors.TooManyRequests("rate limit exceeded"))
		},
		ErrorHandler: func(c *echo.Context, err error) error {
			return c.JSON(http.StatusForbidden, apierrors.Forbidden(err.Error()))
		},
	})
}

func defaultClientIPExtractor(c *echo.Context) (string, error) {
	remoteAddr := c.Request().RemoteAddr
	if ip := ratelimit.ExtractClientIP(remoteAddr); ip != "" && ip != remoteAddr {
		return ip, nil
	}

	return c.RealIP(), nil
}

func combineSkipper(custom middleware.Skipper, skipPaths []string) middleware.Skipper {
	if custom == nil && len(skipPaths) == 0 {
		return nil
	}

	paths := slices.Clone(skipPaths)

	return func(c *echo.Context) bool {
		if len(paths) > 0 && slices.Contains(paths, c.Request().URL.Path) {
			return true
		}

		if custom != nil {
			return custom(c)
		}

		return false
	}
}
