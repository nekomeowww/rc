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

import "github.com/nekomeowww/rc/pkg/cfval/cfv"

// From labels a borrowed input with its domain source.
func From[S, P any](source S, data P) Layer[S, P] { return Layer[S, P]{Source: source, Data: data} }

// Resolver evaluates fields in declaration order and optionally records their
// sources. A resolver with tracing enabled belongs to one resolution pass.
type Resolver[S, P any] struct {
	layers  Layers[S, P]
	prefix  string
	sources map[string][]S
}

// Cascade orders inputs from lowest to highest precedence.
func Cascade[S, P any](inputs ...Layer[S, P]) Resolver[S, P] { return Resolver[S, P]{layers: inputs} }

// WithSources records assignments by relative field path in the supplied map.
func (r Resolver[S, P]) WithSources(sources map[string][]S) Resolver[S, P] {
	r.sources = sources
	return r
}

// Resolve selects the last supplied value. Reading a field again replaces its trace.
func (r Resolver[S, P]) Resolve[T any](field cfv.Field[P, T]) Resolution[S, T] {
	result := r.layers.Resolve(func(p P) Patch[T] {
		if v, ok := field.Read(p); ok {
			return Set(v)
		}

		return Patch[T]{}
	})
	if r.sources != nil && result.IsSet() {
		r.sources[r.prefix+field.Name] = result.Sources()
	}

	return result
}

// Section projects supplied subtrees while preserving their order and source identities.
func (r Resolver[S, P]) Section[T any](field cfv.Field[P, T]) Resolver[S, T] {
	children := make(Layers[S, T], 0, len(r.layers))
	for _, layer := range r.layers {
		if v, ok := field.Read(layer.Data); ok {
			children = append(children, From(layer.Source, v))
		}
	}

	return Resolver[S, T]{layers: children, prefix: r.prefix + field.Name + ".", sources: r.sources}
}

// ResolveOptional preserves the distinction between an absent section and an empty one.
func ResolveOptional[S, P any](r Resolver[S, P], resolve func(Resolver[S, P]) P) *P {
	if len(r.layers) == 0 {
		return nil
	}

	return new(resolve(r))
}

// ForEach visits a section with dynamic keys. Record each supplied leaf by its relative name.
func (r Resolver[S, P]) ForEach(visit func(P, func(string))) {
	for _, layer := range r.layers {
		visit(layer.Data, func(key string) {
			if r.sources != nil {
				path := r.prefix + key
				r.sources[path] = append(r.sources[path], layer.Source)
			}
		})
	}
}
