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
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"
	clocktesting "k8s.io/utils/clock/testing"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

func TestIsAdmissionRejected(t *testing.T) {
	t.Parallel()

	podGR := schema.GroupResource{Resource: testPodsResource}

	t.Run("classifies Forbidden and Invalid as admission rejections", func(t *testing.T) {
		t.Parallel()

		forbiddenErr := apierrors.NewForbidden(podGR, "demo", errors.New("exceeded quota"))
		invalidErr := apierrors.NewInvalid(corev1.SchemeGroupVersion.WithKind("Pod").GroupKind(), "demo", field.ErrorList{
			field.Forbidden(field.NewPath("spec"), "disallowed"),
		})

		assert.True(t, reconcilex.IsAdmissionRejected(forbiddenErr))
		assert.True(t, reconcilex.IsAdmissionRejected(invalidErr))
	})

	t.Run("excludes terminating Namespace Forbidden and transient errors", func(t *testing.T) {
		t.Parallel()

		terminatingErr := apierrors.NewForbidden(podGR, "demo", errors.New("namespace is terminating"))
		terminatingErr.ErrStatus.Details = &metav1.StatusDetails{
			Causes: []metav1.StatusCause{
				{
					Type: corev1.NamespaceTerminatingCause,
				},
			},
		}

		assert.False(t, reconcilex.IsAdmissionRejected(terminatingErr))
		assert.False(t, reconcilex.IsAdmissionRejected(apierrors.NewInternalError(errors.New("apiserver down"))))
		assert.False(t, reconcilex.IsAdmissionRejected(apierrors.NewConflict(podGR, "demo", errors.New("conflict"))))
		assert.False(t, reconcilex.IsAdmissionRejected(errors.New("plain error")))
		assert.False(t, reconcilex.IsAdmissionRejected(nil))
	})
}

func TestFormatAdmissionRejection(t *testing.T) {
	t.Parallel()

	t.Run("formats normal rejection message", func(t *testing.T) {
		t.Parallel()

		msg := reconcilex.FormatAdmissionRejection("Runtime Pod", errors.New("exceeded quota"))
		assert.Equal(t, "Runtime Pod was rejected by the API server: exceeded quota", msg)
	})

	t.Run("trims long messages to AdmissionMessageLimit runes", func(t *testing.T) {
		t.Parallel()

		longDetail := strings.Repeat("é", reconcilex.AdmissionMessageLimit+50)
		msg := reconcilex.FormatAdmissionRejection("Runtime Pod", errors.New(longDetail))

		assert.Len(t, []rune(msg), reconcilex.AdmissionMessageLimit)
		assert.True(t, strings.HasSuffix(msg, "..."))
	})
}

func TestFormatAdmissionRetryKey(t *testing.T) {
	t.Parallel()

	key := reconcilex.FormatAdmissionRetryKey(types.UID("uid-1"), 7, "runtime-pod")
	assert.Equal(t, "uid-1/7/runtime-pod", key)
}

func TestAdmissionRetries(t *testing.T) {
	t.Parallel()

	t.Run("backs off exponentially up to max, clears, and resets after stale window", func(t *testing.T) {
		t.Parallel()

		start := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
		clk := clocktesting.NewFakePassiveClock(start)
		retries := reconcilex.NewAdmissionRetries(reconcilex.WithAdmissionRetryClock(clk))

		key := reconcilex.FormatAdmissionRetryKey("uid-1", 1, "runtime-pod")
		otherKey := reconcilex.FormatAdmissionRetryKey("uid-2", 1, "runtime-pod")

		remaining, active := retries.Pending(key)
		assert.False(t, active)
		assert.Zero(t, remaining)

		assert.Equal(t, 5*time.Second, retries.Record(key))

		remaining, active = retries.Pending(key)
		assert.True(t, active)
		assert.Equal(t, 5*time.Second, remaining)

		clk.SetTime(start.Add(2 * time.Second))

		remaining, active = retries.Pending(key)
		assert.True(t, active)
		assert.Equal(t, 3*time.Second, remaining)

		// Once elapsed, Pending returns false.
		clk.SetTime(start.Add(5 * time.Second))

		remaining, active = retries.Pending(key)
		assert.False(t, active)
		assert.Zero(t, remaining)

		// Subsequent rejections double up to 1 minute.
		assert.Equal(t, 10*time.Second, retries.Record(key))
		assert.Equal(t, 20*time.Second, retries.Record(key))
		assert.Equal(t, 40*time.Second, retries.Record(key))
		assert.Equal(t, time.Minute, retries.Record(key))
		assert.Equal(t, time.Minute, retries.Record(key))

		// Record another key, then advance past stale pruning threshold (> 2m after retryAt).
		assert.Equal(t, 5*time.Second, retries.Record(otherKey))
		clk.SetTime(clk.Now().Add(4 * time.Minute))

		// Recording again starts a fresh series from 5s and prunes stale entries.
		assert.Equal(t, 5*time.Second, retries.Record(key))

		// Clear removes active backoff.
		retries.Clear(key)
		_, active = retries.Pending(key)
		assert.False(t, active)
	})

	t.Run("uses configured bounds and counts attempts until cleared", func(t *testing.T) {
		t.Parallel()

		clk := clocktesting.NewFakePassiveClock(time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC))
		retries := reconcilex.NewAdmissionRetries(
			reconcilex.WithAdmissionRetryClock(clk),
			reconcilex.WithAdmissionRetryBounds(30*time.Second, 90*time.Second),
		)
		key := "uid-1/push"

		assert.Zero(t, retries.Attempts(key))
		assert.Equal(t, 30*time.Second, retries.Record(key))
		assert.Equal(t, time.Minute, retries.Record(key))
		assert.Equal(t, 90*time.Second, retries.Record(key))
		assert.Equal(t, 3, retries.Attempts(key))

		retries.Clear(key)
		assert.Zero(t, retries.Attempts(key))
	})

	t.Run("falls back to default bounds for non-positive values", func(t *testing.T) {
		t.Parallel()

		retries := reconcilex.NewAdmissionRetries(reconcilex.WithAdmissionRetryBounds(0, -1))
		assert.Equal(t, 5*time.Second, retries.Record("key"))
	})

	t.Run("zero value and default constructor are usable concurrently", func(t *testing.T) {
		t.Parallel()

		var zeroRetries reconcilex.AdmissionRetries

		key := "uid-zero/1/home"
		assert.Equal(t, 5*time.Second, zeroRetries.Record(key))

		remaining, active := zeroRetries.Pending(key)
		assert.True(t, active)
		assert.Positive(t, remaining)

		retries := reconcilex.NewAdmissionRetries(nil)

		// Concurrent access under -race.
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				retries.Record(key)
				retries.Pending(key)
				retries.Clear(key)
			})
		}

		wg.Wait()
	})
}
