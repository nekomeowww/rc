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

package device

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/nekomeowww/rc/pkg/deviceproto"
)

// ActivityTracker records control API calls and active display stream viewers
// for idle-timeout suspension decisions.
type ActivityTracker struct {
	mu                 sync.RWMutex
	lastActivity       time.Time
	lastStreamActivity time.Time
	activeStreams      atomic.Int32
	now                func() time.Time
}

// NewActivityTracker initializes a tracker with the given clock (defaults to time.Now).
func NewActivityTracker(clock func() time.Time) *ActivityTracker {
	if clock == nil {
		clock = time.Now
	}

	return &ActivityTracker{
		lastActivity: clock(),
		now:          clock,
	}
}

// RecordAPI records a control API invocation.
func (a *ActivityTracker) RecordAPI() {
	a.mu.Lock()
	a.lastActivity = a.now()
	a.mu.Unlock()
}

// RecordStreamActivity records frame or input activity on an active display stream.
func (a *ActivityTracker) RecordStreamActivity() {
	t := a.now()
	a.mu.Lock()
	a.lastActivity = t
	a.lastStreamActivity = t
	a.mu.Unlock()
}

// BeginStream increments the active stream viewer count and returns an idempotent release callback.
func (a *ActivityTracker) BeginStream() func() {
	a.activeStreams.Add(1)
	a.RecordStreamActivity()

	var once sync.Once

	return func() {
		once.Do(func() {
			a.activeStreams.Add(-1)
			a.RecordStreamActivity()
		})
	}
}

// Snapshot returns the current activity report.
func (a *ActivityTracker) Snapshot() deviceproto.ActivityResponse {
	a.mu.RLock()
	lastAct := a.lastActivity
	lastStream := a.lastStreamActivity
	a.mu.RUnlock()

	resp := deviceproto.ActivityResponse{
		ActiveStreams: a.activeStreams.Load(),
	}

	if !lastAct.IsZero() {
		t := lastAct.UTC()
		resp.LastActivity = &t
	}

	if !lastStream.IsZero() {
		t := lastStream.UTC()
		resp.LastStreamActivity = &t
	}

	return resp
}
