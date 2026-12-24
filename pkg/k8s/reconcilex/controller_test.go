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
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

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

var reachableConditions = &reconcilex.ConditionSet{
	Ready:       condReady,
	ReadyReason: condReady,
	Types:       []*reconcilex.ConditionType{{Name: condReachable, CountsTowardReady: true}},
}

type widgetState = *reconcilex.Pass[*Widget]

func widgetConditionsOf(w *Widget) *[]metav1.Condition { return &w.Status.Conditions }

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

// cluster is a fake API server holding objs, and a Reconcile for the Widget
// "w" through the Reconciler New builds from ctl.
func cluster(t *testing.T, ctl *reconcilex.Controller[*Widget, widgetState], objs ...client.Object) (client.Client, func()) {
	t.Helper()

	scheme := widgetScheme(t)
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&Widget{}).WithObjects(objs...).Build()

	r, err := reconcilex.New("widget", reconcilex.NewKube(c, reconcilex.WithScheme(scheme)), ctl)
	require.NoError(t, err)

	return c, func() {
		t.Helper()

		_, err := r.Reconcile(context.Background(), ctrl.Request{Namespace: testNamespace, Name: "w"})
		require.NoError(t, err)
	}
}

func getWidget(t *testing.T, c client.Client) *Widget {
	t.Helper()

	var w Widget
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "w"}, &w))

	return &w
}

func TestNewController(t *testing.T) {
	t.Parallel()

	t.Run("runs the phases and derives Ready from the conditions they own", func(t *testing.T) {
		t.Parallel()

		var runs int

		ctl := reconcilex.NewController(reachableConditions, widgetConditionsOf, passAsState, reachablePhases(&runs))
		c, reconcile := cluster(t, ctl, newWidget("w", "busybox"))

		reconcile()

		w := getWidget(t, c)
		assert.Equal(t, 1, runs)
		assert.Equal(t, metav1.ConditionTrue, condition(t, w, condReachable).Status)
		assert.Equal(t, "Answered", condition(t, w, condReachable).Reason)
		assert.Equal(t, metav1.ConditionTrue, condition(t, w, condReady).Status, "Ready is derived from Reachable")
		assert.Zero(t, w.Status.ObservedGeneration, "without WithObservedGeneration the runner leaves it alone")
		assert.Empty(t, w.Finalizers, "without WithFinalizer the runner adds none")
	})

	t.Run("New rejects a phase table it cannot run", func(t *testing.T) {
		t.Parallel()

		phases := []*reconcilex.Phase[widgetState]{
			{Owns: condReachable, Needs: []string{"Unknown"}, Observe: reachablePhases(new(int))[0].Observe},
		}
		ctl := reconcilex.NewController(reachableConditions, widgetConditionsOf, passAsState, phases)

		_, err := reconcilex.New("widget", reconcilex.NewKube(fake.NewClientBuilder().Build()), ctl)
		require.ErrorContains(t, err, "controller widget: phase Reachable: needs unknown condition Unknown")
	})
}

func TestWithObservedGeneration(t *testing.T) {
	t.Parallel()

	t.Run("records the generation a complete pass observed", func(t *testing.T) {
		t.Parallel()

		ctl := reconcilex.NewController(reachableConditions, widgetConditionsOf, passAsState, reachablePhases(new(int)),
			reconcilex.WithObservedGeneration(func(w *Widget) *int64 { return &w.Status.ObservedGeneration }),
		)
		widget := newWidget("w", "busybox")
		widget.Generation = 3
		c, reconcile := cluster(t, ctl, widget)

		reconcile()

		assert.Equal(t, int64(3), getWidget(t, c).Status.ObservedGeneration)
	})
}

func TestWithFinalizer(t *testing.T) {
	t.Parallel()

	const finalizer = "example.com/cleanup"

	t.Run("adds the finalizer on the first pass", func(t *testing.T) {
		t.Parallel()

		ctl := reconcilex.NewController(reachableConditions, widgetConditionsOf, passAsState, reachablePhases(new(int)),
			reconcilex.WithFinalizer(finalizer, func(*reconcilex.Pass[*Widget]) (bool, error) { return true, nil }),
		)
		c, reconcile := cluster(t, ctl, newWidget("w", "busybox"))

		reconcile()

		assert.Equal(t, []string{finalizer}, getWidget(t, c).Finalizers)
	})

	t.Run("runs the cleanup instead of the phases until it reports done", func(t *testing.T) {
		t.Parallel()

		var (
			phaseRuns    int
			cleanupRuns  int
			cleanupReady bool
		)

		ctl := reconcilex.NewController(reachableConditions, widgetConditionsOf, passAsState, reachablePhases(&phaseRuns),
			reconcilex.WithFinalizer(finalizer, func(*reconcilex.Pass[*Widget]) (bool, error) {
				cleanupRuns++
				return cleanupReady, nil
			}),
		)
		c, reconcile := cluster(t, ctl, newWidget("w", "busybox"))

		reconcile()
		require.NoError(t, c.Delete(context.Background(), getWidget(t, c)))

		phaseRuns = 0

		reconcile()

		assert.Equal(t, 1, cleanupRuns)
		assert.Zero(t, phaseRuns, "the phases do not run while the object is deleted")
		assert.Equal(t, []string{finalizer}, getWidget(t, c).Finalizers, "the finalizer stays until the cleanup is done")

		cleanupReady = true

		reconcile()

		err := c.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "w"}, &Widget{})
		assert.True(t, apierrors.IsNotFound(err), "removing the last finalizer lets the API server delete the object")
	})
}

func TestWithObserveDeletion(t *testing.T) {
	t.Parallel()

	const foreign = "example.com/held-by-someone-else"

	// deletedWidget is a Widget that is being deleted but that another
	// controller still holds with its own finalizer.
	deletedWidget := func(t *testing.T, ctl *reconcilex.Controller[*Widget, widgetState]) (client.Client, func()) {
		t.Helper()

		w := newWidget("w", "busybox")
		w.Finalizers = []string{foreign}

		c, reconcile := cluster(t, ctl, w)
		require.NoError(t, c.Delete(context.Background(), getWidget(t, c)))

		return c, reconcile
	}

	t.Run("reports why an object others hold still exists", func(t *testing.T) {
		t.Parallel()

		var phaseRuns int

		ctl := reconcilex.NewController(reachableConditions, widgetConditionsOf, passAsState, reachablePhases(&phaseRuns),
			reconcilex.WithObserveDeletion(func(p *reconcilex.Pass[*Widget]) error {
				// Change status in memory only; the runner writes it once.
				p.Object().Status.PodName = "waiting for " + foreign
				return nil
			}),
		)
		c, reconcile := deletedWidget(t, ctl)

		reconcile()

		w := getWidget(t, c)
		assert.Equal(t, "waiting for "+foreign, w.Status.PodName)
		assert.Zero(t, phaseRuns, "the phases do not run while the object is deleted")
		assert.Equal(t, []string{foreign}, w.Finalizers, "the runner adds no finalizer of its own")
	})

	t.Run("skips such an object when it is not set", func(t *testing.T) {
		t.Parallel()

		var phaseRuns int

		ctl := reconcilex.NewController(reachableConditions, widgetConditionsOf, passAsState, reachablePhases(&phaseRuns))
		c, reconcile := deletedWidget(t, ctl)

		reconcile()

		w := getWidget(t, c)
		assert.Zero(t, phaseRuns)
		assert.Empty(t, w.Status.Conditions, "nothing is written")
	})
}
