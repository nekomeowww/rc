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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBroadcaster(t *testing.T) {
	t.Parallel()

	t.Run("fans out values to multiple subscribers", func(t *testing.T) {
		t.Parallel()

		b := NewBroadcaster[string](4)
		defer b.Close()

		ch1, unsub1 := b.Subscribe()
		defer unsub1()

		ch2, unsub2 := b.Subscribe()
		defer unsub2()

		b.Publish("first")
		b.Publish("second")

		assert.Equal(t, "first", <-ch1)
		assert.Equal(t, "second", <-ch1)
		assert.Equal(t, "first", <-ch2)
		assert.Equal(t, "second", <-ch2)
	})

	t.Run("drops messages for slow subscribers without blocking publishers", func(t *testing.T) {
		t.Parallel()

		b := NewBroadcaster[int](1)
		defer b.Close()

		slow, unsubSlow := b.Subscribe()
		defer unsubSlow()

		fast, unsubFast := b.Subscribe()
		defer unsubFast()

		b.Publish(1)
		b.Publish(2)
		b.Publish(3)

		assert.Equal(t, 1, <-slow)
		assert.Equal(t, 1, <-fast)
	})

	t.Run("unsubscribe closes only that subscriber and is idempotent", func(t *testing.T) {
		t.Parallel()

		b := NewBroadcaster[int](4)
		defer b.Close()

		ch1, unsub1 := b.Subscribe()

		ch2, unsub2 := b.Subscribe()
		defer unsub2()

		unsub1()
		unsub1() // idempotent

		_, ok := <-ch1
		assert.False(t, ok, "unsubscribed channel must be closed")

		b.Publish(42)
		assert.Equal(t, 42, <-ch2)
	})

	t.Run("close closes all subscribers and subsequent subscribes return closed channel", func(t *testing.T) {
		t.Parallel()

		b := NewBroadcaster[string](0) // uses default buffer size
		ch, unsub := b.Subscribe()

		b.Close()
		b.Close() // idempotent
		unsub()   // safe after Close

		_, ok := <-ch
		assert.False(t, ok)

		// Publish after Close is a safe no-op.
		b.Publish("after-close")

		afterCh, afterUnsub := b.Subscribe()
		afterUnsub()

		_, ok = <-afterCh
		assert.False(t, ok)
	})

	t.Run("concurrent publish subscribe unsubscribe and close are race-free", func(t *testing.T) {
		t.Parallel()

		b := NewBroadcaster[int](8)

		var wg sync.WaitGroup

		for i := range 8 {
			wg.Go(func() {
				for j := range 50 {
					b.Publish(i*100 + j)
				}
			})
		}

		for range 8 {
			wg.Go(func() {
				ch, unsub := b.Subscribe()
				defer unsub()

				for range 10 {
					_, ok := <-ch
					if !ok {
						return
					}
				}
			})
		}

		// Close mid-flight to verify close-safety under contention.
		b.Close()
		wg.Wait()

		ch, unsub := b.Subscribe()
		defer unsub()

		_, ok := <-ch
		require.False(t, ok)
	})
}
