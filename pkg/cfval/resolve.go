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

package cfval

import (
	"slices"

	"github.com/samber/mo"
)

// Patch describes one leaf. Its zero value inherits the lower assignment.
type Patch[T any] struct {
	value mo.Option[T]
	clear bool
}

// Set supplies a value, including an explicit zero.
func Set[T any](value T) Patch[T] { return Patch[T]{value: mo.Some(value)} }

// PatchFromPtr treats nil as omission and preserves pointed-to zero values.
func PatchFromPtr[T any](value *T) Patch[T] {
	return Patch[T]{value: mo.PointerToOption(value)}
}

// Clear suppresses lower assignments until a higher layer sets the leaf.
func Clear[T any]() Patch[T] { return Patch[T]{clear: true} }

// IsSet reports whether the patch supplies a value.
func (p Patch[T]) IsSet() bool { return p.value.IsPresent() }

// IsClear reports whether the patch explicitly removes the value.
func (p Patch[T]) IsClear() bool { return p.clear }

// ToValue returns the supplied value or the zero value for an omitted or cleared leaf.
func (p Patch[T]) ToValue() T { return p.value.OrEmpty() }

// ToPtr returns a shallow copy of the supplied value or nil.
func (p Patch[T]) ToPtr() *T {
	return p.value.ToPointer()
}

// ToOption exposes the selected value. Use IsClear to distinguish removal from omission.
func (p Patch[T]) ToOption() mo.Option[T] { return p.value }

// Layer associates domain data with an opaque source identity.
type Layer[S, P any] struct {
	Source S
	Data   P
}

// Layers lists eligible inputs in domain-defined order from lowest to highest precedence.
// Reference-bearing payloads are borrowed and must be treated as immutable.
type Layers[S, P any] []Layer[S, P]

// Ordered returns a copy sorted by domain precedence. A negative result puts a
// below b. Equal sources retain declaration order.
func (layers Layers[S, P]) Ordered(compare func(a, b S) int) Layers[S, P] {
	out := slices.Clone(layers)
	slices.SortStableFunc(out, func(a, b Layer[S, P]) int { return compare(a.Source, b.Source) })

	return out
}

// Assignment keeps a leaf operation and its author together during selection.
type Assignment[S, T any] struct {
	Patch[T]

	Source S
}

// Embed privately so a caller cannot replace a resolved value independently of its origin.
type operation[T any] = Patch[T]

// Resolution retains the selected operation and the sources that supplied this leaf.
type Resolution[S, T any] struct {
	operation[T]

	source  S
	sources []S
}

// Source returns the author of the selected set or clear, or the zero S on omission.
func (r Resolution[S, T]) Source() S { return r.source }

// Sources lists all non-omitted assignments in precedence order, including shadowed ones.
func (r Resolution[S, T]) Sources() []S { return slices.Clone(r.sources) }

// Map converts only a supplied value, preserving source history and clear intent.
func (r Resolution[S, T]) Map[U any](convert func(T) U) Resolution[S, U] {
	out := Resolution[S, U]{source: r.source, sources: r.sources}
	switch {
	case r.IsSet():
		out.operation = Set(convert(r.ToValue()))
	case r.IsClear():
		out.operation = Clear[U]()
	}

	return out
}

// ResolvePtr selects a pointer field, treating nil as omission.
func (layers Layers[S, P]) ResolvePtr[T any](read func(P) *T) Resolution[S, T] {
	return layers.Resolve(func(p P) Patch[T] { return PatchFromPtr(read(p)) })
}

// Resolve selects the highest assignment, including a clear.
func (layers Layers[S, P]) Resolve[T any](read func(P) Patch[T]) Resolution[S, T] {
	result, _ := layers.ResolveWith(read, nil)
	return result
}

// MergeFunc combines present assignments and attributes the result to its author.
type MergeFunc[S, T any] func(lower, higher Assignment[S, T]) (Assignment[S, T], error)

// ResolveWith lets a domain merge two set values and return the result with its
// source. A clear resets the accumulated value. A nil merge selects the higher value.
func (layers Layers[S, P]) ResolveWith[T any](read func(P) Patch[T], merge MergeFunc[S, T]) (Resolution[S, T], error) {
	var selected Assignment[S, T]

	sources := make([]S, 0, len(layers))
	for _, layer := range layers {
		patch := read(layer.Data)
		if !patch.IsSet() && !patch.IsClear() {
			continue
		}

		sources = append(sources, layer.Source)
		next := Assignment[S, T]{Source: layer.Source, Patch: patch}
		if merge != nil && selected.IsSet() && next.IsSet() {
			var err error

			next, err = merge(selected, next)
			if err != nil {
				return Resolution[S, T]{}, err
			}
		}

		selected = next
	}

	return Resolution[S, T]{
		operation: selected.Patch,
		source:    selected.Source,
		sources:   sources,
	}, nil
}
