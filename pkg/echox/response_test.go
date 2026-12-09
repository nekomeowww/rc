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
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/pkg/apierrors"
	"github.com/nekomeowww/rc/pkg/execd"
)

func TestWrapAndResponses(t *testing.T) {
	t.Parallel()

	e := echo.New()
	reg := NewRegister()
	reg.Handle(http.MethodGet, "/ok", func(_ *echo.Context) (Response, error) {
		return OK(map[string]string{"status": "ok"}), nil
	})
	reg.Handle(http.MethodGet, "/empty", func(_ *echo.Context) (Response, error) {
		return NoContent(), nil
	})
	reg.Handle(http.MethodGet, "/bytes", func(_ *echo.Context) (Response, error) {
		return Bytes(http.StatusAccepted, "text/plain", []byte("raw-bytes")), nil
	})
	reg.Handle(http.MethodGet, "/api-err", func(_ *echo.Context) (Response, error) {
		return nil, apierrors.ServiceUnavailable("warming up").WithHeader("Retry-After", "5")
	})
	reg.Handle(http.MethodGet, "/std-err", func(_ *echo.Context) (Response, error) {
		return nil, errors.New("boom")
	})
	reg.Handle(http.MethodGet, "/stream", func(c *echo.Context) (Response, error) {
		c.Response().WriteHeader(http.StatusOK)
		_, _ = c.Response().Write([]byte("streamed"))

		return nil, nil
	})
	reg.Mount("/rpc.Service/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("mounted:" + r.URL.Path))
	}))
	reg.ApplyTo(e)

	execdReg := NewRegister().WithErrorMapper(func(err error) error {
		return execd.NewErrorFromAPIError(err)
	})
	execdReg.Handle(http.MethodGet, "/execd-err", func(_ *echo.Context) (Response, error) {
		return nil, apierrors.BadRequest("bad cmd")
	})
	execdReg.ApplyTo(e)

	t.Run("JSONOK", func(t *testing.T) {
		t.Parallel()

		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ok", nil))
		assert.Equal(t, http.StatusOK, rec.Code)

		var body map[string]string

		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, "ok", body["status"])
	})

	t.Run("NoContent", func(t *testing.T) {
		t.Parallel()

		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/empty", nil))
		assert.Equal(t, http.StatusNoContent, rec.Code)
	})

	t.Run("Bytes", func(t *testing.T) {
		t.Parallel()

		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/bytes", nil))
		assert.Equal(t, http.StatusAccepted, rec.Code)
		assert.Equal(t, "raw-bytes", rec.Body.String())
	})

	t.Run("APIErrorWithHeader", func(t *testing.T) {
		t.Parallel()

		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api-err", nil))
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.Equal(t, "5", rec.Header().Get("Retry-After"))

		var body apierrors.Error

		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, http.StatusServiceUnavailable, body.Status)
		assert.Equal(t, "warming up", body.Message)
	})

	t.Run("StandardErrorMapsTo500", func(t *testing.T) {
		t.Parallel()

		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/std-err", nil))
		assert.Equal(t, http.StatusInternalServerError, rec.Code)

		var body apierrors.Error

		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, "boom", body.Message)
	})

	t.Run("DirectStreamNilNil", func(t *testing.T) {
		t.Parallel()

		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/stream", nil))
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "streamed", rec.Body.String())
	})

	t.Run("MountedHTTPHandler", func(t *testing.T) {
		t.Parallel()

		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/rpc.Service/Call", nil))
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "mounted:/rpc.Service/Call", rec.Body.String())
	})

	t.Run("ProtocolErrorMapperExecd", func(t *testing.T) {
		t.Parallel()

		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/execd-err", nil))
		assert.Equal(t, http.StatusBadRequest, rec.Code)

		var body execd.ErrorResponse

		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, execd.ErrorCodeInvalidRequest, body.Code)
		assert.Equal(t, "bad cmd", body.Message)
	})
}
