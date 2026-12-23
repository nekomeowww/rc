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

package reconcilex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/clock"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type pendingEvent struct {
	related   client.Object
	eventType string
	reason    string
	action    string
	message   string
}

// ScopeOption configures a per-reconcile Scope.
type ScopeOption[T client.Object] func(*Scope[T])

// WithScopeEventRecorder attaches an events.k8s.io/v1 EventRecorder to a Scope.
func WithScopeEventRecorder[T client.Object](recorder events.EventRecorder) ScopeOption[T] {
	return func(s *Scope[T]) {
		s.recorder = recorder
	}
}

// WithScopeOptimisticLock enables resourceVersion optimistic locking on status
// merge patches flushed through Scope.
func WithScopeOptimisticLock[T client.Object]() ScopeOption[T] {
	return func(s *Scope[T]) {
		s.optimisticLock = true
	}
}

// WithScopeOnStatusCommitted registers a callback invoked after every
// successful status patch with the pre-patch and post-patch snapshots.
func WithScopeOnStatusCommitted[T client.Object](fn func(before, after T)) ScopeOption[T] {
	return func(s *Scope[T]) {
		s.onStatusCommitted = fn
	}
}

// WithScopeClock configures the passive clock used by Scope.Clock, Scope.Now,
// and Scope.RequeueUntil. A nil clock falls back to clock.RealClock{}.
func WithScopeClock[T client.Object](clk clock.PassiveClock) ScopeOption[T] {
	return func(s *Scope[T]) {
		s.clock = ClockOrReal(clk)
	}
}

// Scope holds the per-reconcile state for a single Kubernetes object: the
// live mutable object, its last-committed snapshot, the entry generation, a
// Kube handle, clock, requeue hint, and queued Kubernetes events.
type Scope[T client.Object] struct {
	obj               T
	before            T
	generation        int64
	kube              *Kube
	clock             clock.PassiveClock
	requeueAfter      time.Duration
	recorder          events.EventRecorder
	optimisticLock    bool
	onStatusCommitted func(before, after T)
	pendingEvents     []pendingEvent
}

// NewScope creates a Scope snapshotting obj as the initial persisted baseline.
func NewScope[T client.Object](obj T, kube *Kube, opts ...ScopeOption[T]) (*Scope[T], error) {
	before, ok := obj.DeepCopyObject().(T)
	if !ok {
		return nil, fmt.Errorf("deep copy %T for reconcile scope", obj)
	}

	s := &Scope[T]{
		obj:        obj,
		before:     before,
		generation: obj.GetGeneration(),
		kube:       kube,
		clock:      ClockOrReal(nil),
	}

	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}

	return s, nil
}

// Object returns the mutable reconciled object.
func (s *Scope[T]) Object() T {
	return s.obj
}

// Key returns the namespace/name key of the reconciled object.
func (s *Scope[T]) Key() client.ObjectKey {
	return client.ObjectKeyFromObject(s.obj)
}

// Generation returns the object's generation captured when the reconcile began.
func (s *Scope[T]) Generation() int64 {
	return s.generation
}

// Kube returns the Kube client handle bound to this reconcile pass.
func (s *Scope[T]) Kube() *Kube {
	return s.kube
}

// Clock returns the passive clock configured for this reconcile pass.
func (s *Scope[T]) Clock() clock.PassiveClock {
	return ClockOrReal(s.clock)
}

// Now returns the current time from this reconcile pass's clock.
func (s *Scope[T]) Now() time.Time {
	return s.Clock().Now()
}

// RequeueAfter records a non-short-circuiting requeue hint on the scope.
// Non-positive durations are ignored. When called multiple times, the earliest
// positive duration wins.
func (s *Scope[T]) RequeueAfter(d time.Duration) {
	if d <= 0 {
		return
	}

	if s.requeueAfter <= 0 || d < s.requeueAfter {
		s.requeueAfter = d
	}
}

// RequeueUntil records a non-short-circuiting requeue hint for the remaining
// duration until deadline relative to s.Now(). A zero deadline is ignored; a
// deadline at or before s.Now() schedules nextLoopDelay.
func (s *Scope[T]) RequeueUntil(deadline time.Time) {
	if deadline.IsZero() {
		return
	}

	s.RequeueAfter(delayUntil(s.Now(), deadline))
}

