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
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clocktesting "k8s.io/utils/clock/testing"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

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
	conditions := &reconcilex.ConditionSet{
		Ready:       condReady,
		ReadyReason: condReady,
		Types: []*reconcilex.ConditionType{
			{Name: condImageResolved, CountsTowardReady: true},
			{Name: condPodReady, CountsTowardReady: true},
			// Outdated=True is unhealthy, and it does not hold Ready back.
			{Name: condOutdated, Polarity: reconcilex.FalseIsHealthy},
		},
	}

	widgets := reconcilex.NewController[*Widget, *widgetPass](
		conditions,
		func(w *Widget) *[]metav1.Condition { return &w.Status.Conditions },
		newWidgetPass,
		[]*reconcilex.Phase[*widgetPass]{
			// Reports spec.image. Nothing to act on.
			{Owns: condImageResolved, Handler: reconcilex.ObserveFunc[*widgetPass](observeImage)},
			// Creates the Pod, but only once ImageResolved is healthy.
			// status.podName belongs to this phase.
			{Owns: condPodReady, Needs: []string{condImageResolved}, Handler: podHandler{}},
			// Reports drift between the Pod and spec.image.
			{Owns: condOutdated, Handler: reconcilex.ObserveFunc[*widgetPass](observeOutdated)},
		},
		reconcilex.WithObservedGeneration(func(w *Widget) *int64 { return &w.Status.ObservedGeneration }),
	)

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	scheme.AddKnownTypes(widgetGV, &Widget{}, &WidgetList{})

	cluster := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&Widget{}).
		WithObjects(newWidget(testDemoName, "busybox:1")).
		Build()

	// Build the Reconciler once, at setup. New checks the table, so a phase
	// that needs an unknown condition fails here, when the manager starts.
	r, err := reconcilex.New("widget", reconcilex.NewKube(cluster, reconcilex.WithScheme(scheme)), widgets)
	if err != nil {
		panic(err)
	}

	key := client.ObjectKey{Namespace: testNamespace, Name: testDemoName}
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

// exampleCluster is a fake API server that holds objs and knows the Widget
// kind. funcs, when given, replaces how it answers some verbs.
func exampleCluster(objs []client.Object, funcs ...interceptor.Funcs) client.WithWatch {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	scheme.AddKnownTypes(widgetGV, &Widget{}, &WidgetList{})

	builder := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&Widget{}).WithObjects(objs...)
	for _, f := range funcs {
		builder = builder.WithInterceptorFuncs(f)
	}

	return builder.Build()
}

// printConditions prints each condition of w as Type=Status Reason: Message.
func printConditions(w *Widget) {
	for _, c := range w.Status.Conditions {
		if c.Message == "" {
			fmt.Printf("%s=%s %s\n", c.Type, c.Status, c.Reason)
			continue
		}

		fmt.Printf("%s=%s %s: %s\n", c.Type, c.Status, c.Reason, c.Message)
	}
}

// The smallest Controller has one condition and the phase that owns it. Here
// the pass state is the *Pass itself, so newState only returns it.
func ExampleNewController() {
	ctl := reconcilex.NewController(
		&reconcilex.ConditionSet{
			Ready:       condReady,
			ReadyReason: condReady,
			Types:       []*reconcilex.ConditionType{{Name: "Reachable", CountsTowardReady: true}},
		},
		func(w *Widget) *[]metav1.Condition { return &w.Status.Conditions },
		func(p *reconcilex.Pass[*Widget]) (*reconcilex.Pass[*Widget], error) { return p, nil },
		[]*reconcilex.Phase[*reconcilex.Pass[*Widget]]{
			{
				Owns: "Reachable",
				Handler: reconcilex.ObserveFunc[*reconcilex.Pass[*Widget]](func(*reconcilex.Pass[*Widget]) (reconcilex.Observation, error) {
					return reconcilex.Healthy("Answered", "Widget answered"), nil
				}),
			},
		},
	)

	cluster := exampleCluster([]client.Object{newWidget(testDemoName, "busybox:1")})

	r, err := reconcilex.New("widget", reconcilex.NewKube(cluster, reconcilex.WithScheme(cluster.Scheme())), ctl)
	if err != nil {
		panic(err)
	}

	key := client.ObjectKey{Namespace: testNamespace, Name: testDemoName}
	_, err = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	if err != nil {
		panic(err)
	}

	var w Widget

	_ = cluster.Get(context.Background(), key, &w)
	printConditions(&w)

	// Output:
	// Reachable=True Answered: Widget answered
	// Ready=True Ready
}

