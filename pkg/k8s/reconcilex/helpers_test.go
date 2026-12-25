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
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clocktesting "k8s.io/utils/clock/testing"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// Widget is the tiny object kind the tests and the example reconcile. A
// Widget runs one Pod named after it.
type Widget struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   WidgetSpec   `json:"spec,omitempty"`
	Status WidgetStatus `json:"status,omitempty"`
}

type WidgetSpec struct {
	Image string `json:"image,omitempty"`
}

type WidgetStatus struct {
	ObservedGeneration int64              `json:"observedGeneration,omitempty"`
	PodName            string             `json:"podName,omitempty"`
	Conditions         []metav1.Condition `json:"conditions,omitempty"`
}

func (w *Widget) DeepCopyObject() runtime.Object {
	out := *w
	w.DeepCopyInto(&out.ObjectMeta)
	out.Status.Conditions = slices.Clone(w.Status.Conditions)

	return &out
}

type WidgetList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`

	Items []Widget `json:"items"`
}

func (l *WidgetList) DeepCopyObject() runtime.Object {
	out := *l
	out.Items = make([]Widget, len(l.Items))

	for i := range l.Items {
		out.Items[i] = *l.Items[i].DeepCopyObject().(*Widget)
	}

	return &out
}

var widgetGV = schema.GroupVersion{Group: "example.com", Version: "v1"}

func widgetScheme(tb testing.TB) *runtime.Scheme {
	tb.Helper()

	scheme := runtime.NewScheme()
	require.NoError(tb, corev1.AddToScheme(scheme))
	scheme.AddKnownTypes(widgetGV, &Widget{}, &WidgetList{})
	metav1.AddToGroupVersion(scheme, widgetGV)

	return scheme
}

const (
	condReady         = "Ready"
	condImageResolved = "ImageResolved"
	condPodReady      = "PodReady"
	condOutdated      = "Outdated"

	reasonResolved   = "Resolved"
	reasonNoImage    = "NoImage"
	reasonPodMissing = "PodMissing"
	reasonPodPending = "PodPending"
	reasonPodRunning = "PodRunning"
	reasonUpToDate   = "UpToDate"
	reasonImageMoved = "ImageChanged"
)

// containerMain names the one container of a widget Pod.
const containerMain = "main"

// widgetConditions returns the widget condition set: two conditions that
// count toward Ready and one negative condition that does not. Each call
// returns a new set, so a test that changes its set owns it.
func widgetConditions() *reconcilex.ConditionSet {
	return &reconcilex.ConditionSet{
		Ready:       condReady,
		ReadyReason: condReady,
		Types: []*reconcilex.ConditionType{
			{Name: condImageResolved, CountsTowardReady: true},
			{Name: condPodReady, CountsTowardReady: true},
			{Name: condOutdated, Polarity: reconcilex.FalseIsHealthy},
		},
	}
}

type widgetPass struct {
	*reconcilex.Pass[*Widget]

	pod *corev1.Pod
}

func newWidgetPass(p *reconcilex.Pass[*Widget]) (*widgetPass, error) {
	pod, err := p.Get[corev1.Pod](p.Key())
	if err != nil {
		return nil, err
	}

	return &widgetPass{Pass: p, pod: pod}, nil
}

func observeImage(s *widgetPass) (reconcilex.Observation, error) {
	if s.Object().Spec.Image == "" {
		return reconcilex.Unhealthy(reasonNoImage, "spec.image is empty"), nil
	}

	return reconcilex.Healthy(reasonResolved, "Image %s", s.Object().Spec.Image), nil
}

func observePod(s *widgetPass) (reconcilex.Observation, error) {
	switch {
	case s.pod == nil:
		return reconcilex.Unhealthy(reasonPodMissing, "Pod does not exist"), nil
	case s.pod.Status.Phase != corev1.PodRunning:
		return reconcilex.Unhealthy(reasonPodPending, "Pod %s is %s", s.pod.Name, s.pod.Status.Phase), nil
	}

	return reconcilex.Healthy(reasonPodRunning, "Pod %s is running", s.pod.Name), nil
}

func startPod(s *widgetPass) (reconcilex.Observation, error) {
	if s.pod != nil {
		return reconcilex.Observation{}, nil
	}

	w := s.Object()
	pod := &corev1.Pod{
		Namespace: w.Namespace, Name: w.Name,
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: containerMain, Image: w.Spec.Image}},
		},
	}

	err := s.Create(pod)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	w.Status.PodName = pod.Name

	return reconcilex.Unhealthy(reasonPodPending, "Created Pod %s", pod.Name), nil
}

func observeOutdated(s *widgetPass) (reconcilex.Observation, error) {
	if s.pod != nil && s.pod.Spec.Containers[0].Image != s.Object().Spec.Image {
		return reconcilex.Unhealthy(reasonImageMoved, "Pod runs %s", s.pod.Spec.Containers[0].Image), nil
	}

	return reconcilex.Healthy(reasonUpToDate, "Pod runs the current image"), nil
}

func widgetConditionsOf(w *Widget) *[]metav1.Condition { return &w.Status.Conditions }

func widgetObservedGeneration(w *Widget) *int64 { return &w.Status.ObservedGeneration }

// podHandler is the Handler of PodReady: it reports the Pod and creates it.
// A Handler with dependencies, such as a client of an external system, holds
// them in its fields; the data of one pass stays in the pass state.
type podHandler struct{}

func (podHandler) Observe(s *widgetPass) (reconcilex.Observation, error) { return observePod(s) }

func (podHandler) Act(s *widgetPass) (reconcilex.Observation, error) { return startPod(s) }

// imageResolvedPhase reports spec.image. It has nothing to act on.
func imageResolvedPhase() *reconcilex.Phase[*widgetPass] {
	return &reconcilex.Phase[*widgetPass]{Owns: condImageResolved, Handler: reconcilex.ObserveFunc[*widgetPass](observeImage)}
}

// podReadyPhase reports the Pod and creates it once ImageResolved is healthy.
func podReadyPhase() *reconcilex.Phase[*widgetPass] {
	return &reconcilex.Phase[*widgetPass]{
		Owns:    condPodReady,
		Needs:   []string{condImageResolved},
		Handler: podHandler{},
	}
}

// outdatedPhase reports drift between the Pod and spec.image.
func outdatedPhase() *reconcilex.Phase[*widgetPass] {
	return &reconcilex.Phase[*widgetPass]{Owns: condOutdated, Handler: reconcilex.ObserveFunc[*widgetPass](observeOutdated)}
}

// widgetPhases returns the three widget phases followed by extra. A test that
// changes one of the three builds the slice itself.
func widgetPhases(extra ...*reconcilex.Phase[*widgetPass]) []*reconcilex.Phase[*widgetPass] {
	return append([]*reconcilex.Phase[*widgetPass]{imageResolvedPhase(), podReadyPhase(), outdatedPhase()}, extra...)
}

// newWidgetController builds the widget Controller from phases and the
// options the test passes. It adds no option of its own.
func newWidgetController(phases []*reconcilex.Phase[*widgetPass], opts ...reconcilex.ControllerOption[*Widget]) *reconcilex.Controller[*Widget, *widgetPass] {
	return reconcilex.NewController(widgetConditions(), widgetConditionsOf, newWidgetPass, phases, opts...)
}

// calls counts the writes a fake API server received, by verb.
type calls struct {
	mu     sync.Mutex
	counts map[string]int
}

func (c *calls) add(verb string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.counts == nil {
		c.counts = map[string]int{}
	}

	c.counts[verb]++
}

func (c *calls) get(verb string) int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.counts[verb]
}

func (c *calls) writes() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	total := 0
	for verb, n := range c.counts {
		if verb != "get" && verb != "list" && verb != "live-get" {
			total += n
		}
	}

	return total
}

// harness is a fake API server with write counting and optional faults.
// client is the reconciler's cached view and carries the faults; live is its
// uncached reader, which reads the fake API server as it is and counts its
// reads as "live-get".
type harness struct {
	t      *testing.T
	scheme *runtime.Scheme
	client client.Client
	live   client.Reader
	calls  *calls
	clock  *clocktesting.FakePassiveClock

	// faults replaces how the cached client answers a verb. A test sets it
	// before its first reconcile; a nil func passes the call through.
	faults interceptor.Funcs
}

func newHarness(t *testing.T, objs ...client.Object) *harness {
	t.Helper()

	h := &harness{
		t:      t,
		scheme: widgetScheme(t),
		calls:  &calls{},
		clock:  clocktesting.NewFakePassiveClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
	}

	base := fake.NewClientBuilder().
		WithScheme(h.scheme).
		WithStatusSubresource(&Widget{}, &corev1.Pod{}).
		WithObjects(objs...).
		Build()

	counting := interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			h.calls.add("get")
			if h.faults.Get != nil {
				return h.faults.Get(ctx, c, key, obj, opts...)
			}

			return c.Get(ctx, key, obj, opts...)
		},
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			h.calls.add("create")
			if h.faults.Create != nil {
				return h.faults.Create(ctx, c, obj, opts...)
			}

			return c.Create(ctx, obj, opts...)
		},
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			h.calls.add("update")
			if h.faults.Update != nil {
				return h.faults.Update(ctx, c, obj, opts...)
			}

			return c.Update(ctx, obj, opts...)
		},
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			h.calls.add("list")
			if h.faults.List != nil {
				return h.faults.List(ctx, c, list, opts...)
			}

			return c.List(ctx, list, opts...)
		},
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			h.calls.add("delete")
			if h.faults.Delete != nil {
				return h.faults.Delete(ctx, c, obj, opts...)
			}

			return c.Delete(ctx, obj, opts...)
		},
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			h.calls.add("patch")
			if h.faults.Patch != nil {
				return h.faults.Patch(ctx, c, obj, patch, opts...)
			}

			return c.Patch(ctx, obj, patch, opts...)
		},
		SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
			h.calls.add("status")
			if h.faults.SubResourcePatch != nil {
				return h.faults.SubResourcePatch(ctx, c, sub, obj, patch, opts...)
			}

			return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
		},
	}

	h.client = interceptor.NewClient(base, counting)
	h.live = interceptor.NewClient(base, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			h.calls.add("live-get")
			return c.Get(ctx, key, obj, opts...)
		},
	})

	return h
}

// reconciler builds the Reconciler of ctl on the fake API server, with the
// harness clock and live reader.
func (h *harness) reconciler[S any](ctl *reconcilex.Controller[*Widget, S], opts ...reconcilex.Option) *reconcilex.Reconciler[*Widget] {
	h.t.Helper()

	kube := reconcilex.NewKube(h.client, reconcilex.WithLiveReader(h.live), reconcilex.WithScheme(h.scheme))
	r, err := reconcilex.New("widget", kube, ctl, append([]reconcilex.Option{reconcilex.WithClock(h.clock)}, opts...)...)
	require.NoError(h.t, err)

	return r
}

// widget reads the Widget "w" from the fake API server.
func (h *harness) widget() *Widget {
	h.t.Helper()

	var w Widget
	require.NoError(h.t, h.client.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "w"}, &w))

	return &w
}

// reconcileWidget runs one pass over the Widget "w".
func reconcileWidget(t *testing.T, r *reconcilex.Reconciler[*Widget]) (ctrl.Result, error) {
	t.Helper()

	return r.Reconcile(context.Background(), reconcileRequest("w"))
}

func reconcileRequest(name string) ctrl.Request {
	return ctrl.Request{Namespace: testNamespace, Name: name}
}

func newWidget(name, image string) *Widget {
	return &Widget{
		Namespace:  "default",
		Name:       name,
		Generation: 1,
		Spec:       WidgetSpec{Image: image},
	}
}

func condition(t *testing.T, w *Widget, condType string) metav1.Condition {
	t.Helper()

	i := slices.IndexFunc(w.Status.Conditions, func(c metav1.Condition) bool { return c.Type == condType })
	require.GreaterOrEqual(t, i, 0, "condition %s is missing", condType)

	return w.Status.Conditions[i]
}

type stubManager struct {
	ctrl.Manager

	mapper  meta.RESTMapper
	indexer client.FieldIndexer
}

func (m *stubManager) GetRESTMapper() meta.RESTMapper {
	return m.mapper
}

func (m *stubManager) GetFieldIndexer() client.FieldIndexer {
	return m.indexer
}

// blockedFunc adapts a function to a reconcilex.Blocker.
type blockedFunc[S any] func(s S, need metav1.Condition) reconcilex.Observation

func (f blockedFunc[S]) Blocked(s S, need metav1.Condition) reconcilex.Observation {
	return f(s, need)
}

// steps returns a phase Handler with the steps that are not nil, so a test
// builds a phase from functions. A phase with one step uses
// reconcilex.ObserveFunc or reconcilex.ActFunc instead.
func steps[S any](
	observe func(S) (reconcilex.Observation, error),
	act func(S) (reconcilex.Observation, error),
	blocked func(S, metav1.Condition) reconcilex.Observation,
) any {
	o, a, b := reconcilex.ObserveFunc[S](observe), reconcilex.ActFunc[S](act), blockedFunc[S](blocked)

	switch {
	case observe != nil && act != nil && blocked != nil:
		return struct {
			reconcilex.ObserveFunc[S]
			reconcilex.ActFunc[S]
			blockedFunc[S]
		}{o, a, b}
	case observe != nil && act != nil:
		return struct {
			reconcilex.ObserveFunc[S]
			reconcilex.ActFunc[S]
		}{o, a}
	case observe != nil && blocked != nil:
		return struct {
			reconcilex.ObserveFunc[S]
			blockedFunc[S]
		}{o, b}
	case act != nil && blocked != nil:
		return struct {
			reconcilex.ActFunc[S]
			blockedFunc[S]
		}{a, b}
	case observe != nil:
		return o
	case act != nil:
		return a
	case blocked != nil:
		return b
	default:
		return nil
	}
}

// stepFuncs are the steps of a phase Handler, nil for a step it does not
// have.
type stepFuncs[S any] struct {
	observe func(S) (reconcilex.Observation, error)
	act     func(S) (reconcilex.Observation, error)
	blocked func(S, metav1.Condition) reconcilex.Observation
}

func stepsOf[S any](handler any) stepFuncs[S] {
	var f stepFuncs[S]

	if h, ok := handler.(reconcilex.PhaseHandler[S]); ok {
		f.observe = h.Observe
	}

	if h, ok := handler.(reconcilex.Actor[S]); ok {
		f.act = h.Act
	}

	if h, ok := handler.(reconcilex.Blocker[S]); ok {
		f.blocked = h.Blocked
	}

	return f
}

// withObserve returns handler with its Observe step replaced by observe.
func withObserve[S any](handler any, observe func(S) (reconcilex.Observation, error)) any {
	f := stepsOf[S](handler)
	return steps(observe, f.act, f.blocked)
}

// withAct returns handler with its Act step replaced by act.
func withAct[S any](handler any, act func(S) (reconcilex.Observation, error)) any {
	f := stepsOf[S](handler)
	return steps(f.observe, act, f.blocked)
}

// withBlocked returns handler with its Blocked step replaced by blocked.
func withBlocked[S any](handler any, blocked func(S, metav1.Condition) reconcilex.Observation) any {
	f := stepsOf[S](handler)
	return steps(f.observe, f.act, blocked)
}
