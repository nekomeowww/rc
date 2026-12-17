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

// ErrNextLoop signals that the current reconcile pass mutated state and should
// stop immediately and re-run on the next loop without counting as an error.
var ErrNextLoop = errors.New("reconcile next loop")

// ErrDone signals that the current reconcile pass has converged and should stop
// executing remaining steps without requeuing or recording an error.
var ErrDone = errors.New("reconcile done")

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

// NextLoop returns a control-flow error that instructs Runner to stop the
// current reconcile pass and re-run shortly without recording an error.
func NextLoop() error {
	return ErrNextLoop
}

// Done returns a control-flow error that instructs Runner to stop running
// subsequent steps and finish the reconcile pass cleanly without requeuing.
func Done() error {
	return ErrDone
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

// IsControlError reports whether err is a non-failure control-flow signal
// produced by RequeueAfter, NextLoop, Done, or ConditionError.
func IsControlError(err error) bool {
	if err == nil {
		return false
	}

	_, isRequeue := errors.AsType[*requeueAfterError](err)
	_, isCondition := errors.AsType[*ConditionError](err)

	return errors.Is(err, ErrDone) || errors.Is(err, ErrNextLoop) || isRequeue || isCondition
}

// ResultFromError translates a single-error reconcile return value into a
// controller-runtime (ctrl.Result, error) pair.
func ResultFromError(err error) (ctrl.Result, error) {
	if err == nil || errors.Is(err, ErrDone) {
		return ctrl.Result{}, nil
	}

	if condErr, ok := errors.AsType[*ConditionError](err); ok {
		if condErr.RequeueAfter > 0 {
			return ctrl.Result{
				RequeueAfter: condErr.RequeueAfter,
			}, nil
		}

		return ctrl.Result{}, nil
	}

	if requeueErr, ok := errors.AsType[*requeueAfterError](err); ok {
		return ctrl.Result{
			RequeueAfter: requeueErr.after,
		}, nil
	}

	if errors.Is(err, ErrNextLoop) {
		return ctrl.Result{
			RequeueAfter: nextLoopDelay,
		}, nil
	}

	return ctrl.Result{}, err
}
