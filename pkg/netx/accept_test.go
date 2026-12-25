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

package netx_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/nekomeowww/rc/pkg/netx"
)

func TestAcceptBackoff(t *testing.T) {
	t.Parallel()

	t.Run("doubles from 5ms and caps at 1s", func(t *testing.T) {
		t.Parallel()

		var b netx.AcceptBackoff

		got := make([]time.Duration, 0, 10)
		for range 10 {
			got = append(got, b.Next())
		}

		assert.Equal(t, []time.Duration{
			5 * time.Millisecond,
			10 * time.Millisecond,
			20 * time.Millisecond,
			40 * time.Millisecond,
			80 * time.Millisecond,
			160 * time.Millisecond,
			320 * time.Millisecond,
			640 * time.Millisecond,
			time.Second,
			time.Second,
		}, got)
	})

	t.Run("starts again at 5ms after Reset", func(t *testing.T) {
		t.Parallel()

		var b netx.AcceptBackoff

		b.Next()
		b.Next()
		b.Reset()

		assert.Equal(t, 5*time.Millisecond, b.Next())
	})
}

func TestSleep(t *testing.T) {
	t.Parallel()

	t.Run("reports true after the delay", func(t *testing.T) {
		t.Parallel()

		assert.True(t, netx.Sleep(t.Context(), time.Millisecond))
	})

	t.Run("reports false when the context ends first", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		assert.False(t, netx.Sleep(ctx, time.Hour))
	})
}
