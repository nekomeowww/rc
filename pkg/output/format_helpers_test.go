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

package output

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestFormatAge(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.September, 3, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name      string
		timestamp time.Time
		want      string
	}{
		{
			name:      "returns dash for zero timestamp",
			timestamp: time.Time{},
			want:      "-",
		},
		{
			name:      "formats seconds",
			timestamp: now.Add(-5 * time.Second),
			want:      "5s",
		},
		{
			name:      "formats minutes",
			timestamp: now.Add(-3 * time.Minute),
			want:      "3m",
		},
		{
			name:      "formats sub-three-hour durations in minutes",
			timestamp: now.Add(-2 * time.Hour),
			want:      "120m",
		},
		{
			name:      "formats hours",
			timestamp: now.Add(-36 * time.Hour),
			want:      "36h",
		},
		{
			name:      "formats days",
			timestamp: now.Add(-4 * 24 * time.Hour),
			want:      "4d",
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, testCase.want, FormatAge(testCase.timestamp, now))
		})
	}
}

func TestPtrOrDash(t *testing.T) {
	t.Parallel()

	t.Run("returns dash for nil pointers", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, "-", PtrOrDash[int32](nil))
		assert.Equal(t, "-", PtrOrDash[string](nil))
		assert.Equal(t, "-", PtrOrDash[bool](nil))
	})

	t.Run("formats dereferenced scalar values", func(t *testing.T) {
		t.Parallel()

		exitCode := int32(0)
		nonZero := int32(137)
		label := "ready"
		enabled := true

		assert.Equal(t, "0", PtrOrDash(&exitCode))
		assert.Equal(t, "137", PtrOrDash(&nonZero))
		assert.Equal(t, "ready", PtrOrDash(&label))
		assert.Equal(t, "true", PtrOrDash(&enabled))
	})
}
