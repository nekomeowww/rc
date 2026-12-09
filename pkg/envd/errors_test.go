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

package envd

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

	apiErr := apierrors.NotFound("file missing").WithHeader("X-Request-Id", "req-1")
	mapped := NewErrorFromAPIError(apiErr)
	require.NotNil(t, mapped)
	assert.Equal(t, http.StatusNotFound, mapped.GetStatus())
	assert.Equal(t, "file missing", mapped.Message)

	rec := httptest.NewRecorder()
	mapped.WriteHTTP(rec)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, "req-1", rec.Header().Get("X-Request-ID"))

	var payload map[string]any

	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
	assert.InDelta(t, float64(http.StatusNotFound), payload["code"], 0)
	assert.Equal(t, "file missing", payload["message"])

	plain := NewErrorFromAPIError(errors.New("unexpected"))
	assert.Equal(t, http.StatusInternalServerError, plain.GetStatus())
	assert.Equal(t, "unexpected", plain.Message)
}
