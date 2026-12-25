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

// Package cliargs renders and reads the GNU-style long flags of a command
// line, as cobra and pflag parse them.
//
// Args always renders a flag with a value as one "--name=value" argument, so
// a value that starts with dashes can never be read as the next flag. Flag
// names are passed without dashes.
package cliargs

import (
	"slices"
	"strconv"
	"strings"
)

// terminator ends the flags of a command line: every argument after it is
// positional.
const terminator = "--"

// Args is a command line under construction. The zero value is an empty
// command line. Its methods append to it and return it, so calls chain.
type Args struct {
	args []string
}

// New returns a command line that starts with the positional words, such as
// an executable and its subcommand.
func New(words ...string) *Args {
	return &Args{args: slices.Clone(words)}
}

// String appends --name=value.
func (a *Args) String(name, value string) *Args {
	a.args = append(a.args, flag(name)+"="+value)

	return a
}

// StringIf appends --name=value when cond is true.
func (a *Args) StringIf(cond bool, name, value string) *Args {
	if !cond {
		return a
	}

	return a.String(name, value)
}

// Int appends --name=value with value in base 10.
func (a *Args) Int(name string, value int64) *Args {
	return a.String(name, strconv.FormatInt(value, 10))
}

// Bool appends --name, which sets a boolean flag to true.
func (a *Args) Bool(name string) *Args {
	a.args = append(a.args, flag(name))

	return a
}

// BoolIf appends --name when cond is true.
func (a *Args) BoolIf(cond bool, name string) *Args {
	if !cond {
		return a
	}

	return a.Bool(name)
}

// Append appends raw arguments as they are, such as positional arguments,
// the "--" terminator, or the command line of another program.
func (a *Args) Append(raw ...string) *Args {
	a.args = append(a.args, raw...)

	return a
}

// Strings returns the command line. The slice is a copy: changing it does not
// change a, and later calls on a do not change it.
func (a *Args) Strings() []string {
	return slices.Clone(a.args)
}

// Lookup returns the value of the flag name in args, and whether args sets
// it. It reads both forms that pflag accepts, "--name=value" and the pair
// "--name", "value", and, as pflag does, the last occurrence wins. It stops
// at the "--" terminator.
//
// Lookup does not know the other flags of the command, so it cannot tell a
// "--name=value" argument from the value of a preceding "--other" flag in
// pair form. Args never renders the pair form, so a command line it renders
// has no such ambiguity.
func Lookup(args []string, name string) (string, bool) {
	var (
		value string
		found bool
	)

	long := flag(name)

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == terminator {
			break
		}

		if v, ok := strings.CutPrefix(arg, long+"="); ok {
			value, found = v, true

			continue
		}

		if arg == long && i+1 < len(args) {
			i++
			value, found = args[i], true
		}
	}

	return value, found
}

func flag(name string) string {
	return "--" + name
}
