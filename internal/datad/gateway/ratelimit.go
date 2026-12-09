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
	"sync"
	"time"

	"golang.org/x/time/rate"
)

const (
	ipLimiterMaxEntries = 4096
	ipLimiterIdleTTL    = 5 * time.Minute
	minBandwidthBurst   = 64 * 1024
	maxBandwidthBurst   = 4 * 1024 * 1024
)

type ipLimiterEntry struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

// ipRateLimiter enforces a bounded per-client-IP token bucket for incoming
// HTTP requests or SSH connection handshakes.
type ipRateLimiter struct {
	rps   rate.Limit
	burst int
	now   func() time.Time

	mu      sync.Mutex
	entries map[string]*ipLimiterEntry
}

func newIPRateLimiter(rps float64, burst int) *ipRateLimiter {
	if rps <= 0 {
		return nil
	}

	if burst <= 0 {
		burst = max(int(rps), 1)
	}

	return &ipRateLimiter{
		rps:     rate.Limit(rps),
		burst:   burst,
		now:     time.Now,
		entries: make(map[string]*ipLimiterEntry),
	}
}

func (l *ipRateLimiter) Allow(remoteAddr string) bool {
	if l == nil {
		return true
	}

	ip := extractClientIP(remoteAddr)
	now := l.now()

	l.mu.Lock()
	defer l.mu.Unlock()

	if entry, ok := l.entries[ip]; ok {
		entry.lastSeen = now
		return entry.limiter.AllowN(now, 1)
	}

	if len(l.entries) >= ipLimiterMaxEntries {
		cutoff := now.Add(-ipLimiterIdleTTL)
		for k, v := range l.entries {
			if v.lastSeen.Before(cutoff) {
				delete(l.entries, k)
			}
		}

		if len(l.entries) >= ipLimiterMaxEntries {
			clear(l.entries)
		}
	}

	lim := rate.NewLimiter(l.rps, l.burst)
	l.entries[ip] = &ipLimiterEntry{
		limiter:  lim,
		lastSeen: now,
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
