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
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// This example is a whole controller with three phases. A Widget needs an
// image, runs one Pod, and reports whether the Pod runs an older image.
//
// A maintainer reads the condition set and the phase table to know what the
// controller does, then one function per phase to know how.
func Example() {
	// The condition vocabulary. Ready is derived; list a condition before
	// the conditions that need it, because Ready copies the first one that
	// is not healthy.
	conditions := reconcilex.ConditionSet{
		Ready:       condReady,
		ReadyReason: condReady,
		Types: []reconcilex.ConditionType{
			{Name: condImageResolved, CountsTowardReady: true},
			{Name: condPodReady, CountsTowardReady: true},
			// Outdated=True is unhealthy, and it does not hold Ready back.
			{Name: condOutdated, Polarity: reconcilex.FalseIsHealthy},
		},
	}

	widgets := reconcilex.Controller[*Widget, *widgetPass]{
		Conditions:           conditions,
		ConditionsOf:         func(w *Widget) *[]metav1.Condition { return &w.Status.Conditions },
		ObservedGenerationOf: func(w *Widget) *int64 { return &w.Status.ObservedGeneration },
		// NewState reads, from the cache, what several phases observe.
		NewState: newWidgetPass,
		Phases: []reconcilex.Phase[*widgetPass]{
			// Reports spec.image. Nothing to act on.
			{Owns: condImageResolved, Observe: observeImage},
			// Creates the Pod, but only once ImageResolved is healthy.
			// status.podName belongs to this phase.
			{Owns: condPodReady, Needs: []string{condImageResolved}, Observe: observePod, Act: startPod},
			// Reports drift between the Pod and spec.image.
			{Owns: condOutdated, Observe: observeOutdated},
		},
	}

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	scheme.AddKnownTypes(widgetGV, &Widget{}, &WidgetList{})

	cluster := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&Widget{}).
		WithObjects(newWidget("demo", "busybox:1")).
		Build()

	// Build the Reconciler once, at setup. New checks the table, so a phase
	// that needs an unknown condition fails here, when the manager starts.
	r, err := reconcilex.New("widget", reconcilex.NewKube(cluster, reconcilex.WithScheme(scheme)), widgets)
	if err != nil {
		panic(err)
	}

	key := client.ObjectKey{Namespace: testNamespace, Name: "demo"}
	_, err = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	if err != nil {
		panic(err)
	}

	var w Widget

	_ = cluster.Get(context.Background(), key, &w)

	for _, c := range w.Status.Conditions {
		fmt.Printf("%s=%s %s: %s\n", c.Type, c.Status, c.Reason, c.Message)
	}

	// Output:
	// ImageResolved=True Resolved: Image busybox:1
	// PodReady=False PodPending: Created Pod demo
	// Outdated=False UpToDate: Pod runs the current image
	// Ready=False PodPending: Created Pod demo
}
