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
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"

	"github.com/samber/lo"
	"golang.org/x/exp/collection/set"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Phase is one row of a controller's phase table. It owns at most one
// condition, names the conditions it needs and the earlier phases whose pass
// state it reads, and names the Handler that runs its steps:
//
//   - Observe always runs and reads only from the cache. Its Observation
//     becomes the owned condition, so a healthy child keeps a healthy
//     condition even while another phase waits.
//   - Act runs only when every condition in Needs is healthy. It makes the
//     writes. It may return a newer Observation, which replaces the observed
//     one, or the zero Observation to keep it. When Act sets its owned
//     condition itself, as it does to write that condition ahead, the zero
//     Observation keeps the condition Act set, also when Act fails.
//
// When a need is not healthy, Act does not run. If the observation is not
// healthy either, the condition reports ReasonBlocked and names the need, or
// the Handler's Blocked step decides what to report.
//
// A housekeeping phase, such as history pruning, owns no condition: it sets
// Name, and its Handler is an Actor only.
//
// An error from Observe or Act ends the pass: the later phases do not run,
// not even their Observe step. Status is still written, unless the error is a
// conflict of PatchObject or WriteAhead, and Ready is not True after such a
// pass. An unhealthy need is not an error and does not stop the
// later phases.
//
// A Phase is a row of code in the controller table, not a status.phase value.
// reconcilex writes no phase field; it reports state with conditions, as the
// Kubernetes API conventions ask.
type Phase[S any] struct {
	// Name identifies the phase in errors. It defaults to Owns and is
	// required when Owns is empty.
	Name string
	// Owns is the condition type this phase sets, or empty.
	Owns string
	// Needs lists the conditions that must be healthy before Act runs. Each
	// must be owned by an earlier phase of the table.
	Needs []string
	// After names the earlier phases, by their Name or, when Name is empty,
	// by their Owns, that write a value into the pass state that this phase
	// reads. It declares that order, so the table shows the dependency and a
	// reordered table fails Validate. After only orders: it never gates Act
	// and never changes an observation. Use Needs to wait for a condition.
	// The owner of a condition in Needs already runs earlier, so After need
	// not name it again.
	//
	// A writer that is skipped, blocked, or that does not write in this pass
	// leaves the value as newState built it, so every value passed through
	// After must have a zero value that is safe to read.
	After []string
	// Handler runs the steps of the phase. When Owns is set, it is a
	// PhaseHandler[S], and it may also be an Actor[S] and a Blocker[S]. A
	// housekeeping phase, with Owns empty, has an Actor[S] that is neither a
	// PhaseHandler[S] nor a Blocker[S]. Validate checks which steps the
	// Handler has and that it holds no nil func or pointer, so a Handler for
	// another state type fails at startup.
	//
	// Handler is shared by every pass, also by concurrent ones, so it holds
	// only long-lived dependencies, such as clients and clocks. Data of one
	// pass belongs in S.
	Handler any
}

// PhaseHandler is the Observe step of a phase that owns a condition. Observe
// reads the cache and reports the owned condition. It must not write: the
// Pass write methods fail with ErrWriteInObserve while it runs.
type PhaseHandler[S any] interface {
	Observe(s S) (Observation, error)
}

// Actor is the Act step of a phase. Act runs only when every need of the
// phase is healthy, and makes the writes.
type Actor[S any] interface {
	Act(s S) (Observation, error)
}

// Blocker decides the observation a phase reports while a need is not
// healthy and the observation is not healthy either. need is the first need
// that is not healthy. The zero Observation reports the default
// ReasonBlocked observation. Like Observe, Blocked must not write.
type Blocker[S any] interface {
	Blocked(s S, need metav1.Condition) Observation
}

// ObserveFunc adapts a function to a PhaseHandler, for a phase that only
// reports and needs no dependencies.
type ObserveFunc[S any] func(s S) (Observation, error)

// Observe calls f(s).
func (f ObserveFunc[S]) Observe(s S) (Observation, error) {
	return f(s)
}

// ActFunc adapts a function to an Actor, for a housekeeping phase that needs
// no dependencies.
type ActFunc[S any] func(s S) (Observation, error)

