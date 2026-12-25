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

package reconcilex_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/utils/clock"
	clocktesting "k8s.io/utils/clock/testing"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

func TestClockOrReal(t *testing.T) {
	t.Parallel()

	t.Run("returns real clock when nil", func(t *testing.T) {
		t.Parallel()

		clk := reconcilex.ClockOrReal(nil)
		require.NotNil(t, clk)
		assert.False(t, clk.Now().IsZero())
	})

	t.Run("returns provided fake clock", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
		fakeClk := clocktesting.NewFakePassiveClock(now)

		clk := reconcilex.ClockOrReal(fakeClk)
		assert.Equal(t, now, clk.Now())
	})
}

func TestNewDynamicClock(t *testing.T) {
	t.Parallel()

	t.Run("falls back to real clock when getter or returned clock is nil", func(t *testing.T) {
		t.Parallel()

		nilGetterClk := reconcilex.NewDynamicClock(nil)
		assert.False(t, nilGetterClk.Now().IsZero())

		nilValueClk := reconcilex.NewDynamicClock(func() clock.PassiveClock {
			return nil
		})
		assert.False(t, nilValueClk.Now().IsZero())
		assert.GreaterOrEqual(t, nilValueClk.Since(nilValueClk.Now().Add(-time.Second)), time.Duration(0))
	})

	t.Run("tracks clock swapped after construction", func(t *testing.T) {
		t.Parallel()

		t1 := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
		t2 := t1.Add(30 * time.Second)

		var active clock.PassiveClock

		dyn := reconcilex.NewDynamicClock(func() clock.PassiveClock {
			return active
		})

		active = clocktesting.NewFakePassiveClock(t1)
		assert.Equal(t, t1, dyn.Now())

		active = clocktesting.NewFakePassiveClock(t2)
		assert.Equal(t, t2, dyn.Now())
		assert.Equal(t, 30*time.Second, dyn.Since(t1))
	})
}
