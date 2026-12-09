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
	"time"

	"github.com/maypok86/otter/v2"
	"golang.org/x/time/rate"

	"github.com/nekomeowww/rc/pkg/ratelimit"
)

const (
	ipLimiterMaxEntries = 4096
	ipLimiterIdleTTL    = 5 * time.Minute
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

	ip := ratelimit.ExtractClientIP(remoteAddr)
	now := l.now()

	lim, ok := l.entries.GetIfPresent(ip)
	if !ok {
		lim = rate.NewLimiter(l.rps, l.burst)
		lim, _ = l.entries.SetIfAbsent(ip, lim)
	}

	return lim.AllowN(now, 1)
}
