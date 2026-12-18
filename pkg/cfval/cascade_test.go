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

package cfval_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/pkg/cfval"
	"github.com/nekomeowww/rc/pkg/cfval/cfvalutils"
)

func TestCascade(t *testing.T) {
	t.Parallel()

	const (
		builtin = "builtin"
		request = "request"
	)

	type settings struct {
		Name    string
		Enabled *bool
	}

	type config struct{ Runtime *settings }

	runtime := cfvalutils.Optional("runtime", func(c config) *settings { return c.Runtime })
	name := cfvalutils.NonEmpty("name", func(c settings) string { return c.Name })
	enabled := cfvalutils.Optional("enabled", func(c settings) *bool { return c.Enabled })
	trace := map[string][]string{}
	layers := cfval.Cascade(
		cfval.From(builtin, config{Runtime: &settings{Name: "alpine", Enabled: new(true)}}),
		cfval.From("absent", config{}),
		cfval.From(request, config{Runtime: &settings{Enabled: new(false)}}),
	).WithSources(trace).Section(runtime)
	check := assert.New(t)
	check.Equal("alpine", layers.Resolve(name).ToValue())
	result := layers.Resolve(enabled)
	check.Equal(new(false), result.ToPtr())
	check.Equal(request, result.Source())
	check.Equal([]string{builtin, request}, result.Sources())
	check.Equal(result.Sources(), trace["runtime.enabled"])
	check.Equal([]string{builtin}, trace["runtime.name"])
	layers.Resolve(enabled)
	require.Len(t, trace["runtime.enabled"], 2)
	trace["runtime.enabled"][0] = "changed"

	check.Equal([]string{builtin, request}, result.Sources())

	absent := cfval.Cascade(cfval.From("absent", config{})).Section(runtime)
	check.Nil(cfval.ResolveOptional(absent, func(cfval.Resolver[string, settings]) settings {
		t.Fatal("unexpected resolution of absent section")
		return settings{}
	}))
}
