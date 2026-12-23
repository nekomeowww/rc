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
	"time"

	ctrl "sigs.k8s.io/controller-runtime"
)

const nextLoopDelay = time.Millisecond

// Give the informer time to observe the winning write before re-reading the
// object. A watch event may wake the controller sooner.
const statusConflictDelay = 250 * time.Millisecond

// Keep the API error inspectable by checkpoint callers. Only optimistic
// status writes through Scope qualify for a fresh pass.
type statusConflictError struct{ error }

func (e *statusConflictError) Unwrap() error { return e.error }

// errNextLoop signals that the current reconcile pass mutated state and should
// stop immediately and re-run on the next loop without counting as an error.
var errNextLoop = errors.New("reconcile next loop")

// errStop signals that the current reconcile pass has converged and should stop
// executing remaining steps without requeuing or recording an error.
var errStop = errors.New("reconcile done")

type requeueAfterError struct {
	after time.Duration
}

func (e *requeueAfterError) Error() string {
	return fmt.Sprintf("requeue after %s", e.after)
}

// RequeueAfter returns a control-flow error that instructs Runner to stop the
// current reconcile pass and requeue after d without recording an error.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use Pass.RequeueAt for a real deadline, and watches for everything else.
func RequeueAfter(d time.Duration) error {
	if d <= 0 {
		return errNextLoop
	}

	return &requeueAfterError{
		after: d,
	}
}

// NextLoop returns a control-flow error that instructs Runner to stop the
// current reconcile pass and re-run shortly without recording an error.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use a watch on the object the pass waits for.
func NextLoop() error {
	return errNextLoop
}

// Stop returns a control-flow error that instructs Runner to stop running
// subsequent steps and finish the reconcile pass cleanly without requeuing.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use an Unhealthy Observation; the phase table decides what runs.
func Stop() error {
	return errStop
}

// ConditionError signals a structured domain rejection or precondition failure
// that maps onto a status condition without triggering controller-runtime
// error backoff. When RequeueAfter is positive, Runner requeues after that
// duration; otherwise it finishes cleanly until a new watch event arrives.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use Fail, or an Unhealthy Observation.
type ConditionError struct {
	Reason       string
	Message      string
	RequeueAfter time.Duration
	Err          error
}

// Error implements error.
func (e *ConditionError) Error() string {
	if e == nil {
		return ""
	}

	if e.Message != "" {
		if e.Reason != "" {
			return e.Reason + ": " + e.Message
		}

		return e.Message
	}

	if e.Err != nil {
		if e.Reason != "" {
			return e.Reason + ": " + e.Err.Error()
		}

		return e.Err.Error()
	}

	return e.Reason
}

// Unwrap returns the underlying cause error, if any.
func (e *ConditionError) Unwrap() error {
	if e == nil {
		return nil
	}

	return e.Err
}

// PermanentRejection returns a ConditionError that does not requeue until a
// new watch event arrives.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use an Unhealthy Observation.
func PermanentRejection(reason, message string) *ConditionError {
	return &ConditionError{
		Reason:  reason,
		Message: message,
	}
}

// RetryableRejection returns a ConditionError that requeues after the given
// duration. Non-positive durations are clamped to nextLoopDelay.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use an Unhealthy Observation and, for a real deadline, Pass.RequeueAt.
func RetryableRejection(reason, message string, after time.Duration) *ConditionError {
	if after <= 0 {
		after = nextLoopDelay
	}

	return &ConditionError{
		Reason:       reason,
		Message:      message,
		RequeueAfter: after,
	}
}

// IsControlError reports whether every branch of err is a control signal.
// A real failure joined with a wait or rejection must still reach the queue.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use plain errors; Reconciler has no control signals.
func IsControlError(err error) bool {
	_, ok := classifyControl(err)
	return ok
}

// ResultFromError translates control signals at the controller-runtime boundary.
// When a hook joins control signals, keep the earliest requested wake-up.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use Reconciler, which maps a pass to its result.
func ResultFromError(err error) (ctrl.Result, error) {
	delay, ok := classifyControl(err)
	if !ok {
		return ctrl.Result{}, err
	}

	return ctrl.Result{RequeueAfter: delay}, nil
}

// Inspect one node at a time. Recursive errors.As would select the first
// matching child of a join and hide failures or shorter waits in its siblings.
func classifyControl(err error) (time.Duration, bool) {
	switch signal := any(err).(type) {
	case *statusConflictError:
		return statusConflictDelay, true
	case *ConditionError:
		// A condition that wraps a real failure must still back off.
		if signal.Err != nil {
			if _, ok := classifyControl(signal.Err); !ok {
				return 0, false
			}
		}

		return max(0, signal.RequeueAfter), true
	case *requeueAfterError:
		return signal.after, true
	case interface{ Unwrap() []error }:
		branches := signal.Unwrap()

		var earliest time.Duration
		for _, branch := range branches {
			delay, ok := classifyControl(branch)
			if !ok {
				return 0, false
			}
			if delay > 0 && (earliest == 0 || delay < earliest) {
				earliest = delay
			}
		}

		return earliest, len(branches) > 0
	case interface{ Unwrap() error }:
		return classifyControl(signal.Unwrap())
	default:
		if errors.Is(err, errNextLoop) {
			return nextLoopDelay, true
		}

		return 0, errors.Is(err, errStop)
	}
}
