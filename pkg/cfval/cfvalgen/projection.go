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
	"cmp"
	"errors"
	"fmt"
	"go/token"
	"go/types"
	"reflect"
	"strings"

	"github.com/dave/jennifer/jen"
	"golang.org/x/exp/collection/set"
)

// Projection maps an explicit list of fields between borrowed Go structs.
// Types are local names or fully qualified names from direct imports.
type Projection struct {
	Name   string
	From   string
	To     string
	Fields []Mapping
}

// Mapping reads From (a dotted path, defaulting to To) into To. When is an
// optional key for a presence predicate supplied by the caller.
type Mapping struct {
	To   string
	From string
	When string
}

func (g *schema) structure(name string) (*types.Named, error) {
	pkg := g.pkg
	if dot := strings.LastIndexByte(name, '.'); dot >= 0 {
		pkg = nil
		for _, dep := range g.pkg.Imports() {
			if dep.Path() == name[:dot] {
				pkg = dep
				break
			}
		}
		if pkg == nil {
			return nil, errors.New("missing direct import for " + name)
		}

		name = name[dot+1:]
	}

	obj, ok := pkg.Scope().Lookup(name).(*types.TypeName)
	if !ok {
		return nil, fmt.Errorf("unknown type %s.%s", pkg.Path(), name)
	}

	named, ok := types.Unalias(obj.Type()).(*types.Named)
	if !ok {
		return nil, errors.New(name + " must be a named struct")
	}
	if _, ok := named.Underlying().(*types.Struct); !ok || named.TypeParams().Len() > 0 {
		return nil, errors.New(name + " must be a non-generic struct")
	}

	return named, nil
}

func (g *schema) project(file *jen.File, projection Projection) error {
	if !token.IsIdentifier(projection.Name) || len(projection.Fields) == 0 {
		return errors.New("invalid name or empty field list")
	}

	from, err := g.structure(projection.From)
	if err != nil {
		return err
	}

	to, err := g.structure(projection.To)
	if err != nil {
		return err
	}

	src, err := typeExpr(file, from)
	if err != nil {
		return err
	}

	dst, err := typeExpr(file, to)
	if err != nil {
		return err
	}

	params := []jen.Code{jen.Id("src").Op("*").Add(src)}
	body := []jen.Code{jen.Var().Id("out").Add(dst)}
	seen := make(set.Set[string])

	gated := false
	for _, mapping := range projection.Fields {
		if seen.Contains(mapping.To) {
			return errors.New("duplicate destination " + mapping.To)
		}

		seen.Insert(mapping.To)
		stmt, err := g.assignment(from, to, mapping)
		if err != nil {
			return err
		}

		gated = gated || mapping.When != ""

		body = append(body, stmt)
	}
	if gated {
		params = append(params, jen.Id("has").Func().Params(jen.String()).Bool())
	}

	body = append(body, jen.Return(jen.Id("out")))
	file.Line().Func().Id(projection.Name).Params(params...).Add(dst).Block(body...)

	return nil
}

// Guard every optional parent before selecting a descendant. An omitted
// source must leave the destination nil even if its leaf type has a zero.
func (g *schema) assignment(from, to *types.Named, mapping Mapping) (jen.Code, error) {
	dst, targetPath, _ := types.LookupFieldOrMethod(to, false, g.pkg, mapping.To)
	target, ok := dst.(*types.Var)
	if !ok || !target.IsField() || len(targetPath) != 1 {
		return nil, fmt.Errorf("unknown destination %s.%s", to, mapping.To)
	}

	var guard *jen.Statement
	if mapping.When != "" {
		guard = jen.Id("has").Call(jen.Lit(mapping.When))
	}

	var current types.Type = from

	value := jen.Id("src")
	for name := range strings.SplitSeq(cmp.Or(mapping.From, mapping.To), ".") {
		if _, optional := current.(*types.Pointer); optional {
			if guard == nil {
				guard = jen.Empty()
			} else {
				guard.Op("&&")
			}

			guard.Add(value).Op("!=").Nil()
		}

		obj, index, _ := types.LookupFieldOrMethod(current, false, g.pkg, name)
		member, ok := obj.(*types.Var)
		if !ok || !member.IsField() || len(index) != 1 {
			return nil, fmt.Errorf("unknown direct source field %s.%s", current, name)
		}

		current = member.Type()
		value = value.Clone().Dot(name)
	}
	if !types.AssignableTo(current, target.Type()) {
		ptr, ok := target.Type().(*types.Pointer)
		if !ok || !types.Identical(current, ptr.Elem()) {
			return nil, fmt.Errorf("cannot assign %s to %s (%s)", current, mapping.To, target.Type())
		}

		value = jen.New(value)
	}

	assign := jen.Id("out").Dot(mapping.To).Op("=").Add(value)
	if guard != nil {
		return jen.If(guard).Block(assign), nil
	}

	return assign, nil
}

// Selection generates typed selectors without merging or copying the input.
type Selection struct {
	Name   string
	Type   string
	Fields []string
}

func (g *schema) selectFields(file *jen.File, selection Selection) error {
	named, err := g.structure(selection.Type)
	if err != nil {
		return err
	}
	if !token.IsIdentifier(selection.Name) || len(selection.Fields) == 0 {
		return fmt.Errorf("invalid selection %q", selection.Name)
	}

	parent, err := typeExpr(file, types.NewPointer(named))
	if err != nil {
		return err
	}

	st := named.Underlying().(*types.Struct)

	var declarations, selectors []jen.Code

	keys := make(set.Set[string], len(selection.Fields))
	for _, name := range selection.Fields {
		obj, index, _ := types.LookupFieldOrMethod(named, false, g.pkg, name)
		member, ok := obj.(*types.Var)
		if !ok || len(index) != 1 {
			return fmt.Errorf("unknown selector %s.%s", named, name)
		}

		key, _, _ := strings.Cut(reflect.StructTag(st.Tag(index[0])).Get("json"), ",")
		if key == "" || key == "-" || keys.Contains(key) {
			return fmt.Errorf("%s.%s needs a unique JSON name", named, name)
		}

		keys.Insert(key)

		f := field{name: name, typ: member.Type(), key: key}
		if ptr, ok := f.typ.(*types.Pointer); ok {
			f.optional = true
			f.typ = ptr.Elem()
		}

		f.policy.reader, err = g.reader(f.typ, f.optional)
		if err != nil {
			return err
		}

		typ, err := typeExpr(file, f.typ)
		if err != nil {
			return err
		}

		declarations = append(declarations, jen.Id(name).Qual(runtimePath+"/cfv", "Field").Types(parent, typ))
		selectors = append(selectors, jen.Id(name).Op(":").Add(f.selector(parent, typ)))
	}

	file.Line().Var().Id(selection.Name).Op("=").Struct(declarations...).Custom(jen.Options{Open: "{", Close: "}", Separator: ",", Multi: true}, selectors...)

	return nil
}
