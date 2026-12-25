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
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
)

// Option configures a Reconciler.
type Option func(*options)

type options struct {
	clock    clock.PassiveClock
	recorder events.EventRecorder
	hooks    []*Hook
}

// WithClock sets the clock of Pass.Now. The default is the real clock.
func WithClock(clk clock.PassiveClock) Option {
	return func(o *options) {
		o.clock = clk
	}
}

// WithEventRecorder sets the recorder that emits the Events queued with
// Pass.Eventf. Without it, queued Events are dropped.
func WithEventRecorder(recorder events.EventRecorder) Option {
	return func(o *options) {
		o.recorder = recorder
	}
}

// Reconciler runs the phase table of one object kind. It implements
// reconcile.Reconciler. Build one per controller with New, at setup, so its
// expectations and stale-read guard live as long as the controller does.
//
// One pass:
//
//  1. Reads the object from the cache. A resourceVersion this controller
//     already wrote past ends the pass at once.
//  2. While the object is being deleted, runs the WithFinalizer hook and removes the
//     finalizer once it reports done. Without a finalizer to hold, it runs
//     the WithObserveDeletion hook when the controller sets it.
//  3. Otherwise adds the finalizer, builds the pass state, and runs the
//     phases in order. A phase error ends the pass.
//  4. Derives Ready, and sets status.observedGeneration after a complete
//     pass.
//  5. Writes status once, with an optimistic lock, only when it changed, and
//     then emits the queued Events and runs the WithStatusWritten hook.
//  6. Returns the earliest RequeueAt deadline, or the error with backoff.
//
// Hooks registered with WithHooks see the pass and each phase step.
type Reconciler[T client.Object] struct {
	name  string
	kube  *Kube
	clock clock.PassiveClock
	rec   events.EventRecorder

	conditions           *ConditionSet
	conditionsOf         func(T) *[]metav1.Condition
	observedGenerationOf func(T) *int64
	finalizer            string
	finalize             func(*Pass[T]) (bool, error)
	observeDeletion      func(*Pass[T]) error
	statusWritten        func(p *Pass[T], before, after T)
	runPhases            func(*Pass[T]) error
	// hooks is nil without WithHooks.
	hooks *hookSet

	exp    expectations
	stale  staleGuard
	passes atomic.Uint64
}

// New checks c and returns its Reconciler. name identifies the controller in
// errors. A table that fails Controller.Validate is an error, so call New
// when the controller starts.
func New[T client.Object, S any](name string, kube *Kube, ctl *Controller[T, S], opts ...Option) (*Reconciler[T], error) {
	err := ctl.Validate()
	if err != nil {
		return nil, fmt.Errorf("controller %s: %w", name, err)
	}

	if kube == nil || kube.cached == nil {
		return nil, errors.New("controller " + name + ": Kube has no client")
	}

	var cfg options
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	r := &Reconciler[T]{
		name:                 name,
		kube:                 kube,
		clock:                ClockOrReal(cfg.clock),
		rec:                  cfg.recorder,
		conditions:           ctl.conditions,
		conditionsOf:         ctl.conditionsOf,
		observedGenerationOf: ctl.observedGenerationOf,
		finalizer:            ctl.finalizer,
		finalize:             ctl.finalize,
		observeDeletion:      ctl.observeDeletion,
		statusWritten:        ctl.statusWritten,
		hooks:                newHookSet(name, cfg.hooks),
	}
	r.runPhases = func(p *Pass[T]) error {
		return runTable(p, r.conditions, r.conditionsOf(p.obj), ctl)
	}

	return r, nil
}

// Reconcile runs one pass over the object named by req.
func (r *Reconciler[T]) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	if r.hooks == nil {
		res, _, err := r.reconcile(ctx, req)
		return res, err
	}

	var run passRun

	ctx = r.hooks.startPass(ctx, req.NamespacedName, &run)
	res, end, err := r.reconcile(ctx, req)

	end.RequeueAfter = res.RequeueAfter
	end.Err = err
	if err != nil {
		end.Outcome = OutcomeError
	}

	r.hooks.endPass(&run, end)

	return res, err
}

