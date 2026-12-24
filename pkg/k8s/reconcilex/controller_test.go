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
			Observe: func(widgetState) (reconcilex.Observation, error) {
				*runs++
				return reconcilex.Healthy("Answered", "Widget answered"), nil
			},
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