// PendingRequeueAfter returns the earliest positive requeue hint recorded on
// the scope, or zero when none has been recorded.
func (s *Scope[T]) PendingRequeueAfter() time.Duration {
	return s.requeueAfter
}

// EnsureOwned creates or merge-patches desired owned by the reconciled object.
func (s *Scope[T]) EnsureOwned(ctx context.Context, desired client.Object, mutate func() error) (bool, error) {
	return s.kube.EnsureOwned(ctx, s.obj, desired, mutate)
}

// EnsureOwnedOne creates or merge-patches desired owned by the reconciled
// object with a typed mutation callback.
func (s *Scope[T]) EnsureOwnedOne[Child client.Object](
	ctx context.Context,
	desired Child,
	mutate func(Child) error,
) (bool, error) {
	return s.kube.EnsureOwnedBy(ctx, s.obj, desired, mutate)
}

// Adopt transfers ownership of target to the reconciled object using CAS Update.
func (s *Scope[T]) Adopt[Child client.Object](
	ctx context.Context,
	target Child,
	mutate func(Child) error,
) error {
	return s.kube.AdoptInto(ctx, s.obj, target, mutate)
}

// RecordEvent queues a decision Kubernetes Event to be emitted once the next
// Checkpoint or end-of-reconcile Flush succeeds. If the status patch fails
// (for example on a 409 Conflict), queued events are not emitted. For
// already-completed side effects (fact events), use EmitEvent instead.
func (s *Scope[T]) RecordEvent(eventType, reason, action, msgFmt string, args ...any) {
	s.pendingEvents = append(s.pendingEvents, pendingEvent{
		eventType: eventType,
		reason:    reason,
		action:    action,
		message:   fmt.Sprintf(msgFmt, args...),
	})
}

// RecordRelatedEvent queues a decision Kubernetes Event referencing both the
// reconciled object and a related object to be emitted once the next
// Checkpoint or Flush succeeds. For already-completed side effects, use
// EmitRelatedEvent instead.
func (s *Scope[T]) RecordRelatedEvent(related client.Object, eventType, reason, action, msgFmt string, args ...any) {
	s.pendingEvents = append(s.pendingEvents, pendingEvent{
		related:   related,
		eventType: eventType,
		reason:    reason,
		action:    action,
		message:   fmt.Sprintf(msgFmt, args...),
	})
}

// EmitEvent immediately emits a fact Kubernetes Event for an already-completed
// side effect without waiting for Checkpoint or Flush, so it is not dropped if
// a subsequent status patch fails with a 409 Conflict.
func (s *Scope[T]) EmitEvent(eventType, reason, action, msgFmt string, args ...any) {
	if s.recorder == nil {
		return
	}

	s.recorder.Eventf(s.obj, nil, eventType, reason, action, msgFmt, args...)
}

// EmitRelatedEvent immediately emits a fact Kubernetes Event referencing both
// the reconciled object and related for an already-completed side effect.
func (s *Scope[T]) EmitRelatedEvent(related client.Object, eventType, reason, action, msgFmt string, args ...any) {
	if s.recorder == nil {
		return
	}

	s.recorder.Eventf(s.obj, related, eventType, reason, action, msgFmt, args...)
}

// RefreshLive re-reads the reconciled object from the uncached APIReader and
// resets both the live object and baseline snapshot.
func (s *Scope[T]) RefreshLive(ctx context.Context, newObj func() T) error {
	fresh := newObj()

	err := s.kube.GetLive(ctx, s.Key(), fresh)
	if err != nil {
		return err
	}

	before, ok := fresh.DeepCopyObject().(T)
	if !ok {
		return fmt.Errorf("deep copy %T after live refresh", fresh)
	}

	s.obj = fresh
	s.before = before

	return nil
}

// Checkpoint immediately persists any pending metadata/spec and status diffs
// against the last committed snapshot, then emits queued events. Use Checkpoint
// before irreversible side effects (such as deleting a Pod/PVC or invoking an
// external RPC) that must not run unless status is durably recorded first.
func (s *Scope[T]) Checkpoint(ctx context.Context) error {
	return s.flush(ctx, false)
}