// reconcile runs one pass and reports how it ended, for the hooks.
func (r *Reconciler[T]) reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, PassResult, error) {
	obj := newObject[T]()

	skipped := PassResult{Outcome: OutcomeSkipped}

	err := r.kube.cached.Get(ctx, req.NamespacedName, obj)
	if err != nil {
		if apierrors.IsNotFound(err) {
			r.stale.forget(req.NamespacedName)
			return ctrl.Result{}, skipped, nil
		}

		return ctrl.Result{}, skipped, fmt.Errorf("get cached %T %s: %w", obj, req.NamespacedName, err)
	}

	if r.stale.isStale(req.NamespacedName, obj.GetResourceVersion()) {
		logf.FromContext(ctx).V(1).Info("Skipped pass over a cached object older than the last write", "resourceVersion", obj.GetResourceVersion())
		return ctrl.Result{}, skipped, nil
	}

	before, ok := obj.DeepCopyObject().(T)
	if !ok {
		return ctrl.Result{}, skipped, fmt.Errorf("deep copy %T for pass", obj)
	}

	pass := &Pass[T]{
		Context:    ctx,
		kube:       r.kube,
		exp:        &r.exp,
		recorder:   r.rec,
		hooks:      r.hooks,
		obj:        obj,
		read:       before,
		before:     before,
		generation: obj.GetGeneration(),
		now:        r.clock.Now(),
		serial:     r.passes.Add(1),
		outcome:    OutcomeSkipped,
	}
	defer func() { r.stale.record(req.NamespacedName, pass.superseded) }()

	var res ctrl.Result

	if !obj.GetDeletionTimestamp().IsZero() {
		res, err = r.reconcileDeletion(pass)
	} else {
		res, err = r.reconcileLive(pass)
	}

	return res, PassResult{
		Outcome:       pass.outcome,
		StatusWritten: pass.statusWritten,
		Conflict:      pass.conflict,
	}, err
}

func (r *Reconciler[T]) reconcileLive(pass *Pass[T]) (ctrl.Result, error) {
	var passErr error

	if r.finalizer != "" && !controllerutil.ContainsFinalizer(pass.obj, r.finalizer) {
		passErr = pass.PatchObject(func(obj T) { controllerutil.AddFinalizer(obj, r.finalizer) })
		if apierrors.IsNotFound(passErr) {
			// The object was deleted before it held the finalizer, so there
			// is nothing to finalize and no status to write.
			return ctrl.Result{}, nil
		}
	}

	if passErr == nil {
		passErr = r.runPhases(pass)
	}

	if conflict, err := endOnConflict(passErr); conflict {
		pass.endOnConflict()
		return ctrl.Result{}, err
	}

	conds := r.conditionsOf(pass.obj)
	ready := r.conditions.DeriveReady(*conds, pass.generation, passErr == nil, passErr)

	// A phase that changed spec through PatchObject moved the object past
	// the generation the pass observed. Ready keeps describing the observed
	// generation, and is not True for it on an object that is already newer.
	if current := pass.obj.GetGeneration(); current != pass.generation && ready.Status == metav1.ConditionTrue {
		ready.Status = metav1.ConditionUnknown
		ready.Reason = ReasonNotObserved
		ready.Message = fmt.Sprintf("Generation %d has not been observed", current)
	}

	setCondition(conds, ready, pass.now)
	pass.outcome = readyOutcome(ready)

	if passErr == nil && r.observedGenerationOf != nil {
		*r.observedGenerationOf(pass.obj) = pass.generation
	}

	return r.finish(pass, passErr)
}