// WithFinalizer adds the finalizer on the first pass. Once the object is
// deleted, the cleanup runs instead of the phases, and the finalizer goes away
// when the cleanup reports done.
func ExampleWithFinalizer() {
	ctl := reconcilex.NewController(
		&reconcilex.ConditionSet{
			Ready:       condReady,
			ReadyReason: condReady,
			Types:       []*reconcilex.ConditionType{{Name: condImageResolved, CountsTowardReady: true}},
		},
		func(w *Widget) *[]metav1.Condition { return &w.Status.Conditions },
		newWidgetPass,
		[]*reconcilex.Phase[*widgetPass]{{Owns: condImageResolved, Handler: reconcilex.ObserveFunc[*widgetPass](observeImage)}},
		reconcilex.WithFinalizer("example.com/cleanup", func(*reconcilex.Pass[*Widget]) (bool, error) {
			fmt.Println("cleanup ran")
			return true, nil
		}),
	)

	cluster := exampleCluster([]client.Object{newWidget(testDemoName, "busybox:1")})

	r, err := reconcilex.New("widget", reconcilex.NewKube(cluster, reconcilex.WithScheme(cluster.Scheme())), ctl)
	if err != nil {
		panic(err)
	}

	ctx := context.Background()
	key := client.ObjectKey{Namespace: testNamespace, Name: testDemoName}

	_, _ = r.Reconcile(ctx, ctrl.Request{NamespacedName: key})

	var w Widget

	_ = cluster.Get(ctx, key, &w)
	fmt.Println("finalizers:", w.Finalizers)

	_ = cluster.Delete(ctx, &w)
	_, _ = r.Reconcile(ctx, ctrl.Request{NamespacedName: key})

	err = cluster.Get(ctx, key, &w)
	fmt.Println("deleted:", apierrors.IsNotFound(err))

	// Output:
	// finalizers: [example.com/cleanup]
	// cleanup ran
	// deleted: true
}

// WithObservedGeneration sets status.observedGeneration after every complete
// pass. Tools such as kstatus read it to tell a current status from one the
// controller has not caught up on.
func ExampleWithObservedGeneration() {
	ctl := reconcilex.NewController(
		&reconcilex.ConditionSet{
			Ready:       condReady,
			ReadyReason: condReady,
			Types:       []*reconcilex.ConditionType{{Name: condImageResolved, CountsTowardReady: true}},
		},
		func(w *Widget) *[]metav1.Condition { return &w.Status.Conditions },
		newWidgetPass,
		[]*reconcilex.Phase[*widgetPass]{{Owns: condImageResolved, Handler: reconcilex.ObserveFunc[*widgetPass](observeImage)}},
		reconcilex.WithObservedGeneration(func(w *Widget) *int64 { return &w.Status.ObservedGeneration }),
	)

	widget := newWidget(testDemoName, "busybox:1")
	widget.Generation = 3
	cluster := exampleCluster([]client.Object{widget})

	r, err := reconcilex.New("widget", reconcilex.NewKube(cluster, reconcilex.WithScheme(cluster.Scheme())), ctl)
	if err != nil {
		panic(err)
	}

	key := client.ObjectKey{Namespace: testNamespace, Name: testDemoName}
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})

	var w Widget

	_ = cluster.Get(context.Background(), key, &w)
	fmt.Println("observedGeneration:", w.Status.ObservedGeneration)

	// Output:
	// observedGeneration: 3
}

// WithObserveDeletion reports on an object that is being deleted while
// another controller still holds it with its own finalizer. The phases do not
// run, and the runner writes the status the hook set.
func ExampleWithObserveDeletion() {
	ctl := reconcilex.NewController(
		&reconcilex.ConditionSet{
			Ready:       condReady,
			ReadyReason: condReady,
			Types:       []*reconcilex.ConditionType{{Name: condImageResolved, CountsTowardReady: true}},
		},
		func(w *Widget) *[]metav1.Condition { return &w.Status.Conditions },
		newWidgetPass,
		[]*reconcilex.Phase[*widgetPass]{{Owns: condImageResolved, Handler: reconcilex.ObserveFunc[*widgetPass](observeImage)}},
		reconcilex.WithObserveDeletion(func(p *reconcilex.Pass[*Widget]) error {
			p.Object().Status.PodName = "held by " + p.Object().Finalizers[0]
			return nil
		}),
	)

	widget := newWidget(testDemoName, "busybox:1")
	widget.Finalizers = []string{"example.com/other-controller"}
	cluster := exampleCluster([]client.Object{widget})

	r, err := reconcilex.New("widget", reconcilex.NewKube(cluster, reconcilex.WithScheme(cluster.Scheme())), ctl)
	if err != nil {
		panic(err)
	}

	ctx := context.Background()
	key := client.ObjectKey{Namespace: testNamespace, Name: testDemoName}
	_ = cluster.Delete(ctx, widget)
	_, _ = r.Reconcile(ctx, ctrl.Request{NamespacedName: key})

	var w Widget

	_ = cluster.Get(ctx, key, &w)
	fmt.Println("status.podName:", w.Status.PodName)
	fmt.Println("conditions:", len(w.Status.Conditions))

	// Output:
	// status.podName: held by example.com/other-controller
	// conditions: 0
}

