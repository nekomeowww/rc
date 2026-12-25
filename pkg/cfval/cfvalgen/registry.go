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
	"reflect"
	"slices"
	"strings"

	"github.com/dave/jennifer/jen"
	"golang.org/x/exp/collection/set"
)

// Registry binds JSON keys and typed field addresses to a domain factory.
// A tag supplies a factory option and an optional named check, or "-" to skip.
type Registry struct {
	Options []string
	Type    string
	Name    string
	Element string
	Factory string
	Tag     string
}

func (g *schema) register(file *jen.File, registry Registry) error {
	named, err := g.structure(registry.Type)
	if err != nil {
		return err
	}
	if named.Obj().Pkg() != g.pkg || !token.IsIdentifier(registry.Name) || !token.IsIdentifier(registry.Factory) || !token.IsIdentifier(registry.Element) {
		return fmt.Errorf("invalid local registry %q", registry.Name)
	}

	st := named.Underlying().(*types.Struct)

	var entries []jen.Code

	keys := make(set.Set[string], st.NumFields())
	for i := range st.NumFields() {
		member := st.Field(i)
		tag := reflect.StructTag(st.Tag(i))
		binding, ok := tag.Lookup(registry.Tag)
		if binding == "-" {
			continue
		}

		key, _, _ := strings.Cut(tag.Get("json"), ",")
		option, check, _ := strings.Cut(binding, ",")
		if option != "" && !slices.Contains(registry.Options, option) {
			return fmt.Errorf("unknown %s option %q on %s", registry.Tag, option, member.Name())
		}
		if !ok || key == "" || key == "-" || keys.Contains(key) || check != "" && !token.IsIdentifier(check) {
			return fmt.Errorf("invalid %s binding for %s.%s", registry.Tag, registry.Type, member.Name())
		}

		keys.Insert(key)

		typ, err := typeExpr(file, types.NewPointer(member.Type()))
		if err != nil {
			return err
		}

		slot := jen.Func().Params(jen.Id("c").Op("*").Id(registry.Type)).Add(typ).Custom(jen.Options{Open: "{", Close: "}"}, jen.Return(jen.Op("&").Id("c").Dot(member.Name())))
		callback := jen.Nil()
		if check != "" {
			callback = jen.Id(check)
		}

		entries = append(entries, jen.Id(registry.Factory).Call(jen.Lit(key), slot, jen.Lit(option), callback))
	}

	file.Line().Var().Id(registry.Name).Op("=").Index(jen.Op("...")).Id(registry.Element).Custom(jen.Options{Open: "{", Close: "}", Separator: ",", Multi: true}, entries...)

	return nil
}
