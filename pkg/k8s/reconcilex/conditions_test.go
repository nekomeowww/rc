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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

func TestNewObservationFromCondition(t *testing.T) {
	t.Parallel()

	condition := func(status metav1.ConditionStatus) *metav1.Condition {
		return &metav1.Condition{
			Type:    "Outdated",
			Status:  status,
			Reason:  "SpecChanged",
			Message: "The spec changed",
		}
	}

	t.Run("maps True to healthy for TrueIsHealthy", func(t *testing.T) {
		t.Parallel()

		obs, ok := reconcilex.NewObservationFromCondition(condition(metav1.ConditionTrue), reconcilex.TrueIsHealthy)
		require.True(t, ok)
		assert.Equal(t, reconcilex.Healthy("SpecChanged", "The spec changed"), obs)
	})

	t.Run("maps False to unhealthy for TrueIsHealthy", func(t *testing.T) {
		t.Parallel()

		obs, ok := reconcilex.NewObservationFromCondition(condition(metav1.ConditionFalse), reconcilex.TrueIsHealthy)
		require.True(t, ok)
		assert.Equal(t, reconcilex.Unhealthy("SpecChanged", "The spec changed"), obs)
	})

	t.Run("maps False to healthy for FalseIsHealthy", func(t *testing.T) {
		t.Parallel()

		obs, ok := reconcilex.NewObservationFromCondition(condition(metav1.ConditionFalse), reconcilex.FalseIsHealthy)
		require.True(t, ok)
		assert.Equal(t, reconcilex.Healthy("SpecChanged", "The spec changed"), obs)
	})

	t.Run("maps True to unhealthy for FalseIsHealthy", func(t *testing.T) {
		t.Parallel()

		obs, ok := reconcilex.NewObservationFromCondition(condition(metav1.ConditionTrue), reconcilex.FalseIsHealthy)
		require.True(t, ok)
		assert.Equal(t, reconcilex.Unhealthy("SpecChanged", "The spec changed"), obs)
	})

	t.Run("keeps Unknown", func(t *testing.T) {
		t.Parallel()

		for _, polarity := range []reconcilex.Polarity{reconcilex.TrueIsHealthy, reconcilex.FalseIsHealthy} {
			obs, ok := reconcilex.NewObservationFromCondition(condition(metav1.ConditionUnknown), polarity)
			require.True(t, ok)
			assert.Equal(t, reconcilex.Unknown("SpecChanged", "The spec changed"), obs)
		}
	})

	t.Run("reports absent for nil", func(t *testing.T) {
		t.Parallel()

		obs, ok := reconcilex.NewObservationFromCondition(nil, reconcilex.TrueIsHealthy)
		assert.False(t, ok)
		assert.True(t, obs.IsZero())
	})

	t.Run("keeps reason and message", func(t *testing.T) {
		t.Parallel()

		obs, ok := reconcilex.NewObservationFromCondition(&metav1.Condition{
			Type:    "RuntimeReady",
			Status:  metav1.ConditionFalse,
			Reason:  "Starting",
			Message: "100% of the image is pulled",
		}, reconcilex.TrueIsHealthy)
		require.True(t, ok)
		assert.Equal(t, "Starting", obs.Reason())
		assert.Equal(t, "100% of the image is pulled", obs.Message(), "a message with a percent sign is not a format")
	})
}

func TestTrimConditionMessage(t *testing.T) {
	t.Parallel()

	t.Run("keeps messages within the limit", func(t *testing.T) {
		t.Parallel()

		exact := strings.Repeat("a", 1024)
		assert.Equal(t, exact, reconcilex.TrimConditionMessage(exact))
	})

	t.Run("trims messages over the limit with ellipsis", func(t *testing.T) {
		t.Parallel()

		long := strings.Repeat("b", 1500)
		trimmed := reconcilex.TrimConditionMessage(long)
		assert.Len(t, []rune(trimmed), 1024)
		assert.True(t, strings.HasSuffix(trimmed, "..."))
		assert.Equal(t, strings.Repeat("b", 1021)+"...", trimmed)
	})
}
