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
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/pkg/apierrors"
)

func TestNewErrorFromAPIError(t *testing.T) {
	t.Parallel()

	apiErr := apierrors.BadRequest("missing command").WithHeader("X-Trace", "abc")
	mapped := NewErrorFromAPIError(apiErr)
	require.NotNil(t, mapped)
	assert.Equal(t, http.StatusBadRequest, mapped.GetStatus())
	assert.Equal(t, ErrorCodeInvalidRequest, mapped.Code)
	assert.Equal(t, "missing command", mapped.Message)
	assert.Equal(t, "abc", mapped.Headers.Get("X-Trace"))

	rec := httptest.NewRecorder()
	mapped.WriteHTTP(rec)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "abc", rec.Header().Get("X-Trace"))

	var payload map[string]any

	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
	assert.Equal(t, ErrorCodeInvalidRequest, payload["code"])
	assert.Equal(t, "missing command", payload["message"])

	// Plain error falls back to 500 internal_error.
	plain := NewErrorFromAPIError(errors.New("disk full"))
	assert.Equal(t, http.StatusInternalServerError, plain.GetStatus())
	assert.Equal(t, ErrorCodeInternal, plain.Code)
	assert.Equal(t, "disk full", plain.Message)
}