func (r *Reconciler[T]) reconcileDeletion(pass *Pass[T]) (ctrl.Result, error) {
	if r.finalizer == "" || !controllerutil.ContainsFinalizer(pass.obj, r.finalizer) {
		if r.observeDeletion == nil {
			return ctrl.Result{}, nil
		}

		// Others keep the object, so the pass waits for them.
		pass.outcome = OutcomeBlocked

		return r.finish(pass, r.observeDeletion(pass))
	}

	done, err := r.finalize(pass)
	if conflict, conflictErr := endOnConflict(err); conflict {
		pass.endOnConflict()
		return ctrl.Result{}, conflictErr
	}

	if err != nil || !done {
		pass.outcome = OutcomeBlocked
		return r.finish(pass, err)
	}

	err = pass.PatchObject(func(obj T) { controllerutil.RemoveFinalizer(obj, r.finalizer) })

	switch {
	case err == nil:
		pass.outcome = OutcomeHealthy
		r.recorded(pass)

		return ctrl.Result{}, nil
	case apierrors.IsNotFound(err):
		pass.outcome = OutcomeHealthy
		return ctrl.Result{}, nil
	case isOnlyConflict(err):
		pass.endOnConflict()
		return ctrl.Result{}, nil
	default:
		return ctrl.Result{}, fmt.Errorf("remove finalizer %s: %w", r.finalizer, err)
	}
}

// endOnConflict reports whether passErr is a lost optimistic lock of
// PatchObject or WriteAhead, which ends the pass without a status write, and
// the error the pass returns then.
func endOnConflict(passErr error) (bool, error) {
	if _, conflict := errors.AsType[*statusConflictError](passErr); !conflict {
		return false, nil
	}

	// NOTICE: a conflict means another write moved the object on. Its
	// watch event starts the next pass, so writing again from this stale
	// snapshot would only conflict a second time.
	if isOnlyConflict(passErr) {
		return true, nil
	}

	return true, passErr
}

// finish writes status, emits Events, and maps the pass to a result.
func (r *Reconciler[T]) finish(pass *Pass[T], passErr error) (ctrl.Result, error) {
	r.conditions.removeUndeclared(r.conditionsOf(pass.obj))

	writeErr := pass.writeStatus()

	switch {
	case writeErr == nil:
		r.recorded(pass)
	case isOnlyConflict(writeErr):
		// NOTICE: see reconcileLive. The competing write wakes the next pass.
		pass.conflict = true
		writeErr = nil
	case apierrors.IsNotFound(writeErr):
		writeErr = nil
	}

	err := errors.Join(passErr, writeErr)
	if err != nil {
		return ctrl.Result{}, err
	}

	if pass.requeueAt.IsZero() {
		return ctrl.Result{}, nil
	}

	// Measure from the end of the pass, not from Pass.Now: the time the
	// phases took after setting the deadline would otherwise push the next
	// pass past it.
	//
	// Source: https://github.com/kubernetes-sigs/controller-runtime/blob/v0.25.3/pkg/internal/controller/controller.go#L498
	// NOTICE: controller-runtime requeues only for a positive RequeueAfter,
	// so a deadline the pass outlasted becomes the smallest positive one.
	return ctrl.Result{RequeueAfter: max(pass.requeueAt.Sub(r.clock.Now()), time.Nanosecond)}, nil
}

// recorded runs what waits for the status of the pass to be recorded: the
// queued Events, and the WithStatusWritten hook when the pass wrote status.
func (r *Reconciler[T]) recorded(pass *Pass[T]) {
	pass.emitEvents()

	if pass.statusWritten && r.statusWritten != nil {
		r.statusWritten(pass, pass.read, pass.obj)
	}
}

// runTable builds the pass state and runs the phases in order.
func runTable[T client.Object, S any](pass *Pass[T], set *ConditionSet, conds *[]metav1.Condition, ctl *Controller[T, S]) error {
	state, err := ctl.newState(pass)
	if err != nil {
		if pass.hooks != nil {
			reportSkipped(pass, ctl.phases)
		}

		return fmt.Errorf("build pass state: %w", err)
	}

	for i, phase := range ctl.phases {
		others := otherOwnedConditions(set, *conds, phase.Owns)
		pass.checkOwnership = func() error { return enforceOtherOwnedConditions(set, conds, others) }

		// The check runs after a failed phase too: the status write at the
		// end of the pass would otherwise store what the phase changed.
		// A single phase error stays unjoined: isOnlyConflict reads a
		// joined error as more than a lost optimistic lock.
		err := runPhase(pass, set, conds, state, phase)
		ownErr := pass.checkOwnership()
		if ownErr != nil {
			err = errors.Join(err, ownErr)
		}

		pass.checkOwnership = nil

		if err != nil {
			if pass.hooks != nil {
				reportSkipped(pass, ctl.phases[i+1:])
			}

			return fmt.Errorf("phase %s: %w", phase.name(), err)
		}
	}

	return nil
}

