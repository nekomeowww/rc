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

package cliargs_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/nekomeowww/rc/pkg/cliargs"
)

const (
	testExecutable = "rc-kube"
	manifestFlag   = "manifest"
	manifestValue  = "abc"
	testSubcommand = "run"
)

func TestArgs(t *testing.T) {
	t.Parallel()

	t.Run("starts with the positional words", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, []string{testExecutable, testSubcommand}, cliargs.New(testExecutable, testSubcommand).Strings())
	})

	t.Run("renders a string flag with an equals sign", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, []string{"--state-dir=/home/agent/.rc/processes"}, cliargs.New().String("state-dir", "/home/agent/.rc/processes").Strings())
	})

	t.Run("renders an empty string flag value", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, []string{"--prefix="}, cliargs.New().String("prefix", "").Strings())
	})

	t.Run("renders an int flag", func(t *testing.T) {
		t.Parallel()

		args := cliargs.New().Int("uid", 1000).Int("offset", -2).Strings()

		assert.Equal(t, []string{"--uid=1000", "--offset=-2"}, args)
	})

	t.Run("renders a bool flag only when true", func(t *testing.T) {
		t.Parallel()

		args := cliargs.New().Bool("read-only").BoolIf(false, "lossless").BoolIf(true, "edit-session").Strings()

		assert.Equal(t, []string{"--read-only", "--edit-session"}, args)
	})

	t.Run("renders a string flag only when the condition holds", func(t *testing.T) {
		t.Parallel()

		args := cliargs.New().StringIf(false, "services", "a").StringIf(true, "actions", "b").Strings()

		assert.Equal(t, []string{"--actions=b"}, args)
	})

	t.Run("keeps a value that starts with dashes in the same argument", func(t *testing.T) {
		t.Parallel()

		args := cliargs.New().String("transcript-scope", "--manifest=x").Strings()

		assert.Equal(t, []string{"--transcript-scope=--manifest=x"}, args)
	})

	t.Run("appends raw arguments in order", func(t *testing.T) {
		t.Parallel()

		args := cliargs.New(testSubcommand).String("container", "docker").Append("--", "dockerd", "--debug").Strings()

		assert.Equal(t, []string{testSubcommand, "--container=docker", "--", "dockerd", "--debug"}, args)
	})

	t.Run("copies the positional words", func(t *testing.T) {
		t.Parallel()

		words := []string{testExecutable, testSubcommand}
		args := cliargs.New(words...)
		words[0] = "rc-manager"

		assert.Equal(t, []string{testExecutable, testSubcommand}, args.Strings())
	})

	t.Run("returns a copy", func(t *testing.T) {
		t.Parallel()

		args := cliargs.New(testExecutable).String("socket", "/run/rc/rc-kube.sock")

		first := args.Strings()
		first[0] = "changed"

		args.Bool("lossless")

		assert.Equal(t, []string{testExecutable, "--socket=/run/rc/rc-kube.sock", "--lossless"}, args.Strings())
		assert.Equal(t, []string{"changed", "--socket=/run/rc/rc-kube.sock"}, first)
	})

	t.Run("builds on the zero value", func(t *testing.T) {
		t.Parallel()

		var args cliargs.Args

		assert.Equal(t, []string{"--rows=24"}, args.Int("rows", 24).Strings())
	})
}

func TestLookup(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		args      []string
		flag      string
		wantValue string
		wantFound bool
	}{
		{
			name:      "reads the equals form",
			args:      []string{testSubcommand, "--container=rc-kube", "--manifest=" + manifestValue},
			flag:      manifestFlag,
			wantValue: manifestValue,
			wantFound: true,
		},
		{
			name:      "reads the pair form",
			args:      []string{testSubcommand, "--" + manifestFlag, manifestValue},
			flag:      manifestFlag,
			wantValue: manifestValue,
			wantFound: true,
		},
		{
			name:      "reads an empty value",
			args:      []string{"--manifest="},
			flag:      manifestFlag,
			wantValue: "",
			wantFound: true,
		},
		{
			name:      "keeps equals signs inside the value",
			args:      []string{"--manifest=a=b"},
			flag:      manifestFlag,
			wantValue: "a=b",
			wantFound: true,
		},
		{
			name:      "returns the last occurrence",
			args:      []string{"--manifest=first", "--manifest", "second", "--manifest=third"},
			flag:      manifestFlag,
			wantValue: "third",
			wantFound: true,
		},
		{
			name: "does not match a flag whose name starts with the name",
			args: []string{"--manifest-file=" + manifestValue},
			flag: manifestFlag,
		},
		{
			name: "stops at the terminator",
			args: []string{"--container=docker", "--", "--manifest=" + manifestValue},
			flag: manifestFlag,
		},
		{
			name: "does not read a pair without a value",
			args: []string{"--" + manifestFlag},
			flag: manifestFlag,
		},
		{
			// Lookup does not know that --transcript-scope takes a value, so
			// it reads its value as a flag. Args never renders this form.
			name:      "reads the value of another flag in pair form as a flag",
			args:      []string{"--transcript-scope", "--manifest=" + manifestValue},
			flag:      manifestFlag,
			wantValue: manifestValue,
			wantFound: true,
		},
		{
			name: "reports a missing flag",
			args: []string{testSubcommand, "--container=device"},
			flag: manifestFlag,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			value, found := cliargs.Lookup(tt.args, tt.flag)

			assert.Equal(t, tt.wantFound, found)
			assert.Equal(t, tt.wantValue, value)
		})
	}

	t.Run("reads what Args renders", func(t *testing.T) {
		t.Parallel()

		args := cliargs.New(testExecutable, testSubcommand).String("transcript-scope", "--manifest=fake").String(manifestFlag, "real").Strings()

		value, found := cliargs.Lookup(args, manifestFlag)

		assert.True(t, found)
		assert.Equal(t, "real", value)
	})
}
