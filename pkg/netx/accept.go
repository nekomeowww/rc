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

// Package netx holds small listener helpers shared by rc's network servers.
package netx

import (
	"context"
	"time"
)

// Source: https://github.com/golang/go/blob/go1.27.5/src/net/http/server.go#L3574-L3605
// Reference: net/http.Server.Serve retries a failed Accept after 5ms, doubles
// the delay on each further failure, and caps it at 1s.
// NOTICE: net/http retries only a Temporary net.Error and returns any other
// Accept error. rc servers retry every error but a closed listener, because a
// gateway or sidecar that returns stops serving for good.
const (
	minAcceptRetry = 5 * time.Millisecond
	maxAcceptRetry = time.Second
)

// AcceptBackoff is the delay before the next Accept after a failed one. The
// zero value is ready to use. It is not safe for concurrent use; each accept
// loop holds its own.
type AcceptBackoff struct {
	delay time.Duration
}

// Next returns the delay to wait after one more failed Accept: 5ms first,
// then twice the previous delay, at most 1s.
func (b *AcceptBackoff) Next() time.Duration {
	b.delay = min(max(2*b.delay, minAcceptRetry), maxAcceptRetry)

	return b.delay
}

// Reset starts the delay again at 5ms after a successful Accept.
func (b *AcceptBackoff) Reset() {
	b.delay = 0
}

// Sleep waits for d and reports true, or reports false when ctx ends first.
func Sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}
