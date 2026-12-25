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

package devices

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
)

func TestIdleDeadline(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 12, 18, 3, 0, 0, 0, time.UTC)
	runningSince := metav1.NewTime(start)

	t.Run("counts from the later of running since and last activity", func(t *testing.T) {
		t.Parallel()

		active := metav1.NewTime(start.Add(2 * time.Minute))

		deadline, ok := IdleDeadline(&runningSince, &active, 5*time.Minute, 0)
		require.True(t, ok)
		assert.Equal(t, start.Add(7*time.Minute), deadline)
	})

	t.Run("has no deadline while streams are active", func(t *testing.T) {
		t.Parallel()

		_, ok := IdleDeadline(&runningSince, nil, 5*time.Minute, 1)
		assert.False(t, ok)
	})

	t.Run("has no deadline when idle suspension is disabled", func(t *testing.T) {
		t.Parallel()

		_, ok := IdleDeadline(&runningSince, nil, 0, 0)
		assert.False(t, ok)
	})
}

func TestTrimGuestMessage(t *testing.T) {
	t.Parallel()

	t.Run("keeps a short message", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, "booting", TrimGuestMessage("booting"))
	})

	t.Run("keeps the tail of a long message, where the cause is", func(t *testing.T) {
		t.Parallel()

		msg := strings.Repeat("A", 40*1024) + "guest process exited: exit status 1"

		trimmed := TrimGuestMessage(msg)
		assert.LessOrEqual(t, len([]rune(trimmed)), MaxGuestMessageRunes)
		assert.True(t, strings.HasPrefix(trimmed, "..."))
		assert.True(t, strings.HasSuffix(trimmed, "guest process exited: exit status 1"))
	})
}

func TestDesiredState(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		spec devicesv1alpha1.DeviceDesiredState
		want devicesv1alpha1.DeviceDesiredState
	}{
		{name: "defaults an empty state to Running", spec: "", want: devicesv1alpha1.DeviceDesiredStateRunning},
		{name: "keeps Paused", spec: devicesv1alpha1.DeviceDesiredStatePaused, want: devicesv1alpha1.DeviceDesiredStatePaused},
		{name: "keeps Suspended", spec: devicesv1alpha1.DeviceDesiredStateSuspended, want: devicesv1alpha1.DeviceDesiredStateSuspended},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dev := &devicesv1alpha1.Device{Spec: devicesv1alpha1.DeviceSpec{DesiredState: tt.spec}}
			assert.Equal(t, tt.want, DesiredState(dev))
		})
	}
}
