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
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSemaphore(t *testing.T) {
	t.Parallel()

	sem := NewSemaphore(2)
	assert.Equal(t, 2, sem.Cap())
	assert.Equal(t, 0, sem.Len())

	assert.True(t, sem.TryAcquire())
	assert.True(t, sem.TryAcquire())
	assert.False(t, sem.TryAcquire())
	assert.Equal(t, 2, sem.Len())

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	require.ErrorIs(t, sem.Acquire(ctx), context.DeadlineExceeded)

	sem.Release()
	require.NoError(t, sem.Acquire(context.Background()))
	sem.Release()
	sem.Release()
	assert.Equal(t, 0, sem.Len())
}

func TestQueuePushPopAndClose(t *testing.T) {
	t.Parallel()

	q := NewQueue[int](2)
	assert.True(t, q.Push(1))
	assert.True(t, q.Push(2))

	v, ok := q.Pop()
	assert.True(t, ok)
	assert.Equal(t, 1, v)

	q.Close()
	q.Close() // idempotent
	assert.False(t, q.Push(3))
	_, ok = q.Pop()
	assert.False(t, ok)
}

func TestPollerCoalescesConcurrentWaiters(t *testing.T) {
	t.Parallel()

	var (
		ready atomic.Bool
		calls atomic.Int32
		p     Poller[bool]
	)

	go func() {
		time.Sleep(60 * time.Millisecond)
		ready.Store(true)
	}()

	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			got, err := p.PollUntil(
				context.Background(),
				"ws-1",
				15*time.Millisecond,
				time.Second,
				func(_ context.Context) (bool, error) {
					calls.Add(1)
					return ready.Load(), nil
				},
				func(v bool) bool { return v },
				nil,
			)
			require.NoError(t, err)
			assert.True(t, got)
		})
	}

	wg.Wait()
	// Coalesced polling should execute far fewer polls than 5 independent loops.
	assert.Less(t, calls.Load(), int32(25))

	// Terminal error aborts immediately.
	errNotFound := errors.New("not found")

	var attempt atomic.Int32

	_, err := p.PollUntil(
		context.Background(),
		"ws-missing",
		10*time.Millisecond,
		time.Second,
		func(_ context.Context) (bool, error) {
			if attempt.Add(1) == 1 {
				return false, nil
			}

			return false, errNotFound
		},
		func(v bool) bool { return v },
		func(e error) bool { return errors.Is(e, errNotFound) },
	)
	require.ErrorIs(t, err, errNotFound)
}

func TestPollerCallerCancellationDoesNotAbortCoalescedWaiters(t *testing.T) {
	t.Parallel()

	type pollResult struct {
		ready bool
		err   error
	}

	var (
		ready atomic.Bool
		calls atomic.Int32
		p     Poller[bool]
	)

	ctxA, cancelA := context.WithCancel(context.Background())
	defer cancelA()

	resACh := make(chan pollResult, 1)

	go func() {
		got, err := p.PollUntil(
			ctxA,
			"ws-cancel-isolation",
			15*time.Millisecond,
			time.Second,
			func(_ context.Context) (bool, error) {
				calls.Add(1)
				return ready.Load(), nil
			},
			func(v bool) bool { return v },
			nil,
		)
		resACh <- pollResult{ready: got, err: err}
	}()

	// Wait until Caller A has started the singleflight poll loop (initial fetch + at least 1 ticker poll).
	require.Eventually(t, func() bool {
		return calls.Load() >= 2
	}, time.Second, 5*time.Millisecond)

	beforeB := calls.Load()
	resBCh := make(chan pollResult, 1)

	go func() {
		got, err := p.PollUntil(
			context.Background(),
			"ws-cancel-isolation",
			15*time.Millisecond,
			time.Second,
			func(_ context.Context) (bool, error) {
				calls.Add(1)
				return ready.Load(), nil
			},
			func(v bool) bool { return v },
			nil,
		)
		resBCh <- pollResult{ready: got, err: err}
	}()

	// Wait until Caller B has completed its initial fetch and coalesced on the shared flight.
	require.Eventually(t, func() bool {
		return calls.Load() >= beforeB+2
	}, time.Second, 5*time.Millisecond)

	// Cancel Caller A after ~30ms; Caller A must unblock immediately without aborting Caller B.
	cancelA()

	select {
	case resA := <-resACh:
		require.NoError(t, resA.err)
		assert.False(t, resA.ready)
	case <-time.After(500 * time.Millisecond):
		t.Fatal("cancelled Caller A did not return promptly")
	}

	// Flip the resource to Ready ~90ms after Caller A cancelled.
	time.Sleep(90 * time.Millisecond)
	ready.Store(true)

	select {
	case resB := <-resBCh:
		require.NoError(t, resB.err)
		assert.True(t, resB.ready, "Caller B must succeed when resource becomes Ready despite Caller A cancelling")
	case <-time.After(time.Second):
		t.Fatal("Caller B did not receive Ready result")
	}
}
