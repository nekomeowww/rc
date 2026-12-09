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

package execd

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"

	"github.com/nekomeowww/rc/pkg/apierrors"
)

const (
	ErrorCodeInvalidRequest     = "invalid_request"
	ErrorCodeUnauthorized       = "unauthorized"
	ErrorCodeForbidden          = "forbidden"
	ErrorCodeNotFound           = "not_found"
	ErrorCodeConflict           = "conflict"
	ErrorCodeBadGateway         = "bad_gateway"
	ErrorCodeServiceUnavailable = "service_unavailable"
	ErrorCodeInternal           = "internal_error"
)

var apiCodeToExecdCode = map[apierrors.Code]string{
	apierrors.CodeBadRequest:         ErrorCodeInvalidRequest,
	apierrors.CodeUnauthorized:       ErrorCodeUnauthorized,
	apierrors.CodeForbidden:          ErrorCodeForbidden,
	apierrors.CodeNotFound:           ErrorCodeNotFound,
	apierrors.CodeConflict:           ErrorCodeConflict,
	apierrors.CodeBadGateway:         ErrorCodeBadGateway,
	apierrors.CodeServiceUnavailable: ErrorCodeServiceUnavailable,
	apierrors.CodeInternal:           ErrorCodeInternal,
}

// NewErrorFromAPIError maps a canonical *apierrors.Error (or any error) into
// an OpenSandbox execd ErrorResponse preserving status, headers, and cause.
func NewErrorFromAPIError(err error) *ErrorResponse {
	if err == nil {
		return nil
	}

	if existing, ok := errors.AsType[*ErrorResponse](err); ok {
		return existing
	}

	apiErr, ok := apierrors.As(err)
	if !ok {
		return &ErrorResponse{
			Status:  http.StatusInternalServerError,
			Code:    ErrorCodeInternal,
			Message: err.Error(),
			Cause:   err,
		}
	}

	code, mapped := apiCodeToExecdCode[apiErr.GetCode()]
	if !mapped {
		code = string(apiErr.GetCode())
	}

	return &ErrorResponse{
		Status:  apiErr.GetStatus(),
		Code:    code,
		Message: apiErr.GetMessage(),
		Headers: apiErr.Headers.Clone(),
		Cause:   apiErr,
	}
}

// Error implements error.
func (e *ErrorResponse) Error() string {
	if e == nil {
		return ""
	}

	return e.Message
}

// Unwrap returns the underlying error cause.
func (e *ErrorResponse) Unwrap() error {
	if e == nil {
		return nil
	}

	return e.Cause
}

// GetStatus returns the HTTP status code (defaults to 500 when unset).
func (e *ErrorResponse) GetStatus() int {
	if e == nil || e.Status == 0 {
		return http.StatusInternalServerError
	}

	return e.Status
}

// WriteHTTP serializes the error onto w with its HTTP status and headers.
func (e *ErrorResponse) WriteHTTP(w http.ResponseWriter) {
	if len(e.Headers) > 0 {
		maps.Copy(w.Header(), e.Headers)
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(e.GetStatus())
	_ = json.NewEncoder(w).Encode(e) //nolint:errchkjson // best-effort HTTP error body write after WriteHeader
}
