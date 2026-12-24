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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

func TestControllerValidate(t *testing.T) {
	t.Parallel()

	noop := func(*widgetPass) (reconcilex.Observation, error) { return reconcilex.Observation{}, nil }

	cases := []struct {
		name   string
		mutate func(c *widgetSpec)
		want   string
	}{
		{
			name: "rejects a condition without an owning phase",
			mutate: func(c *widgetSpec) {
				c.Phases = c.Phases[:2]
			},
			want: "condition Outdated has no owning phase",
		},
		{
			name: "rejects a condition with two owners",
			mutate: func(c *widgetSpec) {
				c.Phases = append(c.Phases, &reconcilex.Phase[*widgetPass]{Name: "Again", Owns: condOutdated, Observe: observeOutdated})
			},
			want: "phase Again: condition Outdated is already owned by phase Outdated",
		},
		{
			name: "rejects a need on an unknown condition",
			mutate: func(c *widgetSpec) {
				c.Phases[1].Needs = []string{"HomeReady"}
			},
			want: "phase PodReady: needs unknown condition HomeReady",
		},
		{
			name: "rejects a need owned by a later phase, which also rules out cycles",
			mutate: func(c *widgetSpec) {
				c.Phases[0].Needs = []string{condPodReady}
			},
			want: "phase ImageResolved: needs PodReady, which no earlier phase owns",
		},
		{
			name: "rejects a phase that owns an undeclared condition",
			mutate: func(c *widgetSpec) {
				c.Phases = append(c.Phases, &reconcilex.Phase[*widgetPass]{Owns: condReady, Observe: observeOutdated})
			},
			want: "phase Ready: owns undeclared condition Ready",
		},
		{
			name: "rejects an owning phase without an observe step",
			mutate: func(c *widgetSpec) {
				c.Phases[2].Observe = nil
			},
			want: "phase Outdated: owns Outdated but has no Observe step",
		},
		{
			name: "rejects a housekeeping phase without a name",
			mutate: func(c *widgetSpec) {
				c.Phases = append(c.Phases, &reconcilex.Phase[*widgetPass]{Act: noop})
			},
			want: "phase 3: set Owns or Name",
		},
		{
			name: "rejects WithFinalizer without a finalize function",
			mutate: func(c *widgetSpec) {
				c.Finalizer = "example.com/cleanup"
			},
			want: "WithFinalizer needs both a finalizer name and a finalize function",
		},
		{
			name: "rejects WithFinalizer without a finalizer name",
			mutate: func(c *widgetSpec) {
				c.Finalize = func(*reconcilex.Pass[*Widget]) (bool, error) { return true, nil }
			},
			want: "WithFinalizer needs both a finalizer name and a finalize function",
		},
		{
			name: "rejects a nil conditionsOf",
			mutate: func(c *widgetSpec) {
				c.ConditionsOf = nil
			},
			want: "conditionsOf is nil",
		},
		{
			name: "rejects a nil newState",
			mutate: func(c *widgetSpec) {
				c.NewState = nil
			},
			want: "newState is nil",
		},
		{
			name: "rejects declaring the derived Ready condition",
			mutate: func(c *widgetSpec) {
				c.Conditions.Types = append(c.Conditions.Types, &reconcilex.ConditionType{Name: condReady})
			},
			want: "condition set: Ready is derived and must not be declared",
		},
		{
			name: "rejects a nil condition set",
			mutate: func(c *widgetSpec) {
				c.Conditions = nil
			},
			want: "condition set is nil",
		},
		{
			name: "rejects a nil phase entry",
			mutate: func(c *widgetSpec) {
				c.Phases = append(c.Phases, nil)
			},
			want: "phase 3 is nil",
		},
		{
			name: "rejects a nil condition type entry",
			mutate: func(c *widgetSpec) {
				c.Conditions.Types = append(c.Conditions.Types, nil)
			},
			want: "condition set: condition type 3 is nil",
		},
	}

	t.Run("accepts the widget table", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, widgetController().build().Validate())
	})

	t.Run("rejects a zero Controller that NewController did not build", func(t *testing.T) {
		t.Parallel()

		zero := &reconcilex.Controller[*Widget, *widgetPass]{}
		require.ErrorContains(t, zero.Validate(), "build the Controller with NewController")
	})

	t.Run("rejects a nil Controller", func(t *testing.T) {
		t.Parallel()

		var ctl *reconcilex.Controller[*Widget, *widgetPass]
		require.ErrorContains(t, ctl.Validate(), "controller is nil; build it with NewController")

		_, err := reconcilex.New("widget", reconcilex.NewKube(nil), ctl)
		require.ErrorContains(t, err, "controller is nil")
	})

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// widgetController builds a new table on every call, so each case
			// owns the phases and the condition set it mutates.
			c := widgetController()
			tc.mutate(&c)

			err := c.build().Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)

			_, err = reconcilex.New("widget", reconcilex.NewKube(nil), c.build())
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestConditionSetDeriveReady(t *testing.T) {
	t.Parallel()

	cond := func(condType string, status metav1.ConditionStatus, reason string, generation int64) metav1.Condition {
		return metav1.Condition{
			Type:               condType,
			Status:             status,
			Reason:             reason,
			Message:            reason + " message",
			ObservedGeneration: generation,
		}
	}

	t.Run("is True when every counted condition is healthy and the pass completed", func(t *testing.T) {
		t.Parallel()

		ready := widgetConditions().DeriveReady([]metav1.Condition{
			cond(condImageResolved, metav1.ConditionTrue, reasonResolved, 2),
			cond(condPodReady, metav1.ConditionTrue, reasonPodRunning, 2),
		}, 2, true, nil)
		assert.Equal(t, metav1.ConditionTrue, ready.Status)
		assert.Equal(t, condReady, ready.Reason)
		assert.Equal(t, int64(2), ready.ObservedGeneration)
	})

	t.Run("copies the first counted condition that is not healthy", func(t *testing.T) {
		t.Parallel()

		ready := widgetConditions().DeriveReady([]metav1.Condition{
			cond(condPodReady, metav1.ConditionFalse, reasonPodPending, 1),
			cond(condImageResolved, metav1.ConditionFalse, reasonNoImage, 1),
		}, 1, true, nil)
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, reasonNoImage, ready.Reason)
		assert.Equal(t, reasonNoImage+" message", ready.Message)
	})

	t.Run("ignores an unhealthy condition that does not count toward Ready", func(t *testing.T) {
		t.Parallel()

		ready := widgetConditions().DeriveReady([]metav1.Condition{
			cond(condImageResolved, metav1.ConditionTrue, reasonResolved, 1),
			cond(condPodReady, metav1.ConditionTrue, reasonPodRunning, 1),
			cond(condOutdated, metav1.ConditionTrue, reasonImageMoved, 1),
		}, 1, true, nil)
		assert.Equal(t, metav1.ConditionTrue, ready.Status)
	})

	t.Run("counts a negative condition by its polarity", func(t *testing.T) {
		t.Parallel()

		set := &reconcilex.ConditionSet{
			Ready:       condReady,
			ReadyReason: condReady,
			Types: []*reconcilex.ConditionType{
				{Name: "Degraded", Polarity: reconcilex.FalseIsHealthy, CountsTowardReady: true},
			},
		}

		healthy := set.DeriveReady([]metav1.Condition{cond("Degraded", metav1.ConditionFalse, "AllGood", 1)}, 1, true, nil)
		assert.Equal(t, metav1.ConditionTrue, healthy.Status)

		degraded := set.DeriveReady([]metav1.Condition{cond("Degraded", metav1.ConditionTrue, "DiskFull", 1)}, 1, true, nil)
		assert.Equal(t, metav1.ConditionFalse, degraded.Status)
		assert.Equal(t, "DiskFull", degraded.Reason)
	})

	t.Run("is Unknown while a counted condition describes an older generation", func(t *testing.T) {
		t.Parallel()

		ready := widgetConditions().DeriveReady([]metav1.Condition{
			cond(condImageResolved, metav1.ConditionTrue, reasonResolved, 2),
			cond(condPodReady, metav1.ConditionTrue, reasonPodRunning, 1),
		}, 2, true, nil)
		assert.Equal(t, metav1.ConditionUnknown, ready.Status)
		assert.Equal(t, reconcilex.ReasonNotObserved, ready.Reason)
	})

	t.Run("is never True after a pass that did not finish", func(t *testing.T) {
		t.Parallel()

		ready := widgetConditions().DeriveReady([]metav1.Condition{
			cond(condImageResolved, metav1.ConditionTrue, reasonResolved, 1),
			cond(condPodReady, metav1.ConditionTrue, reasonPodRunning, 1),
		}, 1, false, assert.AnError)
		assert.Equal(t, metav1.ConditionUnknown, ready.Status)
		assert.Equal(t, reconcilex.ReasonReconcileError, ready.Reason)
		assert.Contains(t, ready.Message, assert.AnError.Error())
	})
}
