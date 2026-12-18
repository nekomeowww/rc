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

// Package cfval selects typed configuration values without losing their origin.
package cfval

import (
	"github.com/nekomeowww/xo"
	"github.com/samber/lo"
)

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

// Field holds a configuration value and its source. The zero value is unset.
// Reference-bearing payloads are borrowed and must be treated as immutable.
type Field[T any] struct {
	value  T
	source Source
	rule   string
	bucket int
}

// Explicit records a target value, including an explicit zero.
func Explicit[T any](value T) Field[T] { return Of(value, SourceExplicit) }

// Default records a manager default, including a zero value.
func Default[T any](value T) Field[T] { return Of(value, SourceDefault) }

// Inherited records a value inherited from a parent.
func Inherited[T any](value T) Field[T] { return Of(value, SourceInherited) }

// Observed records a value read from an existing resource.
func Observed[T any](value T) Field[T] { return Of(value, SourceObserved) }

// By maps keys to fields, including deliberately unset fields.
type By[K comparable, T any] map[K]Field[T]

// GetOr returns the fallback only when the key is absent.
func (m By[K, T]) GetOr(key K, fallback Field[T]) Field[T] {
	if field, ok := m[key]; ok {
		return field
	}

	return fallback
}

// When keeps the field and its attribution only when the condition holds.
func (f Field[T]) When(condition bool) Field[T] {
	if condition {
		return f
	}

	return Field[T]{}
}

// Of records a value including explicit zero values.
func Of[T any](value T, source Source) Field[T] {
	if source == SourceUnset {
		return Field[T]{}
	}

	return Field[T]{value: value, source: source}
}

// FromPtr preserves the distinction between nil and a pointer to a zero value.
func FromPtr[T any](value *T, source Source) Field[T] {
	if value == nil {
		return Field[T]{}
	}

	return Of(*value, source)
}

// FromRollout records a named match. An empty rule denotes a configured fallback.
func FromRollout[T any](value T, matchedRule string, bucket int) Field[T] {
	return Field[T]{
		value:  value,
		source: SourceRollout,
		rule:   matchedRule,
		bucket: bucket,
	}
}

// ToValue returns the selected value or the zero value of T when unset.
func (f Field[T]) ToValue() T { return f.value }

// ToPtr returns a pointer to a shallow copy, or nil when unset.
func (f Field[T]) ToPtr() *T {
	if !f.IsSet() {
		return nil
	}

	return new(f.value)
}

// Source returns the origin of the selected value.
func (f Field[T]) Source() Source { return f.source }

// MatchedRule returns the rollout attribution used in metrics.
func (f Field[T]) MatchedRule() string {
	if f.source == SourceDefault || (f.source == SourceRollout && f.rule == "") {
		return DefaultRule
	}

	return f.rule
}

// Bucket returns the rollout bucket, or -1 for unbucketed fields.
func (f Field[T]) Bucket() int {
	if f.source != SourceRollout || f.IsDefault() {
		return -1
	}

	return f.bucket
}

// IsSet reports whether a candidate was selected.
func (f Field[T]) IsSet() bool { return f.source != SourceUnset }

// IsExplicit reports whether the target explicitly requested the value.
func (f Field[T]) IsExplicit() bool { return f.source == SourceExplicit }

// IsDefault includes configured rollout defaults as well as ordinary defaults.
func (f Field[T]) IsDefault() bool {
	return f.source == SourceDefault || f.source == SourceBuiltin ||
		(f.source == SourceRollout && f.rule == "")
}

// Or keeps the receiver when set and otherwise returns other.
func (f Field[T]) Or(other Field[T]) Field[T] {
	if f.IsSet() {
		return f
	}

	return other
}

// Map converts a set value once and carries its attribution through unchanged.
func (f Field[T]) Map[U any](fn func(T) U) Field[U] {
	if !f.IsSet() {
		return Field[U]{}
	}

	return Field[U]{
		value:  fn(f.value),
		source: f.source,
		rule:   f.rule,
		bucket: f.bucket,
	}
}

// ToString formats a value with xo.Stringify for use with Field.Map.
func ToString[T any](v T) string { return xo.Stringify(v) }

// As converts between string-backed types without validating enum membership.
// Field.Map infers From, so callers only specify the destination type.
func As[To, From ~string](v From) To { return To(v) }

// Coalesce selects the first set candidate in caller order.
func Coalesce[T any](candidates ...Field[T]) Field[T] {
	return lo.FindOrElse(candidates, Field[T]{}, Field[T].IsSet)
}
