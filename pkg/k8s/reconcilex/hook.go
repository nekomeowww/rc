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
	"slices"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Hook observes the passes of a Reconciler and the steps of its phases, for
// tracing and metrics. Every field is optional. It is shaped like
// net/http/httptrace.ClientTrace.
//
// A hook cannot change what a pass does: it gets no next function, the runner
// ignores everything a hook returns except the context, and a hook must not
// write to the cluster or change the object. A Start func returns the context
// that the pass or step runs with, for example one that carries a span; nil
// keeps the context it got. The matching End func gets the context its own
// Start returned.
//
// With several hooks, the Start funcs run in list order and each gets the
// context the one before returned. The End funcs run in reverse order, so the
// hooks nest like deferred calls.
//
// Hook funcs run on the goroutine of the pass. Passes of different objects
// run at the same time, so a hook that keeps state must lock it.
type Hook struct {
	// PassStart runs when a pass starts, before the object is read.
	PassStart func(ctx context.Context, pass PassInfo) context.Context
	// PassEnd runs when the pass returns to controller-runtime.
	PassEnd func(ctx context.Context, pass PassInfo, result PassResult)
	// PhaseStart runs before the Observe or Act step of a phase.
	PhaseStart func(ctx context.Context, phase PhaseInfo) context.Context
	// PhaseEnd runs after the step. It also runs, right after PhaseStart,
	// for a step that is blocked or skipped and therefore does not run.
	PhaseEnd func(ctx context.Context, phase PhaseInfo, result PhaseResult)
}

// WithHooks adds hooks to the Reconciler. Without hooks, a pass does no work
// for them and allocates nothing for them.
func WithHooks(hooks ...*Hook) Option {
	return func(o *options) {
		for _, h := range hooks {
			if h != nil {
				o.hooks = append(o.hooks, h)
			}
		}
	}
}

// PassInfo names a pass.
type PassInfo struct {
	// Controller is the name the Reconciler was built with.
	Controller string
	// Key is the namespace and name of the reconciled object.
	//
	// NOTICE: Key is for traces and logs. Never use it as a metric
	// attribute: one series per object grows without bound.
	Key client.ObjectKey
}

// PassResult is how a pass ended.
type PassResult struct {
	// Outcome is OutcomeError when the pass returned an error, and
	// OutcomeSkipped when it ran no phase and no deletion hook: the object
	// is gone, the cache holds a copy older than the last write, or the
	// object is being deleted and this controller does not hold it.
	// Otherwise a live pass reports the Ready it derived (OutcomeHealthy,
	// OutcomeUnhealthy, or OutcomeUnknown), and a deletion pass reports
	// OutcomeHealthy once the finalizer is removed and OutcomeBlocked while
	// it waits. A pass that ended on a conflict before it derived Ready
	// reports OutcomeUnknown.
	Outcome Outcome
	// Duration is the time from PassStart to PassEnd, without the hooks.
	Duration time.Duration
	// StatusWritten reports that the pass wrote status, at the end or with
	// Pass.WriteAhead.
	StatusWritten bool
	// Conflict reports that a write of the reconciled object lost its
	// optimistic lock, so the pass ended without writing more. The watch
	// event of the competing write starts the next pass.
	Conflict bool
	// RequeueAfter is the requeue the pass returned, or zero.
	RequeueAfter time.Duration
	// Err is the error the pass returned, or nil.
	Err error
}

// PhaseInfo names one step of one phase.
type PhaseInfo struct {
	// Controller is the name the Reconciler was built with.
	Controller string
	// Phase is the name of the table row: Phase.Name, or Phase.Owns.
	Phase string
	// Step is StepObserve or StepAct.
	Step Step
}

// PhaseResult is how one step of a phase ended.
type PhaseResult struct {
	// Outcome is the health the step reported, OutcomeError when it
	// returned an error, OutcomeBlocked when Act did not run because a need
	// is not healthy, and OutcomeSkipped when the step did not run because
	// an earlier step ended the pass with an error. An Act step that reports
	// no observation and owns no condition reports OutcomeHealthy.
	Outcome Outcome
	// Duration is the time the step ran, without the hooks. It is zero for
	// a blocked or skipped step.
	Duration time.Duration
	// APICalls counts the requests the step sent to the API server through
	// Pass methods: every write, and every live read. Reads from the cache
	// are not requests and are not counted.
	//
	// NOTICE: calls made through Pass.Kube() bypass the Pass and are not
	// counted, and a live read without WithLiveReader reads the cache but is
	// still counted.
	APICalls int
	// Err is the error the step returned, or nil.
	Err error
}