// DeriveReady is the rule the runner applies at the end of each pass. Ready
// copies the first counted condition that is not healthy, in the order of
// Types, and is Unknown for a condition that describes an older generation.
func ExampleConditionSet_DeriveReady() {
	set := &reconcilex.ConditionSet{
		Ready:       condReady,
		ReadyReason: condReady,
		Types: []*reconcilex.ConditionType{
			{Name: condImageResolved, CountsTowardReady: true},
			{Name: condPodReady, CountsTowardReady: true},
		},
	}
	image := metav1.Condition{Type: condImageResolved, Status: metav1.ConditionTrue, Reason: "Resolved", ObservedGeneration: 1}
	running := metav1.Condition{Type: condPodReady, Status: metav1.ConditionTrue, Reason: "PodRunning", ObservedGeneration: 1}
	pending := metav1.Condition{Type: condPodReady, Status: metav1.ConditionFalse, Reason: "PodPending", Message: "Pod demo is Pending", ObservedGeneration: 1}

	for _, ready := range []metav1.Condition{
		set.DeriveReady([]metav1.Condition{image, running}, 1, true, nil),
		set.DeriveReady([]metav1.Condition{image, pending}, 1, true, nil),
		set.DeriveReady([]metav1.Condition{image, running}, 2, true, nil),
		set.DeriveReady([]metav1.Condition{image, running}, 1, false, errors.New("registry timed out")),
	} {
		fmt.Printf("%s %s %q\n", ready.Status, ready.Reason, ready.Message)
	}

	// Output:
	// True Ready ""
	// False PodPending "Pod demo is Pending"
	// Unknown NotObserved "Condition ImageResolved has not observed generation 2"
	// Unknown ReconcileError "The last pass did not finish: registry timed out"
}

// IsHealthy reads a condition by its declared polarity: Outdated=False is the
// healthy state of a negative condition.
func ExampleConditionSet_IsHealthy() {
	set := &reconcilex.ConditionSet{
		Ready:       condReady,
		ReadyReason: condReady,
		Types: []*reconcilex.ConditionType{
			{Name: condPodReady, CountsTowardReady: true},
			{Name: condOutdated, Polarity: reconcilex.FalseIsHealthy},
		},
	}

	fmt.Println(set.IsHealthy(metav1.Condition{Type: condPodReady, Status: metav1.ConditionTrue}))
	fmt.Println(set.IsHealthy(metav1.Condition{Type: condOutdated, Status: metav1.ConditionFalse}))
	fmt.Println(set.IsHealthy(metav1.Condition{Type: condOutdated, Status: metav1.ConditionTrue}))
	fmt.Println(set.IsHealthy(metav1.Condition{Type: "Undeclared", Status: metav1.ConditionTrue}))

	// Output:
	// true
	// true
	// false
	// false
}

// An Observe step reports health, not True or False. The condition set turns
// it into a status by the polarity of the condition.
func ExampleHealthy() {
	for _, o := range []reconcilex.Observation{
		reconcilex.Healthy("Resolved", "Image %s", "busybox:1"),
		reconcilex.Unhealthy("NoImage", "spec.image is empty"),
		reconcilex.Unknown("Probing", "Waiting for the first probe"),
	} {
		fmt.Printf("healthy=%t %s: %s\n", o.IsHealthy(), o.Reason(), o.Message())
	}

	// The zero Observation, returned by Act, means "nothing new".
	fmt.Println("zero:", reconcilex.Observation{}.IsZero())

	// Output:
	// healthy=true Resolved: Image busybox:1
	// healthy=false NoImage: spec.image is empty
	// healthy=false Probing: Waiting for the first probe
	// zero: true
}

