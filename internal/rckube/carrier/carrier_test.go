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

package carrier

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWait(t *testing.T) {
	t.Parallel()

	t.Run("rejects a relative release file", func(t *testing.T) {
		t.Parallel()

		err := Wait(t.Context(), "release")
		require.Error(t, err)
	})

	t.Run("keeps running after the signal until the release file exists", func(t *testing.T) {
		t.Parallel()

		releaseFile := filepath.Join(t.TempDir(), "release")
		ctx, cancel := context.WithCancel(t.Context())

		var logs bytes.Buffer

		done := make(chan error, 1)

		go func() {
			done <- Wait(ctx, releaseFile, WithPollInterval(10*time.Millisecond), WithLogOutput(&logs))
		}()

		cancel()

		select {
		case err := <-done:
			t.Fatalf("Wait returned before the release file existed: %v", err)
		case <-time.After(100 * time.Millisecond):
		}

		require.NoError(t, os.WriteFile(releaseFile, nil, 0o600))

		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Fatal("Wait did not return after the release file appeared")
		}

		assert.Contains(t, logs.String(), "Released by rc-node")
	})

	t.Run("does not return before the signal even when released", func(t *testing.T) {
		t.Parallel()

		releaseFile := filepath.Join(t.TempDir(), "release")
		require.NoError(t, os.WriteFile(releaseFile, nil, 0o600))

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)

		go func() {
			done <- Wait(ctx, releaseFile, WithPollInterval(10*time.Millisecond), WithLogOutput(new(bytes.Buffer)))
		}()

		select {
		case err := <-done:
			t.Fatalf("Wait returned before the termination signal: %v", err)
		case <-time.After(50 * time.Millisecond):
		}

		cancel()

		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Fatal("Wait did not return after the signal with an existing release file")
		}
	})
}
