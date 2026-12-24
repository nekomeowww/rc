package bench

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/dynamicinformer"
	toolscache "k8s.io/client-go/tools/cache"
)

// WorkspaceResource is the Workspace API resource. The benchmark uses the
// dynamic client so it reads only metadata, spec.desiredState, and the Ready
// condition, and keeps compiling while the typed API changes.
var WorkspaceResource = schema.GroupVersionResource{
	Group:    "workspaces.rc.ayaka.io",
	Version:  "v1alpha1",
	Resource: "workspaces",
}

// Predicate reports whether a Workspace reached a state. obj is nil once the
// Workspace is gone.
type Predicate func(obj *unstructured.Unstructured) bool

// Tracker watches the Workspaces of one namespace and timestamps the moment
// each one reaches a waited-for state. A watch avoids the up to one polling
// interval of error that a kubectl poll adds to each latency.
type Tracker struct {
	mu      sync.Mutex
	objects map[string]*unstructured.Unstructured
	waiters map[*waiter]struct{}
}

type waiter struct {
	name      string
	predicate Predicate
	done      chan time.Time
}

// StartTracker starts a Workspace informer in namespace and waits for its
// first sync. It stops when ctx ends.
func StartTracker(ctx context.Context, client dynamic.Interface, namespace string) (*Tracker, error) {
	tracker := &Tracker{
		objects: map[string]*unstructured.Unstructured{},
		waiters: map[*waiter]struct{}{},
	}

	factory := dynamicinformer.NewFilteredDynamicSharedInformerFactory(client, 0, namespace, nil)
	informer := factory.ForResource(WorkspaceResource).Informer()

	_, err := informer.AddEventHandler(toolscache.ResourceEventHandlerFuncs{
		AddFunc:    func(obj any) { tracker.observe(obj, false) },
		UpdateFunc: func(_, obj any) { tracker.observe(obj, false) },
		DeleteFunc: func(obj any) { tracker.observe(obj, true) },
	})
	if err != nil {
		return nil, fmt.Errorf("add Workspace event handler: %w", err)
	}

	factory.Start(ctx.Done())

	if !toolscache.WaitForCacheSync(ctx.Done(), informer.HasSynced) {
		return nil, errors.New("workspace informer did not sync")
	}

	return tracker, nil
}

// Wait returns the time at which the named Workspace first satisfied
// predicate. When it already does, Wait returns the current time.
func (t *Tracker) Wait(ctx context.Context, name string, predicate Predicate) (time.Time, error) {
	waiting := &waiter{name: name, predicate: predicate, done: make(chan time.Time, 1)}

	t.mu.Lock()
	if predicate(t.objects[name]) {
		t.mu.Unlock()
		return time.Now(), nil
	}

	t.waiters[waiting] = struct{}{}
	t.mu.Unlock()

	select {
	case at := <-waiting.done:
		return at, nil
	case <-ctx.Done():
		t.mu.Lock()
		delete(t.waiters, waiting)
		last := t.objects[name]
		t.mu.Unlock()

		return time.Time{}, fmt.Errorf("wait for Workspace %s: %w (last Ready condition: %s)", name, ctx.Err(), describeReady(last))
	}
}

func (t *Tracker) observe(obj any, deleted bool) {
	now := time.Now()

	if tombstone, ok := obj.(toolscache.DeletedFinalStateUnknown); ok {
		obj = tombstone.Obj
	}

	workspace, ok := obj.(*unstructured.Unstructured)
	if !ok {
		return
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	var current *unstructured.Unstructured
	if deleted {
		delete(t.objects, workspace.GetName())
	} else {
		current = workspace
		t.objects[workspace.GetName()] = workspace
	}

	for waiting := range t.waiters {
		if waiting.name == workspace.GetName() && waiting.predicate(current) {
			waiting.done <- now

			delete(t.waiters, waiting)
		}
	}
}

// readyState is the part of a Workspace Ready condition the predicates read.
type readyState struct {
	status             string
	reason             string
	observedGeneration int64
}

// readyCondition returns the Ready condition of a Workspace.
func readyCondition(obj *unstructured.Unstructured) (readyState, bool) {
	if obj == nil {
		return readyState{}, false
	}

	conditions, _, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	for _, item := range conditions {
		condition, ok := item.(map[string]any)
		if !ok || condition["type"] != "Ready" {
			continue
		}

		var state readyState

		state.status, _ = condition["status"].(string)
		state.reason, _ = condition["reason"].(string)

		switch generation := condition["observedGeneration"].(type) {
		case int64:
			state.observedGeneration = generation
		case float64:
			state.observedGeneration = int64(generation)
		}

		return state, true
	}

	return readyState{}, false
}

func describeReady(obj *unstructured.Unstructured) string {
	if obj == nil {
		return "Workspace not found"
	}

	state, found := readyCondition(obj)
	if !found {
		return "none"
	}

	return fmt.Sprintf("status=%s reason=%s observedGeneration=%d generation=%d", state.status, state.reason, state.observedGeneration, obj.GetGeneration())
}

// ReadyAt is true when the Ready condition is True for generation or later.
func ReadyAt(generation int64) Predicate {
	return func(obj *unstructured.Unstructured) bool {
		state, found := readyCondition(obj)
		return found && state.status == "True" && state.observedGeneration >= generation
	}
}

// SuspendedAt is true when the Ready condition reports the Suspended reason
// for generation or later.
func SuspendedAt(generation int64) Predicate {
	return func(obj *unstructured.Unstructured) bool {
		state, found := readyCondition(obj)
		return found && state.reason == "Suspended" && state.observedGeneration >= generation
	}
}

// Gone is true once the Workspace no longer exists.
func Gone(obj *unstructured.Unstructured) bool {
	return obj == nil
}
