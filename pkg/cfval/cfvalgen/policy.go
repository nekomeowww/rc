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

package cfvalgen

import (
	"fmt"
	"go/token"
	"go/types"
	"strings"
)

const (
	clonePolicy   = "clone"
	resolvePolicy = "resolve"
)

// Built-in strategies use qualified names so they cannot collide with
// a package-local function named in a field tag.
type copyStrategy string

const (
	copyMap     copyStrategy = "maps.Clone"
	copySlice   copyStrategy = "slices.Clone"
	copyValue   copyStrategy = "T.DeepCopy"
	copyPointer copyStrategy = "cfvalutils.DeepCopy"
)

// A section resolves child layers together. A leaf selects first and clones
// only the winning value. Standalone copies use the same copy operation.
type fieldPolicy struct {
	reader  string
	resolve string
	clone   copyStrategy
}

func (g *schema) reader(valueType types.Type, optional bool) (string, error) {
	reader := "Required"
	if optional {
		reader = "Optional"
	} else {
		switch underlying := valueType.Underlying().(type) {
		case *types.Slice:
			reader = "Slice"
		case *types.Map:
			reader = "Map"
		case *types.Basic:
			if !g.config.EmptyStringsInherit || underlying.Kind() != types.String {
				return "", fmt.Errorf("use a pointer or declare omission semantics for %s", valueType)
			}

			reader = "NonEmpty"
		}
	}

	return reader, nil
}

func (g *schema) policy(valueType types.Type, tag string, optional bool) (fieldPolicy, error) {
	var policy fieldPolicy
	if !g.config.CloneOnly {
		reader, err := g.reader(valueType, optional)
		if err != nil {
			return policy, err
		}

		policy.reader = reader
	}
	if tag != "" {
		op, fn, _ := strings.Cut(tag, "=")
		switch {
		case tag == "atomic":
		case op == resolvePolicy && token.IsIdentifier(fn):
			policy.resolve = fn
		case op == clonePolicy && token.IsIdentifier(fn):
			policy.clone = copyStrategy(fn)
			return policy, nil
		default:
			return policy, fmt.Errorf("invalid cfval policy %q", tag)
		}

		clone, err := g.atomicClone(valueType)
		policy.clone = clone

		return policy, err
	}
	if scalar(valueType) {
		return policy, nil
	}

	named, ok := valueType.(*types.Named)
	if !ok || named.Obj().Pkg() != g.pkg {
		return policy, fmt.Errorf("declare a clone or resolver for %s", valueType)
	}

	policy.resolve = resolvePolicy + named.Obj().Name()
	policy.clone = copyStrategy(clonePolicy + named.Obj().Name())

	return policy, g.collect(named)
}

// Atomic values replace the whole leaf. Only copy collections shallowly when
// every element is a scalar. Structs must supply a typed DeepCopy method.
func (g *schema) atomicClone(typ types.Type) (copyStrategy, error) {
	switch value := typ.Underlying().(type) {
	case *types.Map:
		if scalar(value.Key()) && scalar(value.Elem()) {
			return copyMap, nil
		}
	case *types.Slice:
		if scalar(value.Elem()) {
			return copySlice, nil
		}
	case *types.Struct:
		method, _, _ := types.LookupFieldOrMethod(typ, true, g.pkg, "DeepCopy")
		if fn, ok := method.(*types.Func); ok {
			sig := fn.Signature()
			if sig.Params().Len() == 0 && sig.Results().Len() == 1 {
				result := sig.Results().At(0).Type()
				if types.Identical(result, typ) && types.Identical(sig.Recv().Type(), typ) {
					return copyValue, nil
				}
				if types.Identical(result, types.NewPointer(typ)) {
					return copyPointer, nil
				}
			}
		}
	}

	return "", fmt.Errorf("cannot safely copy %s, declare a clone function", typ)
}

func scalar(t types.Type) bool {
	basic, ok := t.Underlying().(*types.Basic)
	return ok && basic.Kind() != types.Invalid && basic.Kind() != types.UnsafePointer
}