// ErrConditionNotOwned is the error of a phase that changed a condition that
// another phase owns. Each declared condition has one owner, so the reason on
// it always comes from the same phase.
var ErrConditionNotOwned = errors.New("phase changed a condition it does not own")

// otherOwnedConditions returns a copy of each declared condition in conds
// that the phase owning owns does not own, keyed by type. A missing
// condition maps to nil.
//
// NOTICE: Ready and retained conditions are left out on purpose. A phase may
// project Ready in memory for a later phase to read, and the runner derives
// Ready again at the end of the pass.
func otherOwnedConditions(set *ConditionSet, conds []metav1.Condition, owns string) map[string]*metav1.Condition {
	others := make(map[string]*metav1.Condition, len(set.Types))
	for _, t := range set.Types {
		if t.Name != owns {
			others[t.Name] = ownedCondition(conds, t.Name)
		}
	}

	return others
}

// enforceOtherOwnedConditions returns an error wrapping ErrConditionNotOwned
// when a condition in before changed in conds, and puts every such condition
// back as it was in before, so the change never reaches status.
func enforceOtherOwnedConditions(set *ConditionSet, conds *[]metav1.Condition, before map[string]*metav1.Condition) error {
	var changed []string

	for _, t := range set.Types {
		prev, ok := before[t.Name]
		if !ok || sameCondition(prev, ownedCondition(*conds, t.Name)) {
			continue
		}

		changed = append(changed, t.Name)

		if prev == nil {
			meta.RemoveStatusCondition(conds, t.Name)

			continue
		}

		// SetStatusCondition would keep the changed LastTransitionTime when
		// only the status went back, so the condition is replaced whole.
		meta.RemoveStatusCondition(conds, t.Name)
		*conds = append(*conds, *prev.DeepCopy())
	}

	if len(changed) == 0 {
		return nil
	}

	return fmt.Errorf("condition %s: %w", strings.Join(changed, ", "), ErrConditionNotOwned)
}

// sameCondition reports whether a and b are the same condition, with
// LastTransitionTime compared at whole seconds.
//
// NOTICE: a status write inside a phase (WriteAhead, PatchObject) replaces
// the object with the copy the API server returns, and metav1.Time is
// serialized with second precision, so an unchanged condition comes back
// with its time truncated.
// Source: https://github.com/kubernetes/apimachinery/blob/v0.37.4/pkg/apis/meta/v1/time.go#L162-L173
func sameCondition(a, b *metav1.Condition) bool {
	if a == nil || b == nil {
		return a == b
	}

	return a.Type == b.Type &&
		a.Status == b.Status &&
		a.ObservedGeneration == b.ObservedGeneration &&
		a.Reason == b.Reason &&
		a.Message == b.Message &&
		a.LastTransitionTime.Unix() == b.LastTransitionTime.Unix()
}