// Step is a step of a phase.
type Step int

const (
	// StepObserve is the Observe step, which only reads.
	StepObserve Step = iota + 1
	// StepAct is the Act step, which writes.
	StepAct
)

// String returns "Observe" or "Act".
func (s Step) String() string {
	switch s {
	case StepObserve:
		return "Observe"
	case StepAct:
		return "Act"
	default:
		return "Unknown"
	}
}

// Outcome is how a pass or a step ended. See PassResult.Outcome and
// PhaseResult.Outcome.
type Outcome int

const (
	// OutcomeHealthy reports a healthy observation or Ready=True.
	OutcomeHealthy Outcome = iota + 1
	// OutcomeUnhealthy reports an unhealthy observation or Ready=False.
	OutcomeUnhealthy
	// OutcomeUnknown reports an Unknown observation or Ready=Unknown.
	OutcomeUnknown
	// OutcomeBlocked reports an Act step that waits for a need, or a
	// deletion that waits.
	OutcomeBlocked
	// OutcomeSkipped reports a step or pass that did not run.
	OutcomeSkipped
	// OutcomeError reports a step or pass that returned an error.
	OutcomeError
)

// String returns the outcome in lower case, for example "healthy", so it can
// be a metric attribute value as it is.
func (o Outcome) String() string {
	switch o {
	case OutcomeHealthy:
		return "healthy"
	case OutcomeUnhealthy:
		return "unhealthy"
	case OutcomeUnknown:
		return "unknown"
	case OutcomeBlocked:
		return "blocked"
	case OutcomeSkipped:
		return "skipped"
	case OutcomeError:
		return "error"
	default:
		return "unset"
	}
}

// hookSet is the hooks of one Reconciler. A Reconciler without hooks has a
// nil *hookSet, so a pass checks one pointer and does nothing else for them.
type hookSet struct {
	controller string
	hooks      []*Hook
}

// newHookSet returns the hooks of the controller named controller, or nil
// when there are none.
func newHookSet(controller string, hooks []*Hook) *hookSet {
	if len(hooks) == 0 {
		return nil
	}

	return &hookSet{
		controller: controller,
		hooks:      hooks,
	}
}

// inlineHooks is how many hooks keep their contexts without an allocation.
// The manager registers two: tracing and metering.
const inlineHooks = 4

// hookContexts holds the context each hook's Start returned, for its End.
type hookContexts struct {
	inline [inlineHooks]context.Context
	more   []context.Context
}

func (c *hookContexts) set(i int, ctx context.Context) {
	if i < inlineHooks {
		c.inline[i] = ctx //nolint:fatcontext // keeps each hook's own context for its End; nothing nests here
		return
	}

	c.more = append(c.more, ctx)
}

func (c *hookContexts) get(i int) context.Context {
	if i < inlineHooks {
		return c.inline[i]
	}

	return c.more[i-inlineHooks]
}

// passRun is one pass seen by the hooks.
type passRun struct {
	info  PassInfo
	start time.Time
	ctxs  hookContexts
}

func (s *hookSet) startPass(ctx context.Context, key client.ObjectKey, run *passRun) context.Context {
	run.info = PassInfo{
		Controller: s.controller,
		Key:        key,
	}

	for i, h := range s.hooks {
		if h.PassStart != nil {
			if next := h.PassStart(ctx, run.info); next != nil {
				ctx = next //nolint:fatcontext // each hook starts from the context the one before returned, by contract
			}
		}

		run.ctxs.set(i, ctx)
	}

	run.start = time.Now()

	return ctx
}

func (s *hookSet) endPass(run *passRun, res PassResult) {
	res.Duration = time.Since(run.start)

	for i, h := range slices.Backward(s.hooks) {
		if h.PassEnd != nil {
			h.PassEnd(run.ctxs.get(i), run.info, res)
		}
	}
}

// stepRun is one phase step seen by the hooks.
type stepRun struct {
	info  PhaseInfo
	outer context.Context
	start time.Time
	calls int
	ctxs  hookContexts
}

// beginStep runs the PhaseStart hooks and makes the pass run the step with
// the context they returned, so the requests of the step carry it.
func (p *Pass[T]) beginStep(phase string, step Step, run *stepRun) {
	run.info = PhaseInfo{
		Controller: p.hooks.controller,
		Phase:      phase,
		Step:       step,
	}
	run.outer = p.Context

	ctx := p.Context
	for i, h := range p.hooks.hooks {
		if h.PhaseStart != nil {
			if next := h.PhaseStart(ctx, run.info); next != nil {
				ctx = next //nolint:fatcontext // see startPass
			}
		}

		run.ctxs.set(i, ctx)
	}

	p.Context = ctx
	run.calls = p.apiCalls
	run.start = time.Now()
}

