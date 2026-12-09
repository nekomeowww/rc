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

package gateway

import (
	"context"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/maypok86/otter/v2"
	"golang.org/x/time/rate"
)

const (
	ipLimiterMaxEntries = 4096
	ipLimiterIdleTTL    = 5 * time.Minute
	minBandwidthBurst   = 64 * 1024
	maxBandwidthBurst   = 4 * 1024 * 1024
)

// funcClock adapts a testable now func() time.Time to otter.Clock without
// spawning background cleanup goroutines (Tick returns nil so expiration runs
// lazily on reads/writes and CleanUp).
type funcClock struct {
	now func() time.Time
}

func (c funcClock) NowNano() int64 {
	return c.now().UnixNano()
}

func (c funcClock) Tick(_ time.Duration) <-chan time.Time {
	return nil
}

// ipRateLimiter enforces a bounded per-client-IP token bucket for incoming
// HTTP requests or SSH connection handshakes.
type ipRateLimiter struct {
	rps     rate.Limit
	burst   int
	now     func() time.Time
	entries *otter.Cache[string, *rate.Limiter]
}

func newIPRateLimiter(rps float64, burst int) *ipRateLimiter {
	if rps <= 0 {
		return nil
	}

	if burst <= 0 {
		burst = max(int(rps), 1)
	}

	limiter := &ipRateLimiter{
		rps:   rate.Limit(rps),
		burst: burst,
		now:   time.Now,
	}
	limiter.entries = otter.Must(&otter.Options[string, *rate.Limiter]{
		MaximumSize:      ipLimiterMaxEntries,
		ExpiryCalculator: otter.ExpiryAccessing[string, *rate.Limiter](ipLimiterIdleTTL),
		Clock: funcClock{
			now: func() time.Time {
				return limiter.now()
			},
		},
	})

	return limiter
}

func (l *ipRateLimiter) Allow(remoteAddr string) bool {
	if l == nil {
		return true
	}

	ip := extractClientIP(remoteAddr)
	now := l.now()

	lim, ok := l.entries.GetIfPresent(ip)
	if !ok {
		lim = rate.NewLimiter(l.rps, l.burst)
		lim, _ = l.entries.SetIfAbsent(ip, lim)
	}

	return lim.AllowN(now, 1)
}

func extractClientIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err == nil && host != "" {
		return host
	}

	return remoteAddr
}

func newBandwidthLimiter(bytesPerSec int64) *rate.Limiter {
	if bytesPerSec <= 0 {
		return nil
	}

	burst := min(max(int(bytesPerSec/4), minBandwidthBurst), maxBandwidthBurst)
	if int64(burst) > bytesPerSec {
		burst = int(bytesPerSec)
	}

	burst = max(burst, 1)

	return rate.NewLimiter(rate.Limit(bytesPerSec), burst)
}

type throttledWriter struct {
	ctx     context.Context
	w       io.Writer
	limiter *rate.Limiter
}

func wrapThrottledWriter(ctx context.Context, w io.Writer, limiter *rate.Limiter) io.Writer {
	if limiter == nil || w == nil {
		return w
	}

	return &throttledWriter{
		ctx:     ctx,
		w:       w,
		limiter: limiter,
	}
}

func (t *throttledWriter) Write(val []byte) (int, error) {
	burst := t.limiter.Burst()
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
