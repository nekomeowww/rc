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
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// TestControllerValidate builds each invalid Controller in the subtest that
// rejects it, so the table under test is the one on the screen.
const phasePrune = "Prune"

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
		return &reconcilex.Phase[*widgetPass]{Owns: condImageResolved, Handler: reconcilex.ObserveFunc[*widgetPass](observeImage)}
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

		t.Run("panics on a nil set", func(t *testing.T) {
			t.Parallel()

			require.Panics(t, func() { _ = validate(nil, resolveImage()) })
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

		t.Run("panics on a nil type entry", func(t *testing.T) {
			t.Parallel()

			set := imageSet()
			set.Types = append(set.Types, nil)

			require.Panics(t, func() { _ = validate(set, resolveImage()) })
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

			again := &reconcilex.Phase[*widgetPass]{Name: "Again", Owns: condImageResolved, Handler: reconcilex.ObserveFunc[*widgetPass](observeImage)}

			require.ErrorContains(t, validate(imageSet(), resolveImage(), again),
				"phase Again: condition ImageResolved is already owned by phase ImageResolved")
		})

		t.Run("rejects a phase name used twice", func(t *testing.T) {
			t.Parallel()

			prune := &reconcilex.Phase[*widgetPass]{Name: phasePrune, Handler: reconcilex.ActFunc[*widgetPass](noop)}

			require.ErrorContains(t, validate(imageSet(), resolveImage(), prune, prune), "phase "+phasePrune+": name is used twice")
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
			pod := &reconcilex.Phase[*widgetPass]{Owns: condPodReady, Handler: reconcilex.ObserveFunc[*widgetPass](observePod)}

			require.ErrorContains(t, validate(set, image, pod), "phase ImageResolved: needs PodReady, which no earlier phase owns")
		})

		t.Run("rejects After that names a later phase", func(t *testing.T) {
			t.Parallel()

			image := resolveImage()
			image.After = []string{phasePrune}
			prune := &reconcilex.Phase[*widgetPass]{Name: phasePrune, Handler: reconcilex.ActFunc[*widgetPass](noop)}

			require.ErrorContains(t, validate(imageSet(), image, prune), "phase ImageResolved: runs after Prune, which is a later phase")
		})

		t.Run("rejects After that names an unknown phase", func(t *testing.T) {
			t.Parallel()

			prune := &reconcilex.Phase[*widgetPass]{Name: phasePrune, After: []string{"Recycle"}, Handler: reconcilex.ActFunc[*widgetPass](noop)}

			require.ErrorContains(t, validate(imageSet(), resolveImage(), prune), "phase Prune: runs after unknown phase Recycle")
		})

		t.Run("rejects After that names its own phase", func(t *testing.T) {
			t.Parallel()

			prune := &reconcilex.Phase[*widgetPass]{Name: phasePrune, After: []string{phasePrune}, Handler: reconcilex.ActFunc[*widgetPass](noop)}

			require.ErrorContains(t, validate(imageSet(), resolveImage(), prune), "phase Prune: runs after its own phase")
		})

		t.Run("rejects After that names a phase twice", func(t *testing.T) {
			t.Parallel()

			prune := &reconcilex.Phase[*widgetPass]{
				Name:    phasePrune,
				After:   []string{condImageResolved, condImageResolved},
				Handler: reconcilex.ActFunc[*widgetPass](noop),
			}

			require.ErrorContains(t, validate(imageSet(), resolveImage(), prune), "phase Prune: runs after ImageResolved twice")
		})

		t.Run("accepts After that names an earlier housekeeping phase", func(t *testing.T) {
			t.Parallel()

			prune := &reconcilex.Phase[*widgetPass]{Name: phasePrune, Handler: reconcilex.ActFunc[*widgetPass](noop)}
			image := resolveImage()
			image.After = []string{phasePrune}

			require.NoError(t, validate(imageSet(), prune, image))
		})

		t.Run("accepts After that names a condition phase by its Owns", func(t *testing.T) {
			t.Parallel()

			prune := &reconcilex.Phase[*widgetPass]{Name: phasePrune, After: []string{condImageResolved}, Handler: reconcilex.ActFunc[*widgetPass](noop)}

			require.NoError(t, validate(imageSet(), resolveImage(), prune))
		})

		t.Run("rejects a phase that owns an undeclared condition", func(t *testing.T) {
			t.Parallel()

			outdated := &reconcilex.Phase[*widgetPass]{Owns: condOutdated, Handler: reconcilex.ObserveFunc[*widgetPass](observeOutdated)}

			require.ErrorContains(t, validate(imageSet(), resolveImage(), outdated), "phase Outdated: owns undeclared condition Outdated")
		})

		t.Run("rejects a phase without a Handler", func(t *testing.T) {
			t.Parallel()

			phase := &reconcilex.Phase[*widgetPass]{Owns: condImageResolved}

			require.ErrorContains(t, validate(imageSet(), phase), "phase ImageResolved: has no Handler")
		})

		// ROOT CAUSE:
		//
		// validatePhase checked only phase.Handler == nil. A nil
		// ObserveFunc or ActFunc stored in the Handler interface is not a
		// nil interface, so the step assertions succeeded and Validate
		// accepted the table; the first pass then panicked calling the nil
		// func. The function fields before the Handler API rejected a nil
		// step at startup.
		//
		// validatePhase now rejects a Handler that holds a nil func or a nil
		// pointer.
		t.Run("rejects a Handler that holds a nil value", func(t *testing.T) {
			t.Parallel()

			observe := &reconcilex.Phase[*widgetPass]{Owns: condImageResolved, Handler: reconcilex.ObserveFunc[*widgetPass](nil)}
			require.ErrorContains(t, validate(imageSet(), observe), "phase ImageResolved: its Handler is a nil reconcilex.ObserveFunc")

			act := &reconcilex.Phase[*widgetPass]{Name: phasePrune, Handler: reconcilex.ActFunc[*widgetPass](nil)}
			require.ErrorContains(t, validate(imageSet(), resolveImage(), act), "phase "+phasePrune+": its Handler is a nil reconcilex.ActFunc")

			var handler *nilHandler

			pointer := &reconcilex.Phase[*widgetPass]{Owns: condImageResolved, Handler: handler}
			require.ErrorContains(t, validate(imageSet(), pointer), "phase ImageResolved: its Handler is a nil *reconcilex_test.nilHandler")
		})

		t.Run("rejects an owning phase whose Handler has no Observe step", func(t *testing.T) {
			t.Parallel()

			phase := &reconcilex.Phase[*widgetPass]{Owns: condImageResolved, Handler: reconcilex.ActFunc[*widgetPass](noop)}

			err := validate(imageSet(), phase)
			require.ErrorContains(t, err, "phase ImageResolved: owns ImageResolved but its Handler reconcilex.ActFunc")
			require.ErrorContains(t, err, "has no Observe step")
		})

		t.Run("rejects a Handler of another pass state", func(t *testing.T) {
			t.Parallel()

			other := reconcilex.ObserveFunc[*reconcilex.Pass[*Widget]](func(*reconcilex.Pass[*Widget]) (reconcilex.Observation, error) {
				return reconcilex.Healthy("Resolved", "Resolved"), nil
			})
			phase := &reconcilex.Phase[*widgetPass]{Owns: condImageResolved, Handler: other}

			require.ErrorContains(t, validate(imageSet(), phase), "phase ImageResolved: owns ImageResolved but its Handler")
		})

		t.Run("rejects a housekeeping Handler with an Observe or Blocked step", func(t *testing.T) {
			t.Parallel()

			observes := &reconcilex.Phase[*widgetPass]{Name: phasePrune, Handler: steps(observeImage, noop, nil)}
			blocks := &reconcilex.Phase[*widgetPass]{Name: "Wait", Handler: steps(nil, noop, func(*widgetPass, metav1.Condition) reconcilex.Observation {
				return reconcilex.Observation{}
			})}

			err := validate(imageSet(), resolveImage(), observes, blocks)
			require.ErrorContains(t, err, "phase "+phasePrune+": owns no condition, so its Handler")
			require.ErrorContains(t, err, "phase Wait: owns no condition, so its Handler")
			require.ErrorContains(t, err, "must not have an Observe or Blocked step")
		})

		t.Run("rejects a housekeeping Handler without an Act step", func(t *testing.T) {
			t.Parallel()

			prune := &reconcilex.Phase[*widgetPass]{Name: phasePrune, Handler: struct{}{}}

			require.ErrorContains(t, validate(imageSet(), resolveImage(), prune), "phase "+phasePrune+": owns no condition and its Handler struct {} has no Act step")
		})

		t.Run("rejects a housekeeping phase without a name", func(t *testing.T) {
			t.Parallel()

			unnamed := &reconcilex.Phase[*widgetPass]{Handler: reconcilex.ActFunc[*widgetPass](noop)}

			require.ErrorContains(t, validate(imageSet(), resolveImage(), unnamed), "phase 1: set Owns or Name")
		})

		t.Run("panics on a nil phase entry", func(t *testing.T) {
			t.Parallel()

			require.Panics(t, func() { _ = validate(imageSet(), resolveImage(), nil) })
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

		t.Run("panics on a nil Controller", func(t *testing.T) {
			t.Parallel()

			var ctl *reconcilex.Controller[*Widget, *widgetPass]
			require.Panics(t, func() { _ = ctl.Validate() })
			require.Panics(t, func() { _, _ = reconcilex.New("widget", reconcilex.NewKube(nil), ctl) })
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

// The tests in this file show the Controller API one piece at a time. Each
// builds the smallest Controller that shows one behavior, runs it against a
// fake API server, and checks the Widget it wrote.
//
// The Controller is a Widget with one condition, Reachable, and one phase
// that reports it. The pass state is the *Pass itself, so newState only
// returns it.

const condReachable = "Reachable"

func reachableConditions() *reconcilex.ConditionSet {
	return &reconcilex.ConditionSet{
		Ready:       condReady,
		ReadyReason: condReady,
		Types:       []*reconcilex.ConditionType{{Name: condReachable, CountsTowardReady: true}},
	}
}

type widgetState = *reconcilex.Pass[*Widget]

func passAsState(p *reconcilex.Pass[*Widget]) (widgetState, error) { return p, nil }

// reachablePhases reports Reachable=True and counts how often it ran.
func reachablePhases(runs *int) []*reconcilex.Phase[widgetState] {
	return []*reconcilex.Phase[widgetState]{
		{
			Owns: condReachable,
			Handler: reconcilex.ObserveFunc[widgetState](func(widgetState) (reconcilex.Observation, error) {
				*runs++
				return reconcilex.Healthy("Answered", "Widget answered"), nil
			}),
		},
	}
}

func TestNewController(t *testing.T) {
	t.Parallel()

	t.Run("runs the phases and derives Ready from the conditions they own", func(t *testing.T) {
		t.Parallel()

		var runs int

		h := newHarness(t, newWidget("w", "busybox"))
		r := h.reconciler(reconcilex.NewController(reachableConditions(), widgetConditionsOf, passAsState, reachablePhases(&runs)))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		assert.Equal(t, 1, runs)

		w := h.widget()
		assert.Equal(t, metav1.ConditionTrue, condition(t, w, condReachable).Status)
		assert.Equal(t, "Answered", condition(t, w, condReachable).Reason)
		assert.Equal(t, metav1.ConditionTrue, condition(t, w, condReady).Status, "Ready is derived from Reachable")
		assert.Zero(t, w.Status.ObservedGeneration, "without WithObservedGeneration the runner leaves it alone")
		assert.Empty(t, w.Finalizers, "without WithFinalizer the runner adds none")
	})
}

func TestWithObservedGeneration(t *testing.T) {
	t.Parallel()

	t.Run("records the generation a complete pass observed", func(t *testing.T) {
		t.Parallel()

		widget := newWidget("w", "busybox")
		widget.Generation = 3
		h := newHarness(t, widget)
		r := h.reconciler(reconcilex.NewController(reachableConditions(), widgetConditionsOf, passAsState, reachablePhases(new(int)),
			reconcilex.WithObservedGeneration(widgetObservedGeneration),
		))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		assert.Equal(t, int64(3), h.widget().Status.ObservedGeneration)
	})
}

func TestWithFinalizer(t *testing.T) {
	t.Parallel()

	const finalizer = "example.com/cleanup"

	t.Run("adds the finalizer on the first pass", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"))
		r := h.reconciler(reconcilex.NewController(reachableConditions(), widgetConditionsOf, passAsState, reachablePhases(new(int)),
			reconcilex.WithFinalizer(finalizer, func(*reconcilex.Pass[*Widget]) (bool, error) { return true, nil }),
		))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		assert.Equal(t, []string{finalizer}, h.widget().Finalizers)
	})

	t.Run("runs the cleanup instead of the phases until it reports done", func(t *testing.T) {
		t.Parallel()

		var (
			phaseRuns   int
			cleanupRuns int
			cleanupDone bool
		)

		h := newHarness(t, newWidget("w", "busybox"))
		r := h.reconciler(reconcilex.NewController(reachableConditions(), widgetConditionsOf, passAsState, reachablePhases(&phaseRuns),
			reconcilex.WithFinalizer(finalizer, func(*reconcilex.Pass[*Widget]) (bool, error) {
				cleanupRuns++
				return cleanupDone, nil
			}),
		))

		// The first pass adds the finalizer; then the Widget is deleted.
		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		require.NoError(t, h.client.Delete(context.Background(), h.widget()))

		phaseRuns = 0

		// The cleanup is not done yet.
		_, err = reconcileWidget(t, r)
		require.NoError(t, err)

		assert.Equal(t, 1, cleanupRuns)
		assert.Zero(t, phaseRuns, "the phases do not run while the object is deleted")
		assert.Equal(t, []string{finalizer}, h.widget().Finalizers, "the finalizer stays until the cleanup is done")

		// The cleanup reports done.
		cleanupDone = true

		_, err = reconcileWidget(t, r)
		require.NoError(t, err)

		err = h.client.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "w"}, &Widget{})
		assert.True(t, apierrors.IsNotFound(err), "removing the last finalizer lets the API server delete the object")
	})
}

func TestWithObserveDeletion(t *testing.T) {
	t.Parallel()

	const foreign = "example.com/held-by-someone-else"

	// deletedWidget is a Widget that is being deleted but that another
	// controller still holds with its own finalizer.
	deletedWidget := func(t *testing.T) *harness {
		t.Helper()

		w := newWidget("w", "busybox")
		w.Finalizers = []string{foreign}

		h := newHarness(t, w)
		require.NoError(t, h.client.Delete(context.Background(), h.widget()))

		return h
	}

	t.Run("reports why an object others hold still exists", func(t *testing.T) {
		t.Parallel()

		var phaseRuns int

		h := deletedWidget(t)
		r := h.reconciler(reconcilex.NewController(reachableConditions(), widgetConditionsOf, passAsState, reachablePhases(&phaseRuns),
			reconcilex.WithObserveDeletion(func(p *reconcilex.Pass[*Widget]) error {
				// Change status in memory only; the runner writes it once.
				p.Object().Status.PodName = "waiting for " + foreign
				return nil
			}),
		))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		w := h.widget()
		assert.Equal(t, "waiting for "+foreign, w.Status.PodName)
		assert.Zero(t, phaseRuns, "the phases do not run while the object is deleted")
		assert.Equal(t, []string{foreign}, w.Finalizers, "the runner adds no finalizer of its own")
	})

	t.Run("skips such an object when it is not set", func(t *testing.T) {
		t.Parallel()

		var phaseRuns int

		h := deletedWidget(t)
		r := h.reconciler(reconcilex.NewController(reachableConditions(), widgetConditionsOf, passAsState, reachablePhases(&phaseRuns)))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		assert.Zero(t, phaseRuns)
		assert.Empty(t, h.widget().Status.Conditions, "nothing is written")
	})
}

// nilHandler is a handler type for the typed nil Validate case.
type nilHandler struct {
	image string
}

func (h *nilHandler) Observe(*widgetPass) (reconcilex.Observation, error) {
	return reconcilex.Healthy("Resolved", "Resolved %s", h.image), nil
}
