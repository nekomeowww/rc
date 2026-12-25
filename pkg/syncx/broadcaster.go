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
	"sync"

	"golang.org/x/exp/collection/set"
)

const defaultBroadcasterBufferSize = 64

// Broadcaster fans out published values to all active subscribers without
// blocking publishers. Slow subscribers whose buffers are full drop messages
// rather than stalling other subscribers or publishers.
type Broadcaster[T any] struct {
	mu          sync.RWMutex
	bufferSize  int
	subscribers set.Set[chan T]
	closed      bool
}

// NewBroadcaster creates a Broadcaster whose subscriber channels each have
// bufferSize capacity (defaults to 64 when <= 0).
func NewBroadcaster[T any](bufferSize int) *Broadcaster[T] {
	if bufferSize <= 0 {
		bufferSize = defaultBroadcasterBufferSize
	}

	return &Broadcaster[T]{
		bufferSize:  bufferSize,
		subscribers: make(set.Set[chan T]),
	}
}

// Subscribe registers a new subscriber channel and returns it together with an
// idempotent unsubscribe function. If the broadcaster is already closed, the
// returned channel is already closed and the unsubscribe function is a no-op.
func (b *Broadcaster[T]) Subscribe() (<-chan T, func()) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		ch := make(chan T)
		close(ch)

		return ch, func() {}
	}

	ch := make(chan T, b.bufferSize)
	b.subscribers.Insert(ch)

	var once sync.Once

	unsubscribe := func() {
		once.Do(func() {
			b.mu.Lock()
			defer b.mu.Unlock()

			if b.subscribers.Contains(ch) {
				b.subscribers.Delete(ch)
				close(ch)
			}
		})
	}

	return ch, unsubscribe
}

// Publish delivers v to all currently subscribed channels without blocking.
// Subscribers with full buffers drop v. Publish is a no-op after Close.
func (b *Broadcaster[T]) Publish(v T) {
	b.mu.RLock()
	defer b.mu.RUnlock()

	if b.closed {
		return
	}

	for ch := range b.subscribers {
		select {
		case ch <- v:
		default:
		}
	}
}

// Close closes the broadcaster idempotently and closes all active subscriber
// channels.
func (b *Broadcaster[T]) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		return
	}

	b.closed = true

	for ch := range b.subscribers {
		close(ch)
	}

	clear(b.subscribers)
}
