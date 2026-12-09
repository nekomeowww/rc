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
	"context"
	"errors"
	"fmt"
	"io"
	"net"

	"golang.org/x/time/rate"
)

const (
	minBandwidthBurst = 64 * 1024
	maxBandwidthBurst = 4 * 1024 * 1024
)

// ExtractClientIP returns the host portion of remoteAddr when it is a valid
// host:port pair with a non-empty host. Otherwise remoteAddr is returned
// unchanged.
func ExtractClientIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err == nil && host != "" {
		return host
	}

	return remoteAddr
}

// DefaultBandwidthBurst returns a bounded token-bucket burst size in bytes
// for bytesPerSec (25% of the rate clamped to [64 KiB, 4 MiB], capped at
// bytesPerSec, and at least 1 byte when bytesPerSec > 0). It returns 0 when
// bytesPerSec <= 0.
func DefaultBandwidthBurst(bytesPerSec int64) int {
	if bytesPerSec <= 0 {
		return 0
	}

	burst := min(max(int(bytesPerSec/4), minBandwidthBurst), maxBandwidthBurst)
	if int64(burst) > bytesPerSec {
		burst = int(bytesPerSec)
	}

	return max(burst, 1)
}

// NewBandwidthLimiter returns a token-bucket rate limiter configured for
// bytesPerSec with DefaultBandwidthBurst, or nil when bytesPerSec <= 0.
func NewBandwidthLimiter(bytesPerSec int64) *rate.Limiter {
	if bytesPerSec <= 0 {
		return nil
	}

	return rate.NewLimiter(rate.Limit(bytesPerSec), DefaultBandwidthBurst(bytesPerSec))
}

// ThrottledWriter wraps an io.Writer and paces writes through a token-bucket
// rate.Limiter, splitting writes larger than the limiter burst into chunks.
type ThrottledWriter struct {
	ctx     context.Context
	w       io.Writer
	limiter *rate.Limiter
}

// WrapThrottledWriter returns a ThrottledWriter pacing writes to w through
// limiter. If limiter or w is nil, w is returned unchanged.
func WrapThrottledWriter(ctx context.Context, w io.Writer, limiter *rate.Limiter) io.Writer {
	if limiter == nil || w == nil {
		return w
	}

	if ctx == nil {
		ctx = context.Background()
	}

	return &ThrottledWriter{
		ctx:     ctx,
		w:       w,
		limiter: limiter,
	}
}

// Write paces val through the configured rate limiter in chunks of at most
// limiter.Burst() bytes and writes each chunk to the underlying writer.
func (t *ThrottledWriter) Write(val []byte) (int, error) {
	burst := t.limiter.Burst()
	if burst <= 0 {
		return 0, errors.New("bandwidth limiter burst must be positive")
	}

	total := 0

	for len(val) > 0 {
		chunk := val
		if len(chunk) > burst {
			chunk = chunk[:burst]
		}

		err := t.limiter.WaitN(t.ctx, len(chunk))
		if err != nil {
			return total, fmt.Errorf("wait n: %w", err)
		}

		n, err := t.w.Write(chunk)

		total += n

		if err != nil {
			return total, fmt.Errorf("write: %w", err)
		}

		val = val[n:]
	}

	return total, nil
}
