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
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

const nextLoopDelay = time.Millisecond

// Give the informer time to observe the winning write before re-reading the
// object. A watch event may wake the controller sooner.
const statusConflictDelay = 250 * time.Millisecond

// Keep the API error inspectable by checkpoint callers. Only optimistic
// status writes through Scope qualify for a fresh pass.
type statusConflictError struct{ error }

func (e *statusConflictError) Unwrap() error { return e.error }

// ErrNextLoop signals that the current reconcile pass mutated state and should
// stop immediately and re-run on the next loop without counting as an error.
var ErrNextLoop = errors.New("reconcile next loop")

// ErrStop signals that the current reconcile pass has converged and should stop
// executing remaining steps without requeuing or recording an error.
var ErrStop = errors.New("reconcile done")

type requeueAfterError struct {
	after time.Duration
}

func (e *requeueAfterError) Error() string {
	return fmt.Sprintf("requeue after %s", e.after)
}

// RequeueAfter returns a control-flow error that instructs Runner to stop the
// current reconcile pass and requeue after d without recording an error.
func RequeueAfter(d time.Duration) error {
	if d <= 0 {
		return ErrNextLoop
	}

	return &requeueAfterError{
		after: d,
	}
}

// RequeueUntil stops until deadline. A zero deadline continues the chain.
// Pass the request clock as now to keep timer calculations deterministic.
func RequeueUntil(now, deadline time.Time) error {
	if deadline.IsZero() {
		return nil
	}

	return RequeueAfter(delayUntil(now, deadline))
}

func delayUntil(now, deadline time.Time) time.Duration {
	if remaining := deadline.Sub(now); remaining > 0 {
		return remaining
	}

	return nextLoopDelay
}

// NextLoop returns a control-flow error that instructs Runner to stop the
// current reconcile pass and re-run shortly without recording an error.
func NextLoop() error {
	return ErrNextLoop
}

// Stop returns a control-flow error that instructs Runner to stop running
// subsequent steps and finish the reconcile pass cleanly without requeuing.
func Stop() error {
	return ErrStop
}

// Terminal wraps err as a controller-runtime TerminalError so the workqueue
// logs and records the failure without retrying until a new event arrives.
func Terminal(err error) error {
	if err == nil {
		return nil
	}

	return fmt.Errorf("terminal reconcile error: %w", reconcile.TerminalError(err))
}

// ConditionError signals a structured domain rejection or precondition failure
// that maps onto a status condition without triggering controller-runtime
// error backoff. When RequeueAfter is positive, Runner requeues after that
// duration; otherwise it finishes cleanly until a new watch event arrives.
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

// Reject reports a permanent condition to the runner and waits for a watch event.
func Reject(reason, message string) error {
	return PermanentRejection(reason, message)
}

// PermanentRejection returns a ConditionError that does not requeue until a
// new watch event arrives.
func PermanentRejection(reason, message string) *ConditionError {
	return &ConditionError{
		Reason:  reason,
		Message: message,
	}
}

// RetryableRejection returns a ConditionError that requeues after the given
// duration. Non-positive durations are clamped to nextLoopDelay.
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
func IsControlError(err error) bool {
	_, ok := classifyControl(err)
	return ok
}

// ResultFromError translates control signals at the controller-runtime boundary.
// When a hook joins control signals, keep the earliest requested wake-up.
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
		if errors.Is(err, ErrNextLoop) {
			return nextLoopDelay, true
		}

		return 0, errors.Is(err, ErrStop)
	}
}
