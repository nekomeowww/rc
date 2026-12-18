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

// Package configvalue selects typed configuration values without losing their origin.
package configvalue

import "github.com/samber/lo"

// Source identifies where a setting came from. Numeric order has no precedence.
type Source uint8

const (
	SourceUnset Source = iota
	SourceBuiltin
	SourceDefault
	SourceRollout
	SourceExplicit
	SourceInherited
	SourceObserved
)

// DefaultRule identifies the fallback path in rollout attribution.
const DefaultRule = "default"

// Decision carries a selected value and its attribution. The zero value is unset.
// Reference-bearing payloads are borrowed and must be treated as immutable.
type Decision[T any] struct {
	value  T
	source Source
	rule   string
	bucket int
}

// Of records a value including explicit zero values.
func Of[T any](value T, source Source) Decision[T] {
	if source == SourceUnset {
		return Decision[T]{}
	}

	return Decision[T]{value: value, source: source}
}

// FromPtr preserves the distinction between nil and a pointer to a zero value.
func FromPtr[T any](value *T, source Source) Decision[T] {
	if value == nil {
		return Decision[T]{}
	}

	return Of(*value, source)
}

// FromRollout records a named match. An empty rule denotes a configured fallback.
func FromRollout[T any](value T, matchedRule string, bucket int) Decision[T] {
	return Decision[T]{
		value:  value,
		source: SourceRollout,
		rule:   matchedRule,
		bucket: bucket,
	}
}

// ToValue returns the selected value or the zero value of T when unset.
func (d Decision[T]) ToValue() T { return d.value }

// ToPtr returns a pointer to a shallow copy, or nil when unset.
func (d Decision[T]) ToPtr() *T {
	if !d.IsSet() {
		return nil
	}

	return new(d.value)
}

// Source returns the origin of the decision.
func (d Decision[T]) Source() Source { return d.source }

// MatchedRule returns the rollout attribution used in metrics.
func (d Decision[T]) MatchedRule() string {
	if d.source == SourceDefault || (d.source == SourceRollout && d.rule == "") {
		return DefaultRule
	}

	return d.rule
}

// Bucket returns the rollout bucket, or -1 for unbucketed decisions.
func (d Decision[T]) Bucket() int {
	if d.source != SourceRollout || d.IsDefault() {
		return -1
	}

	return d.bucket
}

// IsSet reports whether a candidate was selected.
func (d Decision[T]) IsSet() bool { return d.source != SourceUnset }

// IsExplicit reports whether the target explicitly requested the value.
func (d Decision[T]) IsExplicit() bool { return d.source == SourceExplicit }

// IsDefault includes configured rollout defaults as well as ordinary defaults.
func (d Decision[T]) IsDefault() bool {
	return d.source == SourceDefault || d.source == SourceBuiltin ||
		(d.source == SourceRollout && d.rule == "")
}

// Or keeps the receiver when set and otherwise returns other.
func (d Decision[T]) Or(other Decision[T]) Decision[T] {
	if d.IsSet() {
		return d
	}

	return other
}

// Map converts a set value once and carries its attribution through unchanged.
func (d Decision[T]) Map[U any](fn func(T) U) Decision[U] {
	if !d.IsSet() {
		return Decision[U]{}
	}

	return Decision[U]{
		value:  fn(d.value),
		source: d.source,
		rule:   d.rule,
		bucket: d.bucket,
	}
}

// Coalesce selects the first set candidate in caller order.
func Coalesce[T any](candidates ...Decision[T]) Decision[T] {
	return lo.FindOrElse(candidates, Decision[T]{}, Decision[T].IsSet)
}
