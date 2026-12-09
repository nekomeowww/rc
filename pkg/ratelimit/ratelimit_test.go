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

package ratelimit

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
)

func TestExtractClientIP(t *testing.T) {
	t.Parallel()

	const testIPv4 = "203.0.113.10"

	cases := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "IPv4 host and port",
			input: testIPv4 + ":12345",
			want:  testIPv4,
		},
		{
			name:  "IPv6 host and port",
			input: "[2001:db8::1]:443",
			want:  "2001:db8::1",
		},
		{
			name:  "bare IP without port",
			input: testIPv4,
			want:  testIPv4,
		},
		{
			name:  "empty host with port",
			input: ":8080",
			want:  ":8080",
		},
		{
			name:  "empty string",
			input: "",
			want:  "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, ExtractClientIP(tc.input))
		})
	}
}

func TestDefaultBandwidthBurst(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 0, DefaultBandwidthBurst(0))
	assert.Equal(t, 0, DefaultBandwidthBurst(-100))
	assert.Equal(t, 1, DefaultBandwidthBurst(1))
	assert.Equal(t, 1024, DefaultBandwidthBurst(1024))
	assert.Equal(t, 64*1024, DefaultBandwidthBurst(128*1024))
	assert.Equal(t, 256*1024, DefaultBandwidthBurst(1024*1024))
	assert.Equal(t, 4*1024*1024, DefaultBandwidthBurst(100*1024*1024))
}

func TestNewBandwidthLimiter(t *testing.T) {
	t.Parallel()

	assert.Nil(t, NewBandwidthLimiter(0))
	assert.Nil(t, NewBandwidthLimiter(-1))

	lim := NewBandwidthLimiter(1024 * 1024)
	require.NotNil(t, lim)
	assert.InDelta(t, float64(1024*1024), float64(lim.Limit()), 0.01)
	assert.Equal(t, 256*1024, lim.Burst())
}

type failingWriter struct {
	err error
}

func (f failingWriter) Write(_ []byte) (int, error) {
	return 0, f.err
}

func TestWrapThrottledWriter(t *testing.T) {
	t.Parallel()

	t.Run("returns original writer when limiter or writer is nil", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer
		assert.Equal(t, &buf, WrapThrottledWriter(t.Context(), &buf, nil))
		assert.Nil(t, WrapThrottledWriter(t.Context(), nil, NewBandwidthLimiter(1024)))
	})

	t.Run("paces multi-chunk writes without dropping bytes", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer

		// 1 MiB/s with 64 KiB burst on 256 KiB payload -> 192 KiB paced (~180ms).
		lim := rate.NewLimiter(rate.Limit(1024*1024), 64*1024)
		w := WrapThrottledWriter(t.Context(), &buf, lim)
		payload := bytes.Repeat([]byte("a"), 256*1024)

		start := time.Now()
		n, err := w.Write(payload)
		elapsed := time.Since(start)

		require.NoError(t, err)
		assert.Equal(t, len(payload), n)
		assert.Equal(t, payload, buf.Bytes())
		assert.GreaterOrEqual(t, elapsed, 120*time.Millisecond)
	})

	t.Run("honors context cancellation", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		var buf bytes.Buffer

		lim := rate.NewLimiter(rate.Limit(10), 10)
		// Drain initial burst so WaitN must wait on the canceled context.
		require.NoError(t, lim.WaitN(t.Context(), 10))

		w := WrapThrottledWriter(ctx, &buf, lim)
		_, err := w.Write([]byte("hello"))
		require.Error(t, err)
		assert.ErrorIs(t, err, context.Canceled)
	})

	t.Run("propagates underlying write error", func(t *testing.T) {
		t.Parallel()

		writeErr := errors.New("disk full")
		lim := rate.NewLimiter(rate.Limit(1024), 1024)
		w := WrapThrottledWriter(t.Context(), failingWriter{err: writeErr}, lim)

		_, err := w.Write([]byte("abc"))
		require.Error(t, err)
		assert.ErrorIs(t, err, writeErr)
	})
}
