//go:build !windows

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

package hotmountctrl

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nekomeowww/rc/internal/common/hotmount"
)

func TestConditionPatch(t *testing.T) {
	t.Parallel()

	earlier := metav1.NewTime(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	now := metav1.NewTime(earlier.Add(time.Hour))
	attached := corev1.PodCondition{
		Type:               corev1.PodConditionType(testMount().ConditionType()),
		Status:             corev1.ConditionTrue,
		Reason:             hotmount.ReasonAttached,
		Message:            "The mount is attached",
		LastTransitionTime: earlier,
	}
	ready := corev1.PodCondition{Type: corev1.PodReady, Status: corev1.ConditionTrue}

	t.Run("returns nil when nothing changes", func(t *testing.T) {
		t.Parallel()

		patch, failed := conditionPatch([]corev1.PodCondition{ready, attached}, []corev1.PodCondition{attached}, now)
		assert.Nil(t, patch)
		assert.Empty(t, failed)
	})

	t.Run("deletes hot-mount conditions not wanted and keeps others", func(t *testing.T) {
		t.Parallel()

		patch, _ := conditionPatch([]corev1.PodCondition{ready, attached}, nil, now)
		require.NotNil(t, patch)
		assert.JSONEq(t, `{"status":{"conditions":[{"type":"`+string(attached.Type)+`","$patch":"delete"}]}}`, string(patch))
	})

	t.Run("sets a changed condition and reports a new failure", func(t *testing.T) {
		t.Parallel()

		failedCondition := attached
		failedCondition.Status = corev1.ConditionFalse
		failedCondition.Reason = hotmount.ReasonFailed
		failedCondition.Message = "path component is a symlink"

		patch, failed := conditionPatch([]corev1.PodCondition{attached}, []corev1.PodCondition{failedCondition}, now)
		require.NotNil(t, patch)
		assert.Contains(t, string(patch), `"reason":"Failed"`)
		require.Len(t, failed, 1)
		assert.Equal(t, now, failed[0].LastTransitionTime, "a status change moves the transition time")
	})
}
