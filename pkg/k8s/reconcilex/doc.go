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

// Package reconcilex runs controller-runtime reconcilers as a table of
// phases that own conditions, free of project-specific CRD coupling.
//
// A controller declares a ConditionSet and a Controller phase table, and New
// turns it into a Reconciler. Each pass reads from the cache, runs every
// phase's Observe step, runs an Act step only when the conditions it needs
// are healthy, derives Ready, and writes status once at the end. Pass gives
// phases typed Kubernetes access that reads the controller's own writes.
// See the package example and README.md.
//
// # The model
//
// The reconciled object is the object a Reconciler is for. A child is an
// object a pass creates or claims with the reconciled object as its
// controller owner.
//
// A pass is one call of Reconcile. It reads the object from the cache, runs
// the finalize hook instead of the phases while the object is deleted, runs
// the phases top to bottom otherwise, derives Ready, writes status once, and
// returns the earliest RequeueAt deadline or the error.
//
// A Phase is one row of the table, and its Handler runs the steps: Observe
// (PhaseHandler) always runs and only reads; Act (Actor) runs when every
// condition in Needs is healthy and makes the writes. A Phase is a row of
// code in the controller table, not a status.phase value.
// reconcilex writes no phase field; it reports state with conditions, as the
// Kubernetes API conventions ask.
//
// Every declared condition has exactly one owning phase, and a phase that
// changes a condition another phase owns fails with ErrConditionNotOwned.
// The runner checks after Observe, before WriteAhead, and after the phase,
// and puts the changed condition back, so it never reaches status.
// Ready is derived:
// it copies the first counted condition that is not healthy, in the order of
// ConditionSet.Types, not the order of the phase table.
//
// A pass reads its own writes. The Reconciler remembers each create, adoption,
// and delete until the cache shows it, so Pass.Get and Pass.List return a
// child this controller created as created and a child it deleted as
// terminating, also while the cache lags.
//
// A Hook, registered with WithHooks, observes each pass and each Observe and
// Act step, for tracing and metrics; it cannot change what the pass does.
// WithStatusWritten runs code only after a pass wrote a status change, with
// the same rule as the Events queued with Pass.Eventf.
//
// # Where to start
//
// The package example builds a whole controller. Package reconcilextest
// builds a Pass for tests that call a handler's steps directly. NewController and its
// options have one example each, and README.md explains every Pass method,
// when to use it, and when not to.
package reconcilex
