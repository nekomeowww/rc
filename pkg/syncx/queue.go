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

import "sync"

// Queue is a bounded, close-safe FIFO channel queue. Unlike a raw channel,
// Push and Pop deterministically reject operations after Close without panicking
// on concurrent senders.
type Queue[T any] struct {
	items  chan T
	closed chan struct{}
	once   sync.Once
}

// NewQueue creates a Queue with the given buffer capacity (defaults to 128 when <= 0).
func NewQueue[T any](capacity int) *Queue[T] {
	if capacity <= 0 {
		capacity = 128
	}

	return &Queue[T]{
		items:  make(chan T, capacity),
		closed: make(chan struct{}),
	}
}

// Push enqueues item, blocking if the queue is full. It returns false
// deterministically once Close has been called.
func (q *Queue[T]) Push(item T) bool {
	select {
	case <-q.closed:
		return false
	default:
	}

	select {
	case <-q.closed:
		return false
	case q.items <- item:
		return true
	}
}

// Pop dequeues the next item, blocking until one is available or Close is called.
func (q *Queue[T]) Pop() (T, bool) {
	var zero T

	select {
	case <-q.closed:
		return zero, false
	default:
	}

	select {
	case <-q.closed:
		return zero, false
	case item := <-q.items:
		return item, true
	}
}

// Close closes the queue idempotently and unblocks all waiting Push and Pop calls.
func (q *Queue[T]) Close() {
	q.once.Do(func() {
		close(q.closed)
	})
}