func runPhase[T client.Object, S any](pass *Pass[T], set *ConditionSet, conds *[]metav1.Condition, state S, phase *Phase[S]) error {
	report := func(o Observation) {
		if phase.Owns != "" && !o.IsZero() {
			setCondition(conds, set.build(phase.Owns, o, pass.generation), pass.now)
		}
	}
	// reportFailure reports a Fail on the owned condition and says whether
	// err was one.
	reportFailure := func(err error) bool {
		phaseErr, ok := errors.AsType[*PhaseError](err)
		if ok {
			report(Unhealthy(phaseErr.Reason, "%s", phaseErr.Err.Error()))
		}

		return ok
	}

	var observed Observation

	hooked := pass.hooks != nil
	observer, actor := phase.observer(), phase.actor()

	if observer != nil {
		var err error

		observed, err = observeStep(pass, state, phase.name(), observer, actor != nil)
		if err != nil {
			if !errors.Is(err, errZeroObservation) {
				reportFailure(err)
			}

			return err
		}

		// Needs are read from conds below, so a need that Observe changed
		// must fail the phase before it can let Act run.
		if pass.checkOwnership != nil {
			err := pass.checkOwnership()
			if err != nil {
				return err
			}
		}
	}

	if need, blocked := firstUnhealthyNeed(set, *conds, phase.Needs, pass.generation); blocked {
		if hooked && actor != nil {
			pass.reportStep(phase.name(), StepAct, OutcomeBlocked)
		}

		if !observed.IsHealthy() {
			pass.observing = phase.name()
			observed = blockedObservation(phase, state, need)
			pass.observing = ""
		}

		report(observed)

		return nil
	}

	if actor != nil {
		before := ownedCondition(*conds, phase.Owns)

		// step is used only when the pass has hooks.
		var step stepRun
		if hooked {
			pass.beginStep(phase.name(), StepAct, &step)
		}

		o, err := actor.Act(state)

		outcome := observationOutcome(observed)

		switch {
		case !o.IsZero():
			observed = o
			outcome = observationOutcome(o)
		case !equality.Semantic.DeepEqual(before, ownedCondition(*conds, phase.Owns)):
			// Act set its owned condition itself, typically to write it
			// ahead. The observation from before Act is older than it.
			observed = Observation{}
			outcome = conditionOutcome(set, ownedCondition(*conds, phase.Owns))
		}

		if hooked {
			if err != nil {
				outcome = OutcomeError
			}

			pass.endStep(&step, outcome, err)
		}

		if err != nil {
			// A Fail replaces the observation. Reporting both would flip the
			// condition twice and move LastTransitionTime on every retry of
			// the same failure.
			if !reportFailure(err) {
				report(observed)
			}

			return err
		}
	}

	report(observed)

	return nil
}

// errZeroObservation is the error of an Observe step that reported nothing.
var errZeroObservation = errors.New("observe step returned the zero Observation")

// stepOutcome is the outcome of a step that returned o and err.
func stepOutcome(o Observation, err error) Outcome {
	if err != nil {
		return OutcomeError
	}

	return observationOutcome(o)
}

// ownedCondition returns a copy of the condition named owns, or nil.
func ownedCondition(conds []metav1.Condition, owns string) *metav1.Condition {
	if owns == "" {
		return nil
	}

	if c := meta.FindStatusCondition(conds, owns); c != nil {
		return c.DeepCopy()
	}

	return nil
}

func blockedObservation[S any](ph *Phase[S], state S, need metav1.Condition) Observation {
	if blocker := ph.blocker(); blocker != nil {
		if o := blocker.Blocked(state, need); !o.IsZero() {
			return o
		}
	}

	if need.Message == "" {
		return Unhealthy(ReasonBlocked, "Waiting for %s", need.Type)
	}

	return Unhealthy(ReasonBlocked, "Waiting for %s: %s", need.Type, need.Message)
}

// firstUnhealthyNeed returns the first need that is not healthy in this pass.
// A need its phase has not set for generation counts as not healthy.
func firstUnhealthyNeed(set *ConditionSet, conds []metav1.Condition, needs []string, generation int64) (metav1.Condition, bool) {
	for _, need := range needs {
		c := meta.FindStatusCondition(conds, need)
		if c == nil {
			return metav1.Condition{Type: need}, true
		}

		if c.ObservedGeneration != generation || !set.IsHealthy(*c) {
			return *c, true
		}
	}

	return metav1.Condition{}, false
}

// setCondition stores c. meta.SetStatusCondition keeps LastTransitionTime when
// the status does not change, so setting the same values again changes
// nothing and the pass writes nothing.
func setCondition(conds *[]metav1.Condition, c metav1.Condition, now time.Time) {
	c.LastTransitionTime = metav1.NewTime(now)
	meta.SetStatusCondition(conds, c)
}
