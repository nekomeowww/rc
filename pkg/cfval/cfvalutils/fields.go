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

// Package cfvalutils builds typed selectors for common field representations.
package cfvalutils

import "github.com/nekomeowww/rc/pkg/cfval/cfv"

// Required selects every input, including its zero value.
func Required[P, T any](name string, read func(P) T) cfv.Field[P, T] {
	return cfv.Field[P, T]{Name: name, Read: func(p P) (T, bool) { return read(p), true }}
}

// Optional omits nil and preserves pointed-to zero values.
func Optional[P, T any](name string, read func(P) *T) cfv.Field[P, T] {
	return cfv.Field[P, T]{Name: name, Read: func(p P) (T, bool) {
		if v := read(p); v != nil {
			return *v, true
		}

		var zero T

		return zero, false
	}}
}

// NonEmpty selects a string only when the schema treats empty as omission.
func NonEmpty[P any, T ~string](name string, read func(P) T) cfv.Field[P, T] {
	return cfv.Field[P, T]{Name: name, Read: func(p P) (T, bool) { v := read(p); return v, v != "" }}
}

// Slice omits nil and preserves an explicit empty list.
func Slice[P any, T ~[]E, E any](name string, read func(P) T) cfv.Field[P, T] {
	return cfv.Field[P, T]{
		Name: name,
		Read: func(p P) (T, bool) {
			value := read(p)
			return value, value != nil
		},
	}
}

// Map omits nil and preserves an explicit empty map.
func Map[P any, T ~map[K]V, K comparable, V any](name string, read func(P) T) cfv.Field[P, T] {
	return cfv.Field[P, T]{
		Name: name,
		Read: func(p P) (T, bool) {
			value := read(p)
			return value, value != nil
		},
	}
}

// DeepCopy copies a value that exposes a pointer-returning DeepCopy method.
func DeepCopy[T any, PT interface {
	*T
	DeepCopy() *T
}](value T) T {
	return *PT(&value).DeepCopy()
}
