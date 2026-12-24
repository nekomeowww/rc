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

// TestControllerValidate builds each invalid Controller in the subtest that
// rejects it, so the table under test is the one on the screen.
func TestControllerValidate(t *testing.T) {
	t.Parallel()

	// imageSet declares the one condition ImageResolved.
	imageSet := func() *reconcilex.ConditionSet {
		return &reconcilex.ConditionSet{
			Ready:       condReady,
			ReadyReason: condReady,
			Types:       []*reconcilex.ConditionType{{Name: condImageResolved, CountsTowardReady: true}},
		}
	}
	resolveImage := func() *reconcilex.Phase[*widgetPass] {
		return &reconcilex.Phase[*widgetPass]{Owns: condImageResolved, Observe: observeImage}
	}
	noop := func(*widgetPass) (reconcilex.Observation, error) { return reconcilex.Observation{}, nil }
	validate := func(conditions *reconcilex.ConditionSet, phases ...*reconcilex.Phase[*widgetPass]) error {
		return reconcilex.NewController(conditions, widgetConditionsOf, newWidgetPass, phases).Validate()
	}

	t.Run("accepts the widget table", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, newWidgetController(widgetPhases()).Validate())
	})

	t.Run("condition set", func(t *testing.T) {
		t.Parallel()

		t.Run("rejects a nil set", func(t *testing.T) {
			t.Parallel()

			require.ErrorContains(t, validate(nil, resolveImage()), "condition set is nil")
		})

		t.Run("rejects an empty Ready type and reason", func(t *testing.T) {
			t.Parallel()

			set := imageSet()
			set.Ready = ""
			set.ReadyReason = ""

			err := validate(set, resolveImage())
			require.ErrorContains(t, err, "condition set: Ready type is empty")
			assert.ErrorContains(t, err, "condition set: ReadyReason is empty")
		})

		t.Run("rejects declaring the derived Ready condition", func(t *testing.T) {
			t.Parallel()

			set := imageSet()
			set.Types = append(set.Types, &reconcilex.ConditionType{Name: condReady})

			require.ErrorContains(t, validate(set, resolveImage()), "condition set: Ready is derived and must not be declared")
		})

		t.Run("rejects a type declared twice or with an unknown polarity", func(t *testing.T) {
			t.Parallel()

			set := imageSet()
			set.Types = append(set.Types, &reconcilex.ConditionType{Name: condImageResolved, Polarity: 7})

			err := validate(set, resolveImage())
			require.ErrorContains(t, err, "condition set: ImageResolved is declared twice")
			assert.ErrorContains(t, err, "condition set: ImageResolved has an unknown polarity 7")
		})

		t.Run("rejects a nil type entry", func(t *testing.T) {
			t.Parallel()

			set := imageSet()
			set.Types = append(set.Types, nil)

			require.ErrorContains(t, validate(set, resolveImage()), "condition set: condition type 1 is nil")
		})

		t.Run("rejects retaining Ready or a declared condition", func(t *testing.T) {
			t.Parallel()

			set := imageSet()
			set.Retained = []string{condImageResolved, condReady}

			err := validate(set, resolveImage())
			require.ErrorContains(t, err, "condition set: ImageResolved is declared and retained")
			assert.ErrorContains(t, err, "condition set: Ready is derived and must not be retained")
		})
	})

	t.Run("phase table", func(t *testing.T) {
		t.Parallel()

		t.Run("rejects a condition without an owning phase", func(t *testing.T) {
			t.Parallel()

			set := imageSet()
			set.Types = append(set.Types, &reconcilex.ConditionType{Name: condPodReady})

			require.ErrorContains(t, validate(set, resolveImage()), "condition PodReady has no owning phase")
		})

		t.Run("rejects a condition with two owners", func(t *testing.T) {
			t.Parallel()

			again := &reconcilex.Phase[*widgetPass]{Name: "Again", Owns: condImageResolved, Observe: observeImage}

			require.ErrorContains(t, validate(imageSet(), resolveImage(), again),
				"phase Again: condition ImageResolved is already owned by phase ImageResolved")
		})

		t.Run("rejects a phase name used twice", func(t *testing.T) {
			t.Parallel()

			prune := &reconcilex.Phase[*widgetPass]{Name: "Prune", Act: noop}

			require.ErrorContains(t, validate(imageSet(), resolveImage(), prune, prune), "phase Prune: name is used twice")
		})

		t.Run("rejects a need on an unknown condition", func(t *testing.T) {
			t.Parallel()

			phase := resolveImage()
			phase.Needs = []string{"HomeReady"}

			require.ErrorContains(t, validate(imageSet(), phase), "phase ImageResolved: needs unknown condition HomeReady")
		})

		t.Run("rejects a need owned by a later phase, which also rules out cycles", func(t *testing.T) {
			t.Parallel()

			set := imageSet()
			set.Types = append(set.Types, &reconcilex.ConditionType{Name: condPodReady})
			image := resolveImage()
			image.Needs = []string{condPodReady}
			pod := &reconcilex.Phase[*widgetPass]{Owns: condPodReady, Observe: observePod}

			require.ErrorContains(t, validate(set, image, pod), "phase ImageResolved: needs PodReady, which no earlier phase owns")
		})

		t.Run("rejects a phase that owns an undeclared condition", func(t *testing.T) {
			t.Parallel()

			outdated := &reconcilex.Phase[*widgetPass]{Owns: condOutdated, Observe: observeOutdated}

			require.ErrorContains(t, validate(imageSet(), resolveImage(), outdated), "phase Outdated: owns undeclared condition Outdated")
		})

		t.Run("rejects an owning phase without an Observe step", func(t *testing.T) {
			t.Parallel()

			phase := &reconcilex.Phase[*widgetPass]{Owns: condImageResolved}

			require.ErrorContains(t, validate(imageSet(), phase), "phase ImageResolved: owns ImageResolved but has no Observe step")
		})

		t.Run("rejects a housekeeping phase without a name", func(t *testing.T) {
			t.Parallel()

			unnamed := &reconcilex.Phase[*widgetPass]{Act: noop}

			require.ErrorContains(t, validate(imageSet(), resolveImage(), unnamed), "phase 1: set Owns or Name")
		})

		t.Run("rejects a nil phase entry", func(t *testing.T) {
			t.Parallel()

			require.ErrorContains(t, validate(imageSet(), resolveImage(), nil), "phase 1 is nil")
		})
	})

	t.Run("required parts", func(t *testing.T) {
		t.Parallel()

		phases := []*reconcilex.Phase[*widgetPass]{resolveImage()}

		t.Run("rejects a nil conditionsOf", func(t *testing.T) {
			t.Parallel()

			ctl := reconcilex.NewController(imageSet(), nil, newWidgetPass, phases)

			require.ErrorContains(t, ctl.Validate(), "conditionsOf is nil")
		})

		t.Run("rejects a nil newState", func(t *testing.T) {
			t.Parallel()

			ctl := reconcilex.NewController[*Widget, *widgetPass](imageSet(), widgetConditionsOf, nil, phases)

			require.ErrorContains(t, ctl.Validate(), "newState is nil")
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
	})

	t.Run("options", func(t *testing.T) {
		t.Parallel()

		const want = "WithFinalizer needs both a finalizer name and a finalize function"

		phases := []*reconcilex.Phase[*widgetPass]{resolveImage()}

		t.Run("rejects WithFinalizer without a finalize function", func(t *testing.T) {
			t.Parallel()

			ctl := reconcilex.NewController(imageSet(), widgetConditionsOf, newWidgetPass, phases,
				reconcilex.WithFinalizer[*Widget]("example.com/cleanup", nil),
			)

			require.ErrorContains(t, ctl.Validate(), want)
		})

		t.Run("rejects WithFinalizer without a finalizer name", func(t *testing.T) {
			t.Parallel()

			ctl := reconcilex.NewController(imageSet(), widgetConditionsOf, newWidgetPass, phases,
				reconcilex.WithFinalizer("", func(*reconcilex.Pass[*Widget]) (bool, error) { return true, nil }),
			)

			require.ErrorContains(t, ctl.Validate(), want)
		})
	})

	t.Run("New reports the Validate error with the controller name", func(t *testing.T) {
		t.Parallel()

		phase := resolveImage()
		phase.Needs = []string{"HomeReady"}
		ctl := reconcilex.NewController(imageSet(), widgetConditionsOf, newWidgetPass, []*reconcilex.Phase[*widgetPass]{phase})

		_, err := reconcilex.New("widget", reconcilex.NewKube(nil), ctl)
		require.ErrorContains(t, err, "controller widget: phase ImageResolved: needs unknown condition HomeReady")
	})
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

	// Every row derives Ready from the widget condition set, in which
	// ImageResolved and PodReady count toward Ready and Outdated does not.
	cases := []struct {
		name        string
		conds       []metav1.Condition
		generation  int64
		complete    bool
		passErr     error
		wantStatus  metav1.ConditionStatus
		wantReason  string
		wantMessage string
	}{
		{
			name: "is True when every counted condition is healthy and the pass completed",
			conds: []metav1.Condition{
				cond(condImageResolved, metav1.ConditionTrue, reasonResolved, 2),
				cond(condPodReady, metav1.ConditionTrue, reasonPodRunning, 2),
			},
			generation: 2,
			complete:   true,
			wantStatus: metav1.ConditionTrue,
			wantReason: condReady,
		},
		{
			name: "is Unknown while a counted condition is missing",
			conds: []metav1.Condition{
				cond(condImageResolved, metav1.ConditionTrue, reasonResolved, 1),
			},
			generation:  1,
			complete:    true,
			wantStatus:  metav1.ConditionUnknown,
			wantReason:  reconcilex.ReasonNotObserved,
			wantMessage: "Condition PodReady has not been observed",
		},
		{
			name: "copies the first counted condition that is not healthy, in declaration order",
			conds: []metav1.Condition{
				cond(condPodReady, metav1.ConditionFalse, reasonPodPending, 1),
				cond(condImageResolved, metav1.ConditionFalse, reasonNoImage, 1),
			},
			generation:  1,
			complete:    true,
			wantStatus:  metav1.ConditionFalse,
			wantReason:  reasonNoImage,
			wantMessage: reasonNoImage + " message",
		},
		{
			name: "is Unknown when the first counted condition that is not healthy is Unknown",
			conds: []metav1.Condition{
				cond(condImageResolved, metav1.ConditionTrue, reasonResolved, 1),
				cond(condPodReady, metav1.ConditionUnknown, reasonPodPending, 1),
			},
			generation:  1,
			complete:    true,
			wantStatus:  metav1.ConditionUnknown,
			wantReason:  reasonPodPending,
			wantMessage: reasonPodPending + " message",
		},
		{
			name: "ignores an unhealthy condition that does not count toward Ready",
			conds: []metav1.Condition{
				cond(condImageResolved, metav1.ConditionTrue, reasonResolved, 1),
				cond(condPodReady, metav1.ConditionTrue, reasonPodRunning, 1),
				cond(condOutdated, metav1.ConditionTrue, reasonImageMoved, 1),
			},
			generation: 1,
			complete:   true,
			wantStatus: metav1.ConditionTrue,
			wantReason: condReady,
		},
		{
			name: "is Unknown while a counted condition describes an older generation",
			conds: []metav1.Condition{
				cond(condImageResolved, metav1.ConditionTrue, reasonResolved, 2),
				cond(condPodReady, metav1.ConditionTrue, reasonPodRunning, 1),
			},
			generation:  2,
			complete:    true,
			wantStatus:  metav1.ConditionUnknown,
			wantReason:  reconcilex.ReasonNotObserved,
			wantMessage: "Condition PodReady has not observed generation 2",
		},
		{
			name: "is never True after a pass that did not finish",
			conds: []metav1.Condition{
				cond(condImageResolved, metav1.ConditionTrue, reasonResolved, 1),
				cond(condPodReady, metav1.ConditionTrue, reasonPodRunning, 1),
			},
			generation:  1,
			complete:    false,
			passErr:     assert.AnError,
			wantStatus:  metav1.ConditionUnknown,
			wantReason:  reconcilex.ReasonReconcileError,
			wantMessage: "The last pass did not finish: " + assert.AnError.Error(),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ready := widgetConditions().DeriveReady(tc.conds, tc.generation, tc.complete, tc.passErr)

			assert.Equal(t, condReady, ready.Type)
			assert.Equal(t, tc.wantStatus, ready.Status)
			assert.Equal(t, tc.wantReason, ready.Reason)
			assert.Equal(t, tc.wantMessage, ready.Message)
			assert.Equal(t, tc.generation, ready.ObservedGeneration)
		})
	}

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
}