// pinHandler reports spec.image and pins it in a registry. Its field stands
// for a long-lived dependency, such as a registry client: here, the error
// every call to the registry returns.
type pinHandler struct {
	registryErr error
}

func (pinHandler) Observe(s *widgetPass) (reconcilex.Observation, error) {
	return observeImage(s)
}

func (h pinHandler) Act(*widgetPass) (reconcilex.Observation, error) {
	return reconcilex.Observation{}, reconcilex.Fail("RegistryUnavailable", h.registryErr)
}

// Fail reports a reason on the phase's condition and still returns the error,
// so the work queue retries the object with backoff.
func ExampleFail() {
	errRegistry := errors.New("registry timed out")

	ctl := reconcilex.NewController(
		&reconcilex.ConditionSet{
			Ready:       condReady,
			ReadyReason: condReady,
			Types:       []*reconcilex.ConditionType{{Name: condImageResolved, CountsTowardReady: true}},
		},
		func(w *Widget) *[]metav1.Condition { return &w.Status.Conditions },
		newWidgetPass,
		[]*reconcilex.Phase[*widgetPass]{
			{
				Owns:    condImageResolved,
				Handler: pinHandler{registryErr: errRegistry},
			},
		},
	)

	cluster := exampleCluster([]client.Object{newWidget(testDemoName, "busybox:1")})

	r, err := reconcilex.New("widget", reconcilex.NewKube(cluster, reconcilex.WithScheme(cluster.Scheme())), ctl)
	if err != nil {
		panic(err)
	}

	key := client.ObjectKey{Namespace: testNamespace, Name: testDemoName}
	_, err = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	fmt.Println("returns the error:", errors.Is(err, errRegistry))

	var w Widget

	_ = cluster.Get(context.Background(), key, &w)
	printConditions(&w)

	// Output:
	// returns the error: true
	// ImageResolved=False RegistryUnavailable: registry timed out
	// Ready=False RegistryUnavailable: registry timed out
}

// A phase acts only when every condition in Needs is healthy. Here spec.image
// is empty, so PodReady reports Blocked and no Pod is created. The next phase
// still runs: a wait does not stop the table.
func ExamplePhase() {
	ctl := reconcilex.NewController(
		&reconcilex.ConditionSet{
			Ready:       condReady,
			ReadyReason: condReady,
			Types: []*reconcilex.ConditionType{
				{Name: condImageResolved, CountsTowardReady: true},
				{Name: condPodReady, CountsTowardReady: true},
				{Name: condOutdated, Polarity: reconcilex.FalseIsHealthy},
			},
		},
		func(w *Widget) *[]metav1.Condition { return &w.Status.Conditions },
		newWidgetPass,
		[]*reconcilex.Phase[*widgetPass]{
			{Owns: condImageResolved, Handler: reconcilex.ObserveFunc[*widgetPass](observeImage)},
			{Owns: condPodReady, Needs: []string{condImageResolved}, Handler: podHandler{}},
			{Owns: condOutdated, Handler: reconcilex.ObserveFunc[*widgetPass](observeOutdated)},
		},
	)

	cluster := exampleCluster([]client.Object{newWidget(testDemoName, "")})

	r, err := reconcilex.New("widget", reconcilex.NewKube(cluster, reconcilex.WithScheme(cluster.Scheme())), ctl)
	if err != nil {
		panic(err)
	}

	key := client.ObjectKey{Namespace: testNamespace, Name: testDemoName}
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})

	var (
		w    Widget
		pods corev1.PodList
	)

	_ = cluster.Get(context.Background(), key, &w)
	_ = cluster.List(context.Background(), &pods)

	printConditions(&w)
	fmt.Println("Pods:", len(pods.Items))

	// Output:
	// ImageResolved=False NoImage: spec.image is empty
	// PodReady=False Blocked: Waiting for ImageResolved: spec.image is empty
	// Outdated=False UpToDate: Pod runs the current image
	// Ready=False NoImage: spec.image is empty
	// Pods: 0
}