// endStep runs the PhaseEnd hooks in reverse order and gives the pass its
// context back.
func (p *Pass[T]) endStep(run *stepRun, outcome Outcome, err error) {
	res := PhaseResult{
		Outcome:  outcome,
		Duration: time.Since(run.start),
		APICalls: p.apiCalls - run.calls,
		Err:      err,
	}
	if outcome == OutcomeBlocked || outcome == OutcomeSkipped {
		res.Duration = 0
	}

	for i, h := range slices.Backward(p.hooks.hooks) {
		if h.PhaseEnd != nil {
			h.PhaseEnd(run.ctxs.get(i), run.info, res)
		}
	}

	p.Context = run.outer
}

// reportStep reports a step that does not run.
func (p *Pass[T]) reportStep(phase string, step Step, outcome Outcome) {
	var run stepRun

	p.beginStep(phase, step, &run)
	p.endStep(&run, outcome, nil)
}

// observeStep runs the Observe step of the phase named name and reports it.
// A step that fails skips the Act step of the phase, when it has one, which
// is reported too.
func observeStep[T client.Object, S any](p *Pass[T], state S, name string, observer PhaseHandler[S], acts bool) (Observation, error) {
	var run stepRun

	if p.hooks != nil {
		p.beginStep(name, StepObserve, &run)
	}

	p.observing = name
	observed, err := observer.Observe(state)
	p.observing = ""
	if err == nil && observed.IsZero() {
		err = errZeroObservation
	}

	if p.hooks != nil {
		p.endStep(&run, stepOutcome(observed, err), err)

		if err != nil && acts {
			p.reportStep(name, StepAct, OutcomeSkipped)
		}
	}

	return observed, err
}

// reportSkipped reports every step of phases as skipped.
func reportSkipped[T client.Object, S any](p *Pass[T], phases []*Phase[S]) {
	for _, phase := range phases {
		if phase.observer() != nil {
			p.reportStep(phase.name(), StepObserve, OutcomeSkipped)
		}

		if phase.actor() != nil {
			p.reportStep(phase.name(), StepAct, OutcomeSkipped)
		}
	}
}

// observationOutcome is the outcome of a step that reported o.
func observationOutcome(o Observation) Outcome {
	switch o.health {
	case healthUnhealthy:
		return OutcomeUnhealthy
	case healthUnknown:
		return OutcomeUnknown
	default:
		return OutcomeHealthy
	}
}

// conditionOutcome is the outcome of a step that set c itself.
func conditionOutcome(set *ConditionSet, c *metav1.Condition) Outcome {
	switch {
	case c == nil:
		return OutcomeHealthy
	case c.Status == metav1.ConditionUnknown:
		return OutcomeUnknown
	case set.IsHealthy(*c):
		return OutcomeHealthy
	default:
		return OutcomeUnhealthy
	}
}

// readyOutcome is the outcome of a live pass that derived ready.
func readyOutcome(ready metav1.Condition) Outcome {
	switch ready.Status {
	case metav1.ConditionTrue:
		return OutcomeHealthy
	case metav1.ConditionFalse:
		return OutcomeUnhealthy
	default:
		return OutcomeUnknown
	}
}

// managerWithHooks is a ctrl.Manager that carries the hooks AttachHooks
// attached to it.
type managerWithHooks struct {
	ctrl.Manager

	hooks []*Hook
}

// AttachHooks returns mgr carrying hooks. Hand the result to every
// SetupWithManager, which passes WithManagerHooks(mgr) to New, so the manager
// setup registers the hooks of every controller in one place. Attaching to a
// manager that already carries hooks adds to them.
func AttachHooks(mgr ctrl.Manager, hooks ...*Hook) ctrl.Manager {
	attached := &managerWithHooks{Manager: mgr}
	if inner, ok := mgr.(*managerWithHooks); ok {
		attached.Manager = inner.Manager
		attached.hooks = append(attached.hooks, inner.hooks...)
	}

	for _, h := range hooks {
		if h != nil {
			attached.hooks = append(attached.hooks, h)
		}
	}

	return attached
}

// WithManagerHooks adds the hooks that AttachHooks attached to mgr. A
// manager without attached hooks adds none.
func WithManagerHooks(mgr ctrl.Manager) Option {
	attached, ok := mgr.(*managerWithHooks)
	if !ok {
		return nil
	}

	return WithHooks(attached.hooks...)
}