// Flush persists any remaining metadata/spec and status diffs at the end of a
// reconcile pass and emits queued events. NotFound errors are ignored because
// the object may have been garbage-collected after finalization.
func (s *Scope[T]) Flush(ctx context.Context) error {
	return s.flush(ctx, true)
}

func (s *Scope[T]) syncBefore() error {
	before, ok := s.obj.DeepCopyObject().(T)
	if !ok {
		return fmt.Errorf("deep copy %T to sync baseline", s.obj)
	}

	s.before = before

	return nil
}

func (s *Scope[T]) statusPatchError(err error) error {
	patchErr := fmt.Errorf("patch status %s: %w", s.Key(), err)
	// IsConflict searches joined errors. Only classify a single cause, so a
	// client that joins an unrelated failure still returns it to the queue.
	_, joined := errors.AsType[interface {
		error
		Unwrap() []error
	}](err)
	if s.optimisticLock && !joined && apierrors.IsConflict(err) {
		return &statusConflictError{patchErr}
	}

	return patchErr
}

func (s *Scope[T]) flush(ctx context.Context, ignoreNotFound bool) error {
	hasObjectChange, hasStatusChange, err := diffObjectAndStatus(s.before, s.obj)
	if err != nil {
		return fmt.Errorf("compute reconcile patch diff for %s: %w", s.Key(), err)
	}

	if hasObjectChange {
		patchTarget, ok := s.obj.DeepCopyObject().(T)
		if !ok {
			return fmt.Errorf("deep copy %T for object patch", s.obj)
		}

		err := s.kube.Client().Patch(ctx, patchTarget, client.MergeFrom(s.before))
		if err != nil {
			if ignoreNotFound && apierrors.IsNotFound(err) {
				s.pendingEvents = nil
				return nil
			}

			return fmt.Errorf("patch object %s: %w", s.Key(), err)
		}

		newBefore, ok := patchTarget.DeepCopyObject().(T)
		if !ok {
			return fmt.Errorf("deep copy %T after object patch", patchTarget)
		}

		s.before = newBefore

		if !hasStatusChange {
			s.obj = patchTarget
		} else {
			s.obj.SetResourceVersion(patchTarget.GetResourceVersion())
			s.obj.SetGeneration(patchTarget.GetGeneration())
			s.obj.SetFinalizers(patchTarget.GetFinalizers())
			s.obj.SetLabels(patchTarget.GetLabels())
			s.obj.SetAnnotations(patchTarget.GetAnnotations())
		}
	}

	if hasStatusChange {
		prevBefore := s.before

		var patch client.Patch
		if s.optimisticLock {
			patch = client.MergeFromWithOptions(s.before, client.MergeFromWithOptimisticLock{})
		} else {
			patch = client.MergeFrom(s.before)
		}

		err := s.kube.Client().Status().Patch(ctx, s.obj, patch)
		if err != nil {
			if ignoreNotFound && apierrors.IsNotFound(err) {
				s.pendingEvents = nil
				return nil
			}

			return s.statusPatchError(err)
		}

		err = s.syncBefore()
		if err != nil {
			return err
		}

		if s.onStatusCommitted != nil {
			s.onStatusCommitted(prevBefore, s.before)
		}
	}

	s.emitPendingEvents()

	return nil
}

func (s *Scope[T]) emitPendingEvents() {
	if len(s.pendingEvents) == 0 {
		return
	}

	if s.recorder != nil {
		for _, ev := range s.pendingEvents {
			s.recorder.Eventf(s.obj, ev.related, ev.eventType, ev.reason, ev.action, "%s", ev.message)
		}
	}

	s.pendingEvents = nil
}

func diffObjectAndStatus(before, current client.Object) (bool, bool, error) {
	data, err := client.MergeFrom(before).Data(current)
	if err != nil {
		return false, false, fmt.Errorf("build merge patch diff: %w", err)
	}

	var top map[string]json.RawMessage

	err = json.Unmarshal(data, &top)
	if err != nil {
		return false, false, fmt.Errorf("decode merge patch diff: %w", err)
	}

	var hasObjectChange, hasStatusChange bool

	for key := range top {
		if key == "status" {
			hasStatusChange = true
			continue
		}

		hasObjectChange = true
	}

	return hasObjectChange, hasStatusChange, nil
}