// Get reads the controller's own writes. The cache here never shows Pods, the
// way an informer that lags a create does, yet a later phase of the same pass
// gets the Pod that an earlier phase created.
func ExamplePass_Get() {
	podKey := client.ObjectKey{Namespace: testNamespace, Name: testDemoName}

	ctl := reconcilex.NewController(
		&reconcilex.ConditionSet{Ready: condReady, ReadyReason: condReady},
		func(w *Widget) *[]metav1.Condition { return &w.Status.Conditions },
		func(p *reconcilex.Pass[*Widget]) (*reconcilex.Pass[*Widget], error) { return p, nil },
		[]*reconcilex.Phase[*reconcilex.Pass[*Widget]]{
			{
				Name: "CreatePod",
				Handler: reconcilex.ActFunc[*reconcilex.Pass[*Widget]](func(p *reconcilex.Pass[*Widget]) (reconcilex.Observation, error) {
					return reconcilex.Observation{}, p.Create(&corev1.Pod{
						Namespace: podKey.Namespace,
						Name:      podKey.Name,
						Spec:      corev1.PodSpec{Containers: []corev1.Container{{Name: containerMain, Image: "busybox:1"}}},
					})
				}),
			},
			{
				Name: "ReadPod",
				Handler: reconcilex.ActFunc[*reconcilex.Pass[*Widget]](func(p *reconcilex.Pass[*Widget]) (reconcilex.Observation, error) {
					cacheErr := p.Kube().Client().Get(p, podKey, &corev1.Pod{})
					fmt.Println("cache has the Pod:", cacheErr == nil)

					pod, err := p.Get[corev1.Pod](podKey)
					fmt.Println("Get returns the Pod:", pod != nil)

					return reconcilex.Observation{}, err
				}),
			},
		},
	)

	cluster := exampleCluster([]client.Object{newWidget(testDemoName, "busybox:1")}, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, isPod := obj.(*corev1.Pod); isPod {
				return apierrors.NewNotFound(corev1.Resource("pods"), key.Name)
			}

			return c.Get(ctx, key, obj, opts...)
		},
	})

	r, err := reconcilex.New("widget", reconcilex.NewKube(cluster, reconcilex.WithScheme(cluster.Scheme())), ctl)
	if err != nil {
		panic(err)
	}

	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: podKey})

	// Output:
	// cache has the Pod: false
	// Get returns the Pod: true
}

// RequeueAt asks for another pass at a deadline, and the earliest one wins. A
// fixed clock makes the result exact here; a real pass measures from its end.
func ExamplePass_RequeueAt() {
	ctl := reconcilex.NewController(
		&reconcilex.ConditionSet{Ready: condReady, ReadyReason: condReady},
		func(w *Widget) *[]metav1.Condition { return &w.Status.Conditions },
		func(p *reconcilex.Pass[*Widget]) (*reconcilex.Pass[*Widget], error) { return p, nil },
		[]*reconcilex.Phase[*reconcilex.Pass[*Widget]]{
			{
				Name: "IdleTimeout",
				Handler: reconcilex.ActFunc[*reconcilex.Pass[*Widget]](func(p *reconcilex.Pass[*Widget]) (reconcilex.Observation, error) {
					// NOTICE: an idle timeout is a deadline no watch reports.
					p.RequeueAt(p.Now().Add(time.Hour))
					p.RequeueAt(p.Now().Add(time.Minute))

					return reconcilex.Observation{}, nil
				}),
			},
		},
	)

	cluster := exampleCluster([]client.Object{newWidget(testDemoName, "busybox:1")})
	clock := clocktesting.NewFakePassiveClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))

	r, err := reconcilex.New("widget", reconcilex.NewKube(cluster, reconcilex.WithScheme(cluster.Scheme())), ctl, reconcilex.WithClock(clock))
	if err != nil {
		panic(err)
	}

	res, _ := r.Reconcile(context.Background(), ctrl.Request{Namespace: testNamespace, Name: testDemoName})
	fmt.Println("RequeueAfter:", res.RequeueAfter)

	// Output:
	// RequeueAfter: 1m0s
}

