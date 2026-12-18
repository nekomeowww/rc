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
	"path"

	"github.com/dave/jennifer/jen"
	"github.com/samber/mo"
)

// Keep literals in schema order. jen.Dict sorts keys alphabetically.
func (s section) render(file *jen.File, cloneOnly bool) error {
	var declarations, selectors, values []jen.Code

	copies := []jen.Code{jen.Id("out").Op(":=").Id("in")}
	for _, f := range s.fields {
		typ, err := typeExpr(file, f.typ)
		if err != nil {
			return fmt.Errorf("%s.%s: %w", s.name, f.name, err)
		}

		descriptor := jen.Qual(runtimePath+"/cfv", "Field").Types(jen.Id(s.name), typ)
		declarations = append(declarations, jen.Id(f.name).Add(descriptor))
		selectors = append(selectors, jen.Id(f.name).Op(":").Add(f.selector(jen.Id(s.name), typ)))
		clone := f.policy.clone.expression(typ)
		values = append(values, jen.Id(f.name).Op(":").Add(f.resolve(clone)))
		if stmt := f.copyStatement(clone); stmt != nil {
			copies = append(copies, stmt)
		}
	}

	copies = append(copies, jen.Line().Return(jen.Id("out")))
	if !cloneOnly {
		literal := jen.Options{Open: "{", Close: "}", Separator: ",", Multi: true}
		file.Line().Var().Id("fields"+s.name).Op("=").Struct(declarations...).Custom(literal, selectors...)
		layers := jen.Id("layers").Qual(runtimePath, "Resolver").Types(jen.Id("S"), jen.Id(s.name))
		file.Line().Func().Id("resolve"+s.name).Types(jen.Id("S").Any()).Params(layers).Id(s.name).Block(
			jen.Id("fields").Op(":=").Op("&").Id("fields"+s.name),
			jen.Return(jen.Id(s.name).Custom(literal, values...)),
		)
	}

	file.Line().Func().Id("clone" + s.name).Params(jen.Id("in").Id(s.name)).Id(s.name).Block(copies...)

	return nil
}

func (f field) selector(parent, typ jen.Code) jen.Code {
	if f.optional {
		typ = jen.Op("*").Add(typ)
	}

	getter := jen.Func().Params(jen.Id("c").Add(parent)).Add(typ).
		Custom(jen.Options{Open: "{", Close: "}"}, jen.Return(jen.Id("c").Dot(f.name)))

	return jen.Qual(runtimePath+"/cfvalutils", f.policy.reader).Call(jen.Lit(f.key), getter)
}

func (f field) resolve(clone jen.Code) jen.Code {
	selector := jen.Id("fields").Dot(f.name)
	if f.policy.resolve != "" {
		section := jen.Id("layers").Dot("Section").Call(selector)
		resolve := jen.Id(f.policy.resolve)
		if f.optional {
			return jen.Qual(runtimePath, "ResolveOptional").Call(section, resolve)
		}

		return resolve.Call(section)
	}

	value := jen.Id("layers").Dot("Resolve").Call(selector)
	if clone != nil {
		value.Dot("Map").Call(clone)
	}
	if f.optional {
		return value.Dot("ToPtr").Call()
	}

	return value.Dot("ToValue").Call()
}

// Copies bypass omission checks so empty collections and explicit zeros survive.
func (f field) copyStatement(clone jen.Code) jen.Code {
	src := jen.Id("in").Dot(f.name)
	dst := jen.Id("out").Dot(f.name).Op("=")
	if !f.optional {
		if clone == nil {
			return nil
		}

		return dst.Add(clone).Call(src)
	}

	value := jen.Op("*").Add(src)
	if clone != nil {
		value = jen.Add(clone).Call(value)
	}

	return jen.If(jen.Add(src).Op("!=").Nil()).Block(dst.New(value))
}

func (c copyStrategy) expression(typ jen.Code) jen.Code {
	switch c {
	case "":
		return nil
	case copyMap:
		return jen.Qual("maps", "Clone").Types(typ)
	case copySlice:
		return jen.Qual("slices", "Clone").Types(typ)
	case copyValue:
		return jen.Add(typ).Dot("DeepCopy")
	case copyPointer:
		return jen.Qual(runtimePath+"/cfvalutils", "DeepCopy").Types(typ)
	default:
		return jen.Id(string(c))
	}
}

func typeExpr(file *jen.File, typ types.Type) (jen.Code, error) {
	code, err := renderType(file, typ).Get()
	if err != nil {
		return nil, fmt.Errorf("render type %s: %w", typ, err)
	}

	return code, nil
}

// Compose container types from the inside out. A rejected element or key
// stops the chain before Jennifer can construct a partial expression.
func renderType(file *jen.File, typ types.Type) mo.Result[jen.Code] {
	wrap := func(prefix *jen.Statement, elem types.Type) mo.Result[jen.Code] {
		return renderType(file, elem).MapValue(func(code jen.Code) jen.Code { return prefix.Add(code) })
	}
	switch value := typ.(type) {
	case *types.Basic:
		return mo.Ok[jen.Code](jen.Id(value.Name()))
	case *types.Named:
		return mo.TupleToResult(namedExpr(file, value.Obj(), value.TypeArgs()))
	case *types.Alias:
		return mo.TupleToResult(namedExpr(file, value.Obj(), value.TypeArgs()))
	case *types.Map:
		return renderType(file, value.Key()).FlatMap(func(key jen.Code) mo.Result[jen.Code] {
			return wrap(jen.Map(key), value.Elem())
		})
	case *types.Slice:
		return wrap(jen.Index(), value.Elem())
	case *types.Pointer:
		return wrap(jen.Op("*"), value.Elem())
	case *types.Array:
		return wrap(jen.Index(jen.Lit(int(value.Len()))), value.Elem())
	default:
		return mo.Errf[jen.Code]("use a named type for %s", typ)
	}
}

func namedExpr(file *jen.File, obj *types.TypeName, args *types.TypeList) (jen.Code, error) {
	pkg := obj.Pkg()
	if pkg == nil {
		return jen.Id(obj.Name()), nil
	}

	name := pkg.Name()
	versioned := len(name) > 1 && name[0] == 'v' && name[1] >= '0' && name[1] <= '9'
	if alias := path.Base(path.Dir(pkg.Path())) + name; versioned && token.IsIdentifier(alias) {
		file.ImportAlias(pkg.Path(), alias)
	} else {
		file.ImportName(pkg.Path(), pkg.Name())
	}

	ref := jen.Qual(pkg.Path(), obj.Name())
	if args.Len() == 0 {
		return ref, nil
	}

	params := make([]jen.Code, args.Len())
	for i := range params {
		arg, err := typeExpr(file, args.At(i))
		if err != nil {
			return nil, err
		}

		params[i] = arg
	}

	return ref.Types(params...), nil
}
