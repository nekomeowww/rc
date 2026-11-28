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

// Package apierrors provides protocol-agnostic structured API errors with HTTP
// status codes, canonical error codes, response headers, and cause wrapping.
// Protocol packages (such as pkg/execd and pkg/envd) map *apierrors.Error into
// their respective wire error formats.
package apierrors

import (
	"errors"
	"fmt"
	"net/http"
)

// Code is a canonical machine-readable error code mapped by protocol layers.
type Code string

const (
	CodeBadRequest         Code = "bad_request"
	CodeUnauthorized       Code = "unauthorized"
	CodeForbidden          Code = "forbidden"
	CodeNotFound           Code = "not_found"
	CodeConflict           Code = "conflict"
	CodeBadGateway         Code = "bad_gateway"
	CodeServiceUnavailable Code = "service_unavailable"
	CodeInternal           Code = "internal_error"
)

// Error is a canonical structured API error that carries an HTTP status code,
// a machine-readable Code, a human-readable Message, optional response headers,
// and an optional underlying Cause.
type Error struct {
	Status  int         `json:"code"`
	Code    Code        `json:"-"`
	Message string      `json:"message"`
	Headers http.Header `json:"-"`
	Cause   error       `json:"-"`
}

// New constructs an Error with status, code, and message.
func New(status int, code Code, message string) *Error {
	return &Error{
		Status:  status,
		Code:    code,
		Message: message,
	}
}

// Error implements the error interface.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// Unwrap returns the underlying cause for errors.Is / errors.As.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// GetStatus returns the HTTP status code (defaults to 500 when unset).
func (e *Error) GetStatus() int {
	if e == nil || e.Status == 0 {
		return http.StatusInternalServerError
	}
	return e.Status
}

// GetCode returns the canonical error Code.
func (e *Error) GetCode() Code {
	if e == nil || e.Code == "" {
		return CodeInternal
	}
	return e.Code
}

// GetMessage returns the error message.
func (e *Error) GetMessage() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// WithCause attaches an underlying error and appends its text to Message when
// Message is non-empty (or uses err.Error() directly).
func (e *Error) WithCause(err error) *Error {
	if err == nil {
		return e
	}
	e.Cause = err
	if e.Message != "" {
		e.Message = fmt.Sprintf("%s: %s", e.Message, err.Error())
	} else {
		e.Message = err.Error()
	}
	return e
}

// WithCausef attaches a formatted underlying cause error.
func (e *Error) WithCausef(format string, args ...any) *Error {
	return e.WithCause(fmt.Errorf(format, args...))
}

// WithMessage replaces Message.
func (e *Error) WithMessage(message string) *Error {
	e.Message = message
	return e
}

// WithCode overrides the canonical error Code.
func (e *Error) WithCode(code Code) *Error {
	e.Code = code
	return e
}

// WithHeader attaches a response header (for example Retry-After).
func (e *Error) WithHeader(key, value string) *Error {
	if e.Headers == nil {
		e.Headers = make(http.Header)
	}
	e.Headers.Set(key, value)
	return e
}

// As extracts *Error from err using errors.AsType.
func As(err error) (*Error, bool) {
	return errors.AsType[*Error](err)
}

// BadRequest returns a 400 Bad Request error.
func BadRequest(message string) *Error {
	return New(http.StatusBadRequest, CodeBadRequest, message)
}

// Unauthorized returns a 401 Unauthorized error.
func Unauthorized(message string) *Error {
	return New(http.StatusUnauthorized, CodeUnauthorized, message)
}

// Forbidden returns a 403 Forbidden error.
func Forbidden(message string) *Error {
	return New(http.StatusForbidden, CodeForbidden, message)
}

// NotFound returns a 404 Not Found error.
func NotFound(message string) *Error {
	return New(http.StatusNotFound, CodeNotFound, message)
}

// Conflict returns a 409 Conflict error.
func Conflict(message string) *Error {
	return New(http.StatusConflict, CodeConflict, message)
}

// BadGateway returns a 502 Bad Gateway error.
func BadGateway(message string) *Error {
	return New(http.StatusBadGateway, CodeBadGateway, message)
}

// ServiceUnavailable returns a 503 Service Unavailable error.
func ServiceUnavailable(message string) *Error {
	return New(http.StatusServiceUnavailable, CodeServiceUnavailable, message)
}

// Internal returns a 500 Internal Server Error.
func Internal(message string) *Error {
	return New(http.StatusInternalServerError, CodeInternal, message)
}
