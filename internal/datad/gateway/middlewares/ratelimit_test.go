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
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"

	"github.com/nekomeowww/rc/internal/datad/gateway/middlewares"
)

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
