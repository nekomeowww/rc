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

	"github.com/nekomeowww/rc/internal/datad/gateway/middlewares"
)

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