// Act calls f(s).
func (f ActFunc[S]) Act(s S) (Observation, error) {
	return f(s)
}

func (p *Phase[S]) name() string {
	if p.Name != "" {
		return p.Name
	}

	return p.Owns
}

// observer returns the Observe step of the phase, or nil.
func (p *Phase[S]) observer() PhaseHandler[S] {
	h, _ := p.Handler.(PhaseHandler[S])

	return h
}

// actor returns the Act step of the phase, or nil.
func (p *Phase[S]) actor() Actor[S] {
	h, _ := p.Handler.(Actor[S])

	return h
}

// blocker returns the Blocked step of the phase, or nil.
func (p *Phase[S]) blocker() Blocker[S] {
	h, _ := p.Handler.(Blocker[S])

	return h
}

// Controller describes how to reconcile one object kind: its conditions, its
// phase table, and the hooks the runner calls around them. Build one with
// NewController; New checks it with Validate.
type Controller[T client.Object, S any] struct {
	conditions           *ConditionSet
	conditionsOf         func(T) *[]metav1.Condition
	newState             func(*Pass[T]) (S, error)
	phases               []*Phase[S]
	observedGenerationOf func(T) *int64
	finalizer            string
	finalize             func(*Pass[T]) (done bool, err error)
	observeDeletion      func(*Pass[T]) error
	statusWritten        func(p *Pass[T], before, after T)
}

// ControllerOption sets an optional hook of a Controller.
//
// NOTICE: these options are separate from the Reconciler Option because each
// hook is typed on T. Go infers T from the hook passed to WithFinalizer and
// its siblings, but it could not infer T for an option such as WithClock that
// takes no T-typed argument.
type ControllerOption[T client.Object] func(*controllerHooks[T])

type controllerHooks[T client.Object] struct {
	observedGenerationOf func(T) *int64
	finalizer            string
	finalize             func(*Pass[T]) (bool, error)
	observeDeletion      func(*Pass[T]) error
	statusWritten        func(p *Pass[T], before, after T)
}

// NewController returns the Controller of one object kind.
//
//   - conditions is the condition vocabulary. Every declared type needs
//     exactly one owning phase.
//   - conditionsOf returns the object's status.conditions slice.
//   - newState builds the state the phases of one pass share, usually a
//     struct that embeds the *Pass and holds cached observations.
//   - phases run in order, top to bottom.
//
// The Controller keeps the pointers it is given and never changes what they
// point to. The caller must not change them either once the Controller is
// built: New validates the table once, and every pass reads the same one.
func NewController[T client.Object, S any](conditions *ConditionSet, conditionsOf func(T) *[]metav1.Condition, newState func(*Pass[T]) (S, error), phases []*Phase[S], opts ...ControllerOption[T]) *Controller[T, S] {
	var hooks controllerHooks[T]
	for _, opt := range opts {
		if opt != nil {
			opt(&hooks)
		}
	}

	return &Controller[T, S]{
		conditions:           conditions,
		conditionsOf:         conditionsOf,
		newState:             newState,
		phases:               phases,
		observedGenerationOf: hooks.observedGenerationOf,
		finalizer:            hooks.finalizer,
		finalize:             hooks.finalize,
		observeDeletion:      hooks.observeDeletion,
		statusWritten:        hooks.statusWritten,
	}
}

// WithFinalizer adds finalizer before the first pass and removes it once
// finalize reports done. While the object is being deleted, finalize runs
// instead of the phases; until it is done, the pass waits for a watch event or
// a deadline set with RequeueAt. Kinds without cleanup leave it out.
func WithFinalizer[T client.Object](finalizer string, finalize func(*Pass[T]) (done bool, err error)) ControllerOption[T] {
	return func(h *controllerHooks[T]) {
		h.finalizer = finalizer
		h.finalize = finalize
	}
}

// WithObservedGeneration sets how to reach the object's
// status.observedGeneration, for kinds that have one. The runner sets it
// after a complete pass.
func WithObservedGeneration[T client.Object](observedGenerationOf func(T) *int64) ControllerOption[T] {
	return func(h *controllerHooks[T]) {
		h.observedGenerationOf = observedGenerationOf
	}
}

