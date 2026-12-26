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
	"strconv"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/clock"
)

const (
	// admissionRetryInitial and admissionRetryMax bound the wait between
	// creates the API server rejected. The wait doubles per rejection, so a
	// freed quota is picked up within a minute without hammering the server.
	admissionRetryInitial = 5 * time.Second
	admissionRetryMax     = time.Minute

	// AdmissionMessageLimit keeps the API server's explanation readable in a
	// Condition message; quota and Pod Security messages fit well within it.
	AdmissionMessageLimit = 1024
)

// IsAdmissionRejected reports whether a create failed because the API server
// refused the object on policy grounds rather than because of a transient or
// server fault. Forbidden covers ResourceQuota, LimitRange, Pod Security
// admission, and denials from admission webhooks and ValidatingAdmissionPolicy;
// Invalid covers webhooks and policies that report a denial as a validation
// failure, as well as field validation the controller cannot repair by itself.
// A Namespace that is terminating also answers Forbidden; it is not a policy
// decision and the reconciled object is about to be deleted with it.
func IsAdmissionRejected(err error) bool {
	if apierrors.HasStatusCause(err, corev1.NamespaceTerminatingCause) {
		return false
	}

	return apierrors.IsForbidden(err) || apierrors.IsInvalid(err)
}

// FormatAdmissionRejection names the rejected object and carries the API
// server's message, trimmed to AdmissionMessageLimit runes.
func FormatAdmissionRejection(subject string, err error) string {
	var raw string
	if err == nil {
		raw = subject + " was rejected by the API server"
	} else {
		raw = subject + " was rejected by the API server: " + err.Error()
	}

	message := []rune(raw)
	if len(message) > AdmissionMessageLimit {
		return string(message[:AdmissionMessageLimit-3]) + "..."
	}

	return string(message)
}

// FormatAdmissionRetryKey scopes a backoff to one subject of one owner
// generation, so a spec change retries at once instead of waiting.
func FormatAdmissionRetryKey(uid types.UID, generation int64, subject string) string {
	return string(uid) + "/" + strconv.FormatInt(generation, 10) + "/" + subject
}

type admissionRetryEntry struct {
	attempts int
	delay    time.Duration
	retryAt  time.Time
}

// AdmissionRetries tracks, per key, how long to wait before repeating a create
// the API server rejected. It lives in controller memory: a restarted
// controller retries at once, then backs off again. Its zero value is ready to
// use with clock.RealClock{} and the 5s to 1m bounds.
type AdmissionRetries struct {
	mu      sync.Mutex
	clk     clock.PassiveClock
	initial time.Duration
	max     time.Duration
	entries map[string]admissionRetryEntry
}

// AdmissionRetryOption configures an AdmissionRetries instance.
type AdmissionRetryOption func(*AdmissionRetries)

// WithAdmissionRetryClock sets the passive clock used for backoff timestamps.
// Passing nil falls back to clock.RealClock{}.
func WithAdmissionRetryClock(clk clock.PassiveClock) AdmissionRetryOption {
	return func(retries *AdmissionRetries) {
		retries.clk = clk
	}
}

// WithAdmissionRetryBounds sets the first wait and the cap the doubling stops
// at. A non-positive value keeps the default bound.
func WithAdmissionRetryBounds(initial, maxDelay time.Duration) AdmissionRetryOption {
	return func(retries *AdmissionRetries) {
		retries.initial = initial
		retries.max = maxDelay
	}
}

// NewAdmissionRetries returns an AdmissionRetries configured with opts.
// Without WithAdmissionRetryClock, it uses clock.RealClock{}.
func NewAdmissionRetries(opts ...AdmissionRetryOption) *AdmissionRetries {
	retries := &AdmissionRetries{}
	for _, opt := range opts {
		if opt != nil {
			opt(retries)
		}
	}

	return retries
}

// Pending returns the remaining wait when the last create for key was rejected
// recently. Reconciles triggered by unrelated events then do not repeat a
// create the API server has just refused.
func (retries *AdmissionRetries) Pending(key string) (time.Duration, bool) {
	retries.mu.Lock()
	defer retries.mu.Unlock()

	entry, found := retries.entries[key]
	if !found {
		return 0, false
	}

	remaining := entry.retryAt.Sub(retries.nowLocked())
	if remaining <= 0 {
		return 0, false
	}

	return remaining, true
}

// Attempts returns how many times Record was called for key since it was
// last cleared, or 0 when no series is running.
func (retries *AdmissionRetries) Attempts(key string) int {
	retries.mu.Lock()
	defer retries.mu.Unlock()

	return retries.entries[key].attempts
}

// Record doubles the wait for key, from the initial bound (5s by default) up
// to the cap (1m by default), and returns it. A rejection long after the
// previous retry starts a new series.
func (retries *AdmissionRetries) Record(key string) time.Duration {
	retries.mu.Lock()
	defer retries.mu.Unlock()

	now := retries.nowLocked()
	initial, maxDelay := retries.boundsLocked()

	if retries.entries == nil {
		retries.entries = make(map[string]admissionRetryEntry)
	}

	// Drop entries of deleted objects and superseded generations.
	for name, entry := range retries.entries {
		if now.Sub(entry.retryAt) > 2*maxDelay {
			delete(retries.entries, name)
		}
	}

	delay, attempts := initial, 1
	if entry, found := retries.entries[key]; found {
		delay, attempts = min(2*entry.delay, maxDelay), entry.attempts+1
	}

	retries.entries[key] = admissionRetryEntry{
		attempts: attempts,
		delay:    delay,
		retryAt:  now.Add(delay),
	}

	return delay
}

// Clear forgets key after a create succeeds.
func (retries *AdmissionRetries) Clear(key string) {
	retries.mu.Lock()
	defer retries.mu.Unlock()

	delete(retries.entries, key)
}

func (retries *AdmissionRetries) boundsLocked() (time.Duration, time.Duration) {
	initial, maxDelay := retries.initial, retries.max
	if initial <= 0 {
		initial = admissionRetryInitial
	}

	if maxDelay <= 0 {
		maxDelay = admissionRetryMax
	}

	return initial, max(initial, maxDelay)
}

func (retries *AdmissionRetries) nowLocked() time.Time {
	return ClockOrReal(retries.clk).Now()
}
