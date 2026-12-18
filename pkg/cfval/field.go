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
	"slices"

	"github.com/nekomeowww/xo"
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

// Attribution identifies a field assignment without exposing the configured value.
// Rule is empty for a rollout default. Bucket is -1 when no bucket was used.
type Attribution struct {
	Source Source
	Rule   string
	Bucket int
}

type selection[T any] = Resolution[Attribution, T]

// Field holds a selected value and its attribution. The zero value inherits.
type Field[T any] struct{ selection[T] }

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
	return FromPatch(Set(value), source)
}

// FromPatch associates a set or clear with its author. Omission has no author.
func FromPatch[T any](patch Patch[T], source Source) Field[T] {
	if source == SourceUnset || (!patch.IsSet() && !patch.IsClear()) {
		return Field[T]{}
	}

	return attributed(patch, Attribution{Source: source, Bucket: -1})
}

func attributed[T any](patch Patch[T], origin Attribution) Field[T] {
	selected := selection[T]{
		operation: patch,
		source:    origin,
		sources:   []Attribution{origin},
	}

	return Field[T]{selection: selected}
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
	if matchedRule == "" {
		bucket = -1
	}

	return attributed(Set(value), Attribution{Source: SourceRollout, Rule: matchedRule, Bucket: bucket})
}

// Source returns the selected author, including the author of a clear.
func (f Field[T]) Source() Source { return f.source.Source }

// Sources lists eligible sources in low-to-high order, including shadowed assignments.
func (f Field[T]) Sources() []Source {
	out := make([]Source, len(f.sources))
	for i, a := range f.sources {
		out[i] = a.Source
	}

	return out
}

// Attributions includes rule names and bucket decisions for every eligible source.
func (f Field[T]) Attributions() []Attribution { return f.selection.Sources() }

// MatchedRule returns the rollout attribution used in metrics.
func (f Field[T]) MatchedRule() string {
	if f.Source() == SourceDefault || (f.Source() == SourceRollout && f.source.Rule == "") {
		return DefaultRule
	}

	return f.source.Rule
}

// Bucket returns the rollout bucket, or -1 for unbucketed fields.
func (f Field[T]) Bucket() int {
	if f.Source() != SourceRollout || f.IsDefault() {
		return -1
	}

	return f.source.Bucket
}

// IsExplicit reports whether the target explicitly requested the value.
func (f Field[T]) IsExplicit() bool { return f.Source() == SourceExplicit }

// IsDefault includes configured rollout defaults as well as ordinary defaults.
func (f Field[T]) IsDefault() bool {
	return f.Source() == SourceDefault || f.Source() == SourceBuiltin ||
		(f.Source() == SourceRollout && f.source.Rule == "")
}

// Or keeps a set or clear and records the fallback as shadowed. Omission inherits.
func (f Field[T]) Or(other Field[T]) Field[T] {
	return Coalesce(f, other)
}

// Map converts a set value once and carries its attribution through unchanged.
func (f Field[T]) Map[U any](fn func(T) U) Field[U] {
	return Field[U]{selection: f.selection.Map(fn)}
}

// ToString formats a value with xo.Stringify for use with Field.Map.
func ToString[T any](v T) string { return xo.Stringify(v) }

// As converts between string-backed types without validating enum membership.
// Field.Map infers From, so callers only specify the destination type.
func As[To, From ~string](v From) To { return To(v) }

// Coalesce selects the first set or clear in caller order, retaining lower sources.
func Coalesce[T any](candidates ...Field[T]) Field[T] {
	var selected Field[T]

	count := 0
	for _, candidate := range candidates {
		if count == 0 {
			selected = candidate
		}

		count += len(candidate.sources)
	}
	if count == len(selected.sources) {
		return selected
	}

	selected.sources = make([]Attribution, 0, count)
	for _, candidate := range slices.Backward(candidates) {
		selected.sources = append(selected.sources, candidate.sources...)
	}

	return selected
}