// WithObserveDeletion runs observe instead of the phases while the object is
// being deleted and this controller holds no finalizer on it, for kinds that
// others keep, for example foreground garbage collection. observe reports why
// the object still exists by changing status in memory; the runner writes it
// once. It must not write. Without it, such objects are skipped.
func WithObserveDeletion[T client.Object](observe func(*Pass[T]) error) ControllerOption[T] {
	return func(h *controllerHooks[T]) {
		h.observeDeletion = observe
	}
}

// WithStatusWritten runs written after a pass wrote a status change, with the
// same rule as the Events queued with Pass.Eventf: only once the write
// succeeded, right where the queued Events are emitted. It does not run when
// status did not change, when a write conflicted or failed, or when the pass
// ended on a conflict. A pass that wrote status with Pass.WriteAhead and had
// nothing left to write at the end counts as a pass that wrote status.
//
// before is the object as the pass read it from the cache, and after is the
// object as the pass wrote it. Use it for facts that must follow recorded
// status only, such as metrics of lifecycle transitions: a transition seen
// in a pass whose write conflicted is seen again by the next pass. written
// must not change before or after, and must not write to the cluster.
func WithStatusWritten[T client.Object](written func(p *Pass[T], before, after T)) ControllerOption[T] {
	return func(h *controllerHooks[T]) {
		h.statusWritten = written
	}
}

// Validate checks the phase table against the condition set: every declared
// condition has exactly one owner, every owner and need names a declared
// condition, a need is owned by an earlier phase and an After entry names an
// earlier phase (which also rules out cycles), phase names are unique, and
// every Handler has the steps its row needs. New calls it, so a bad table
// fails when the controller starts.
func (c *Controller[T, S]) Validate() error {
	errs := []error{c.conditions.validate()}

	// Validate reads every other part of the Controller, so a nil Controller,
	// condition set, condition type, or phase panics here, at startup.
	// Validate never calls conditionsOf or newState: a nil one would only
	// panic later, in a live pass, so it is reported here.
	if c.conditionsOf == nil {
		errs = append(errs, errors.New("conditionsOf is nil; build the Controller with NewController"))
	}

	if c.newState == nil {
		errs = append(errs, errors.New("newState is nil; build the Controller with NewController"))
	}

	if (c.finalizer == "") != (c.finalize == nil) {
		errs = append(errs, errors.New("WithFinalizer needs both a finalizer name and a finalize function"))
	}

	// owners maps each owned condition to the phase that owns it.
	owners := make(map[string]string, len(c.phases))
	names := make(set.Set[string], len(c.phases))
	// all holds every phase name, so an After entry that points down the
	// table is told apart from one that names no phase.
	all := set.Of(lo.Map(c.phases, func(phase *Phase[S], _ int) string { return phase.name() })...)

	for i, phase := range c.phases {
		name := phase.name()
		if name == "" {
			errs = append(errs, errors.New("phase "+strconv.Itoa(i)+": set Owns or Name"))
			name = "#" + strconv.Itoa(i)
		}

		if !names.Insert(name) {
			errs = append(errs, errors.New("phase "+name+": name is used twice"))
		}

		errs = append(errs, c.validatePhase(name, phase, owners)...)
		errs = append(errs, validateAfter(name, phase.After, names, all)...)

		if phase.Owns == "" {
			continue
		}

		if prev, dup := owners[phase.Owns]; dup {
			errs = append(errs, errors.New("phase "+name+": condition "+phase.Owns+" is already owned by phase "+prev))
			continue
		}

		owners[phase.Owns] = name
	}

	unowned := lo.Filter(c.conditions.Types, func(t *ConditionType, _ int) bool {
		_, owned := owners[t.Name]
		return !owned
	})
	errs = append(errs, lo.Map(unowned, func(t *ConditionType, _ int) error {
		return errors.New("condition " + t.Name + " has no owning phase")
	})...)

	return errors.Join(errs...)
}

