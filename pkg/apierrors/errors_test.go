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

package apierrors

import (
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPIErrorBuildersAndUnwrap(t *testing.T) {
	t.Parallel()

	root := errors.New("dial refused")
	err := BadGateway("connect upstream").WithCause(root).WithHeader("Retry-After", "5")

	assert.Equal(t, http.StatusBadGateway, err.GetStatus())
	assert.Equal(t, CodeBadGateway, err.GetCode())
	assert.Equal(t, "connect upstream: dial refused", err.GetMessage())
	assert.Equal(t, "5", err.Headers.Get("Retry-After"))
	assert.True(t, errors.Is(err, root))

	extracted, ok := As(err)
	require.True(t, ok)
	assert.Same(t, err, extracted)

	_, ok = As(errors.New("plain"))
	assert.False(t, ok)
}
