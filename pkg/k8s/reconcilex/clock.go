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

package reconcilex

import (
	"time"

	"k8s.io/utils/clock"
)

// ClockOrReal returns clk when non-nil, or clock.RealClock{} otherwise.
func ClockOrReal(clk clock.PassiveClock) clock.PassiveClock {
	if clk != nil {
		return clk
	}

	return clock.RealClock{}
}

type dynamicClock struct {
	get func() clock.PassiveClock
}

func (c dynamicClock) Now() time.Time {
	return c.active().Now()
}

func (c dynamicClock) Since(ts time.Time) time.Duration {
	return c.active().Since(ts)
}

func (c dynamicClock) active() clock.PassiveClock {
	if c.get == nil {
		return clock.RealClock{}
	}

	return ClockOrReal(c.get())
}

// NewDynamicClock returns a PassiveClock that resolves its underlying clock on
// every call via get, falling back to clock.RealClock{} when get or its
// return value is nil.
func NewDynamicClock(get func() clock.PassiveClock) clock.PassiveClock {
	return dynamicClock{
		get: get,
	}
}
