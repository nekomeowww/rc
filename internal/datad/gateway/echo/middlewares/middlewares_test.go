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

package middlewares_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/datad/gateway/echo/middlewares"
	"github.com/nekomeowww/rc/pkg/execd"
)

func TestNewCORS(t *testing.T) {
	t.Parallel()

	e := echo.New()
	e.Use(middlewares.NewCORS([]string{"https://app.example.com"}, middlewares.NewCORSOptions().WithMaxAge(300)))
	e.GET("/ping", func(c *echo.Context) error {
		return c.NoContent(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodOptions, "/ping", nil)
	req.Header.Set("Origin", "https://app.example.com")
	req.Header.Set("Access-Control-Request-Method", http.MethodPost)
	req.Header.Set("Access-Control-Request-Headers", execd.AccessTokenHeader)

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusNoContent, rec.Code)
	assert.Equal(t, "https://app.example.com", rec.Header().Get("Access-Control-Allow-Origin"))
	assert.Equal(t, "300", rec.Header().Get("Access-Control-Max-Age"))
	assert.Contains(t, rec.Header().Get("Access-Control-Allow-Headers"), execd.AccessTokenHeader)
}

func TestNewRateLimit(t *testing.T) {
	t.Parallel()

	e := echo.New()
	e.Use(middlewares.NewRateLimit(1, middlewares.NewRateLimitOptions().
		WithBurst(2).
		WithSkipPaths("/healthz"),
	))
	e.GET("/healthz", func(c *echo.Context) error { return c.NoContent(http.StatusOK) })
	e.GET("/data", func(c *echo.Context) error { return c.NoContent(http.StatusOK) })

	doReq := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = "203.0.113.10:12345"
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		return rec
	}

	assert.Equal(t, http.StatusOK, doReq("/data").Code)
	assert.Equal(t, http.StatusOK, doReq("/data").Code)
	limited := doReq("/data")
	assert.Equal(t, http.StatusTooManyRequests, limited.Code)
	assert.Equal(t, "1", limited.Header().Get("Retry-After"))

	// Exempt path is not rate-limited.
	assert.Equal(t, http.StatusOK, doReq("/healthz").Code)
}

func TestNewBandwidthLimit(t *testing.T) {
	t.Parallel()

	payload := bytes.Repeat([]byte("x"), 256*1024) // 256 KiB
	e := echo.New()
	e.Use(middlewares.NewBandwidthLimit(1024*1024, middlewares.NewBandwidthLimitOptions().WithBurst(64*1024)))
	e.GET("/download", func(c *echo.Context) error {
		_, err := c.Response().Write(payload)
		return err
	})

	req := httptest.NewRequest(http.MethodGet, "/download", nil)
	rec := httptest.NewRecorder()
	start := time.Now()

	e.ServeHTTP(rec, req)

	elapsed := time.Since(start)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Len(t, rec.Body.Bytes(), len(payload))
	assert.GreaterOrEqual(t, elapsed, 120*time.Millisecond)
}
