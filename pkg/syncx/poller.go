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

package syncx

import (
	"context"
	"time"

	"golang.org/x/sync/singleflight"
)

// Poller coalesces concurrent readiness polling per key using singleflight so
// thundering-herd requests waiting for a waking resource share one poll loop.
type Poller[T any] struct {
	group singleflight.Group
}

// PollUntil invokes fetch immediately and, when isReady(val) is false and
// timeout > 0, polls every interval (coalesced by key) until isReady returns
// true, isTerminalErr(err) returns true, or timeout/ctx expires.
func (p *Poller[T]) PollUntil(
	ctx context.Context,
	key string,
	interval time.Duration,
	timeout time.Duration,
	fetch func(context.Context) (T, error),
	isReady func(T) bool,
	isTerminalErr func(error) bool,
) (T, error) {
	latest, err := fetch(ctx)
	if err != nil || isReady(latest) || timeout <= 0 {
		return latest, err
	}

	if interval <= 0 {
		interval = 200 * time.Millisecond
	}

	callerCtx, callerCancel := context.WithTimeout(ctx, timeout)
	defer callerCancel()

	ch := p.group.DoChan(key, func() (any, error) {
		waitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
		defer cancel()

		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		current := latest

		for {
			select {
			case <-waitCtx.Done():
				return current, nil
			case <-ticker.C:
				next, fetchErr := fetch(waitCtx)
				if fetchErr != nil {
					if isTerminalErr != nil && isTerminalErr(fetchErr) {
						var zero T
						return zero, fetchErr
					}

					continue
				}

				current = next

				if isReady(next) {
					return next, nil
				}
			}
		}
	})

	select {
	case <-callerCtx.Done():
		return latest, nil
	case res := <-ch:
		if res.Err != nil {
			var zero T
			return zero, res.Err
		}

		if resolved, ok := res.Val.(T); ok {
			return resolved, nil
		}

		return latest, nil
	}
}
