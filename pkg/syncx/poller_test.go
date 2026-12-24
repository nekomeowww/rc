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
