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

// Package echox provides generic response primitives, protocol-aware error
// rendering, and route registration helpers for Echo v5 HTTP handlers so
// handlers can use clean early-return `(Response, error)` signatures.
package echox

import (
	"errors"
	"fmt"
	"maps"
	"net/http"

	"github.com/labstack/echo/v5"

	"github.com/nekomeowww/rc/pkg/apierrors"
)

// Response serializes an HTTP response onto an Echo context.
type Response interface {
	WriteTo(c *echo.Context) error
}

// ErrorResponse is an error that knows how to serialize itself onto an Echo context.
type ErrorResponse interface {
	error
	Response
}

// HTTPWriterError is an error that writes itself directly onto an http.ResponseWriter
// (implemented by protocol error types such as *execd.ErrorResponse and *envd.RESTError).
type HTTPWriterError interface {
	error
	WriteHTTP(w http.ResponseWriter)
}

// ErrorMapper maps an error returned by a HandlerFunc into a protocol-specific
// HTTPWriterError or ErrorResponse (for example execd.NewErrorFromAPIError or
// envd.NewErrorFromAPIError).
type ErrorMapper func(err error) error

// HandlerFunc is an Echo handler returning a structured Response or an error.
// Returning (nil, nil) signals that the handler already wrote directly to the
// underlying http.ResponseWriter (for example via ReverseProxy, SSE, or WebSocket).
type HandlerFunc func(c *echo.Context) (Response, error)

// Wrap adapts a typed (Response, error) HandlerFunc into an echo.HandlerFunc.
func Wrap(fn HandlerFunc) echo.HandlerFunc {
	return WrapWithErrorMapper(fn, nil)
}

// WrapWithErrorMapper adapts fn into an echo.HandlerFunc, optionally translating
// returned errors through mapper before serialization.
func WrapWithErrorMapper(fn HandlerFunc, mapper ErrorMapper) echo.HandlerFunc {
	return func(c *echo.Context) error {
		resp, err := fn(c)
		if err != nil {
			if mapper != nil {
				mapped := mapper(err)
				if mapped != nil {
					err = mapped
				}
			}

			return writeError(c, err)
		}

		if resp == nil {
			return nil
		}

		return resp.WriteTo(c)
	}
}

func writeError(c *echo.Context, err error) error {
	if errResp, ok := errors.AsType[ErrorResponse](err); ok {
		return errResp.WriteTo(c)
	}

	if httpErr, ok := errors.AsType[HTTPWriterError](err); ok {
		httpErr.WriteHTTP(c.Response())
		return nil
	}

	if apiErr, ok := apierrors.As(err); ok {
		applyHeaders(c, apiErr.Headers)

		wrapErr := c.JSON(apiErr.GetStatus(), apiErr)
		if wrapErr != nil {
			return fmt.Errorf("json: %w", wrapErr)
		}

		return nil
	}

	wrapErr := c.JSON(http.StatusInternalServerError, apierrors.Internal(err.Error()))
	if wrapErr != nil {
		return fmt.Errorf("json: %w", wrapErr)
	}

	return nil
}

// JSONResponse writes a JSON-encoded payload with an HTTP status code.
type JSONResponse[T any] struct {
	Status  int
	Data    T
	Headers http.Header
}

// JSON creates a JSONResponse with status and data.
func JSON[T any](status int, data T) JSONResponse[T] {
	return JSONResponse[T]{
		Status: status,
		Data:   data,
	}
}

// OK creates a 200 OK JSONResponse.
func OK[T any](data T) JSONResponse[T] {
	return JSON(http.StatusOK, data)
}

// WriteTo writes the JSON payload to c.
func (r JSONResponse[T]) WriteTo(c *echo.Context) error {
	applyHeaders(c, r.Headers)

	wrapErr := c.JSON(r.Status, r.Data)
	if wrapErr != nil {
		return fmt.Errorf("json: %w", wrapErr)
	}

	return nil
}

// NoContentResponse writes a 204 No Content response.
type NoContentResponse struct {
	Status int
}

// NoContent creates a 204 No Content response.
func NoContent() NoContentResponse {
	return NoContentResponse{Status: http.StatusNoContent}
}

// WriteTo writes the empty status response to c.
func (r NoContentResponse) WriteTo(c *echo.Context) error {
	status := r.Status
	if status == 0 {
		status = http.StatusNoContent
	}

	wrapErr := c.NoContent(status)
	if wrapErr != nil {
		return fmt.Errorf("no content: %w", wrapErr)
	}

	return nil
}

// BytesResponse writes raw bytes with a Content-Type header.
type BytesResponse struct {
	Status      int
	ContentType string
	Data        []byte
	Headers     http.Header
}

// Bytes creates a BytesResponse.
func Bytes(status int, contentType string, data []byte) BytesResponse {
	return BytesResponse{
		Status:      status,
		ContentType: contentType,
		Data:        data,
	}
}

// WriteTo writes the raw byte payload to c.
func (r BytesResponse) WriteTo(c *echo.Context) error {
	applyHeaders(c, r.Headers)

	wrapErr := c.Blob(r.Status, r.ContentType, r.Data)
	if wrapErr != nil {
		return fmt.Errorf("blob: %w", wrapErr)
	}

	return nil
}

func applyHeaders(c *echo.Context, headers http.Header) {
	if len(headers) == 0 {
		return
	}

	maps.Copy(c.Response().Header(), headers)
}