// PatchObject writes a metadata or spec change of the reconciled object at
// once; status changes stay in memory for the one write at the end.
func ExamplePass_PatchObject() {
	ctl := reconcilex.NewController(
		&reconcilex.ConditionSet{Ready: condReady, ReadyReason: condReady},
		func(w *Widget) *[]metav1.Condition { return &w.Status.Conditions },
		func(p *reconcilex.Pass[*Widget]) (*reconcilex.Pass[*Widget], error) { return p, nil },
		[]*reconcilex.Phase[*reconcilex.Pass[*Widget]]{
			{
				Name: "ManagedLabel",
				Handler: reconcilex.ActFunc[*reconcilex.Pass[*Widget]](func(p *reconcilex.Pass[*Widget]) (reconcilex.Observation, error) {
					p.Object().Status.PodName = testDemoName

					return reconcilex.Observation{}, p.PatchObject(func(w *Widget) {
						w.Labels = map[string]string{"example.com/managed": "true"}
					})
				}),
			},
		},
	)

	cluster := exampleCluster([]client.Object{newWidget(testDemoName, "busybox:1")})

	r, err := reconcilex.New("widget", reconcilex.NewKube(cluster, reconcilex.WithScheme(cluster.Scheme())), ctl)
	if err != nil {
		panic(err)
	}

	key := client.ObjectKey{Namespace: testNamespace, Name: testDemoName}
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})

	var w Widget

	_ = cluster.Get(context.Background(), key, &w)
	fmt.Println("label:", w.Labels["example.com/managed"])
	fmt.Println("status.podName:", w.Status.PodName)

	// Output:
	// label: true
	// status.podName: demo
}

// WithHooks observes every pass and every phase step, for tracing and
// metrics. A Start func may return a context, such as one that carries a
// span; the runner runs the pass or the step with it and hands it to the
// matching End. A hook cannot change what the pass does.
func ExampleWithHooks() {
	hook := &reconcilex.Hook{
		PassStart: func(ctx context.Context, pass reconcilex.PassInfo) context.Context {
			fmt.Println("pass start:", pass.Controller, pass.Key.Name)
			return ctx
		},
		PassEnd: func(_ context.Context, _ reconcilex.PassInfo, res reconcilex.PassResult) {
			fmt.Println("pass end:", res.Outcome, "status written:", res.StatusWritten)
		},
		PhaseEnd: func(_ context.Context, phase reconcilex.PhaseInfo, res reconcilex.PhaseResult) {
			fmt.Println("step:", phase.Phase, phase.Step, res.Outcome, "API calls:", res.APICalls)
		},
	}

	cluster := exampleCluster([]client.Object{newWidget(testDemoName, "busybox:1")})

	r, err := reconcilex.New(
		"widget",
		reconcilex.NewKube(cluster, reconcilex.WithScheme(cluster.Scheme())),
		newWidgetController(widgetPhases()),
		reconcilex.WithHooks(hook),
	)
	if err != nil {
		panic(err)
	}

	key := client.ObjectKey{Namespace: testNamespace, Name: testDemoName}
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})

	// Output:
	// pass start: widget demo
	// step: ImageResolved Observe healthy API calls: 0
	// step: PodReady Observe unhealthy API calls: 0
	// step: PodReady Act unhealthy API calls: 1
	// step: Outdated Observe healthy API calls: 0
	// pass end: unhealthy status written: true
}

// WithStatusWritten runs once the status a pass computed is written, so a
// metric of a lifecycle transition counts only transitions that status
// records. It does not run when status did not change.
func ExampleWithStatusWritten() {
	readyOf := func(w *Widget) string {
		for _, c := range w.Status.Conditions {
			if c.Type == condReady {
				return string(c.Status) + " " + c.Reason
			}
		}

		return "none"
	}

	ctl := newWidgetController(widgetPhases(), reconcilex.WithStatusWritten(func(_ *reconcilex.Pass[*Widget], before, after *Widget) {
		fmt.Printf("Ready: %s -> %s\n", readyOf(before), readyOf(after))
	}))

	cluster := exampleCluster([]client.Object{newWidget(testDemoName, "busybox:1")})

	r, err := reconcilex.New("widget", reconcilex.NewKube(cluster, reconcilex.WithScheme(cluster.Scheme())), ctl)
	if err != nil {
		panic(err)
	}

	ctx := context.Background()
	key := client.ObjectKey{Namespace: testNamespace, Name: testDemoName}

	// The first pass creates the Pod and writes status.
	_, _ = r.Reconcile(ctx, ctrl.Request{NamespacedName: key})

	// The Pod starts running.
	var pod corev1.Pod

	_ = cluster.Get(ctx, key, &pod)
	pod.Status.Phase = corev1.PodRunning
	_ = cluster.Status().Update(ctx, &pod)

	_, _ = r.Reconcile(ctx, ctrl.Request{NamespacedName: key})

	// Nothing changed, so nothing is written and the hook does not run.
	_, _ = r.Reconcile(ctx, ctrl.Request{NamespacedName: key})

	// Output:
	// Ready: none -> False PodPending
	// Ready: False PodPending -> True Ready
}
