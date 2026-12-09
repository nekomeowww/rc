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

package command

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWaitUntil(t *testing.T) {
	t.Parallel()

	t.Run("rejects a nil check function", func(t *testing.T) {
		t.Parallel()

		err := WaitUntil(context.Background(), time.Millisecond, nil)
		require.Error(t, err)
	})

	t.Run("succeeds immediately when first check returns true", func(t *testing.T) {
		t.Parallel()

		var calls atomic.Int32

		err := WaitUntil(context.Background(), 0, func(context.Context) (bool, error) {
			calls.Add(1)
			return true, nil
		})
		require.NoError(t, err)
		assert.Equal(t, int32(1), calls.Load())
	})

	t.Run("polls until condition becomes true", func(t *testing.T) {
		t.Parallel()

		var calls atomic.Int32

		err := WaitUntil(context.Background(), 5*time.Millisecond, func(context.Context) (bool, error) {
			return calls.Add(1) >= 3, nil
		})
		require.NoError(t, err)
		assert.Equal(t, int32(3), calls.Load())
	})

	t.Run("propagates check errors immediately", func(t *testing.T) {
		t.Parallel()

		sentinel := errors.New("boom")

		err := WaitUntil(context.Background(), 5*time.Millisecond, func(context.Context) (bool, error) {
			return false, sentinel
		})
		require.ErrorIs(t, err, sentinel)
	})

	t.Run("returns context error when cancelled", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()

		err := WaitUntil(ctx, 5*time.Millisecond, func(context.Context) (bool, error) {
			return false, nil
		})
		require.ErrorIs(t, err, context.DeadlineExceeded)
	})
}
