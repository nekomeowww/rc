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

// Package syncx provides reusable, race-tested concurrency primitives built on
// Go's standard library and golang.org/x/sync/singleflight: bounded semaphores,
// close-safe queues, and singleflight-coalesced readiness pollers.
package syncx

import (
	"context"
	"fmt"
)

// Semaphore is a channel-backed counting semaphore limiting concurrent slots.
type Semaphore struct {
	slots chan struct{}
}

// NewSemaphore creates a Semaphore with capacity limit (minimum 1).
func NewSemaphore(limit int) *Semaphore {
	if limit <= 0 {
		limit = 1
	}

	return &Semaphore{
		slots: make(chan struct{}, limit),
	}
}

// TryAcquire acquires one slot without blocking. It returns false when all
// slots are currently in use.
func (s *Semaphore) TryAcquire() bool {
	select {
	case s.slots <- struct{}{}:
		return true
	default:
		return false
	}
}

// Acquire blocks until a slot is acquired or ctx is cancelled.
func (s *Semaphore) Acquire(ctx context.Context) error {
	select {
	case <-ctx.Done():
		wrapErr := ctx.Err()
		if wrapErr != nil {
			return fmt.Errorf("err: %w", wrapErr)
		}

		return nil
	default:
	}

	select {
	case s.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		wrapErr := ctx.Err()
		if wrapErr != nil {
			return fmt.Errorf("err: %w", wrapErr)
		}

		return nil
	}
}

// Release returns one previously acquired slot.
func (s *Semaphore) Release() {
	<-s.slots
}

// Len returns the number of currently acquired slots.
func (s *Semaphore) Len() int {
	return len(s.slots)
}

// Cap returns the total slot capacity.
func (s *Semaphore) Cap() int {
	return cap(s.slots)
}
