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
	"errors"
	"fmt"
	"go/types"
	"reflect"
	"strings"

	"golang.org/x/exp/collection/set"
)

// Sections are collected once in dependency order, including sections reused
// under different paths. Field order follows the Go declaration.
type schema struct {
	pkg       *types.Package
	config    Config
	visiting  set.Set[string]
	generated set.Set[string]
	sections  []section
}

type section struct {
	name   string
	fields []field
}

type field struct {
	name     string
	key      string
	typ      types.Type
	optional bool
	policy   fieldPolicy
}

func (g *schema) collect(named *types.Named) error {
	name := named.Obj().Name()
	if g.generated.Contains(name) {
		return nil
	}
	if g.visiting.Contains(name) {
		return errors.New("recursive section " + name + " requires a custom resolver")
	}

	g.visiting.Insert(name)

	st, ok := named.Underlying().(*types.Struct)
	if !ok || named.TypeParams().Len() > 0 {
		return errors.New(name + " must be a non-generic struct")
	}

	section := section{name: name}

	keys := make(set.Set[string], st.NumFields())
	for i := range st.NumFields() {
		member := st.Field(i)
		tag := reflect.StructTag(st.Tag(i))
		key, _, _ := strings.Cut(tag.Get("json"), ",")
		if key == "-" {
			continue
		}
		if !member.Exported() || member.Embedded() || key == "" || keys.Contains(key) {
			return fmt.Errorf("%s.%s needs a unique JSON name or json exclusion", name, member.Name())
		}

		keys.Insert(key)

		valueType := member.Type()
		ptr, optional := valueType.(*types.Pointer)
		if optional {
			valueType = ptr.Elem()
		}

		policy, err := g.policy(valueType, tag.Get("cfval"), optional)
		if err != nil {
			return fmt.Errorf("%s.%s: %w", name, member.Name(), err)
		}

		section.fields = append(section.fields, field{
			name:     member.Name(),
			key:      key,
			typ:      valueType,
			optional: optional,
			policy:   policy,
		})
	}
	if len(section.fields) == 0 {
		return errors.New("empty section " + name)
	}

	g.sections = append(g.sections, section)
	g.generated.Insert(name)

	return nil
}