// validatePhase checks one phase. owners holds the conditions owned by the
// phases above it.
func (c *Controller[T, S]) validatePhase(name string, phase *Phase[S], owners map[string]string) []error {
	prefix := "phase " + name + ": "
	errs := make([]error, 0)

	if _, ok := c.conditions.find(phase.Owns); phase.Owns != "" && !ok {
		errs = append(errs, errors.New(prefix+"owns undeclared condition "+phase.Owns))
	}

	observer, actor, blocker := phase.observer(), phase.actor(), phase.blocker()

	switch {
	case phase.Handler == nil:
		errs = append(errs, errors.New(prefix+"has no Handler"))
	case isNilValue(phase.Handler):
		errs = append(errs, fmt.Errorf("%sits Handler is a nil %T", prefix, phase.Handler))
	case phase.Owns != "":
		if observer == nil {
			errs = append(errs, fmt.Errorf("%sowns %s but its Handler %T has no Observe step", prefix, phase.Owns, phase.Handler))
		}
	default:
		if observer != nil || blocker != nil {
			errs = append(errs, fmt.Errorf("%sowns no condition, so its Handler %T must not have an Observe or Blocked step", prefix, phase.Handler))
		}

		if actor == nil {
			errs = append(errs, fmt.Errorf("%sowns no condition and its Handler %T has no Act step", prefix, phase.Handler))
		}
	}

	for i, need := range phase.Needs {
		_, declared := c.conditions.find(need)
		_, earlier := owners[need]

		switch {
		case slices.Contains(phase.Needs[:i], need):
			errs = append(errs, errors.New(prefix+"needs "+need+" twice"))
		case need == phase.Owns:
			errs = append(errs, errors.New(prefix+"needs its own condition "+need))
		case !declared:
			errs = append(errs, errors.New(prefix+"needs unknown condition "+need))
		case !earlier:
			errs = append(errs, errors.New(prefix+"needs "+need+", which no earlier phase owns (needs must point up the table, so cycles are impossible)"))
		}
	}

	return errs
}

// validateAfter checks the After entries of the phase name. earlier holds the
// names of the phases above it and the phase itself; all holds every name.
func validateAfter(name string, after []string, earlier, all set.Set[string]) []error {
	prefix := "phase " + name + ": "
	errs := make([]error, 0)

	for i, entry := range after {
		switch {
		case slices.Contains(after[:i], entry):
			errs = append(errs, errors.New(prefix+"runs after "+entry+" twice"))
		case entry == name:
			errs = append(errs, errors.New(prefix+"runs after its own phase"))
		case earlier.Contains(entry):
		case all.Contains(entry):
			errs = append(errs, errors.New(prefix+"runs after "+entry+", which is a later phase (After must point up the table, so cycles are impossible)"))
		default:
			errs = append(errs, errors.New(prefix+"runs after unknown phase "+entry))
		}
	}

	return errs
}

// isNilValue reports whether v, a non-nil interface, holds a nil func,
// pointer, map, channel, slice, or interface, such as ObserveFunc[S](nil).
// Its step assertions succeed, so only this check catches it before a pass
// calls it.
func isNilValue(v any) bool {
	value := reflect.ValueOf(v)

	switch value.Kind() {
	case reflect.Func, reflect.Pointer, reflect.Map, reflect.Chan, reflect.Slice, reflect.Interface:
		return value.IsNil()
	default:
		return false
	}
}

// PhaseError is a phase failure that also names the reason to report on the
// phase's condition. The error still reaches the work queue, so the pass is
// retried with backoff.
type PhaseError struct {
	Reason string
	Err    error
}

// Fail returns err as a *PhaseError with reason. The phase's condition
// becomes unhealthy with reason and err's message, and err goes to the work
// queue with backoff. A nil err returns nil.
func Fail(reason string, err error) error {
	if err == nil {
		return nil
	}

	return &PhaseError{
		Reason: reason,
		Err:    err,
	}
}

// Error implements error.
func (e *PhaseError) Error() string {
	return e.Reason + ": " + e.Err.Error()
}

// Unwrap returns the underlying failure.
func (e *PhaseError) Unwrap() error {
	return e.Err
}
