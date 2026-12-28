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

// Package clidoc renders a Markdown reference of cobra command trees: every
// command on one page, with its usage, description, aliases, examples, and
// flags.
package clidoc

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/nekomeowww/rc/pkg/refdoc"
)

// Page describes one generated CLI reference page.
type Page struct {
	// Title is the H1 heading.
	Title string
	// Intro is trusted Markdown placed below the title.
	Intro string
	// Header is placed verbatim at the top of the page.
	Header string
	// Roots are the command trees, each rendered as its own part of the
	// page.
	Roots []*cobra.Command
	// Replacements are applied to flag defaults and usage text, in order,
	// before the machine-specific values are replaced.
	Replacements []Replacement
}

// Replacement replaces Old with New in rendered flag defaults and usage.
type Replacement struct {
	Old string
	New string
}

// Render renders the page. It initializes the default help and version
// flags and the help and completion commands of each root, as Execute
// would, so the page lists them.
//
// Flag defaults and usage that contain a value of the generating machine (the
// home directory, the working directory, the cache and configuration
// directories, the temporary directory, or the host name) are rendered with a
// placeholder instead. Values that do not come from these, such as a default
// read from an environment variable, need a Replacement.
func Render(page Page) []byte {
	replacer := newReplacer(page.Replacements)

	var out bytes.Buffer

	out.WriteString(page.Header)
	out.WriteString("\n# " + page.Title + " {#cli-reference}\n\n")

	if page.Intro != "" {
		out.WriteString(strings.TrimSpace(page.Intro) + "\n\n")
	}

	for _, root := range page.Roots {
		root.InitDefaultHelpCmd()
		root.InitDefaultCompletionCmd()

		renderRoot(&out, root, replacer)
	}

	return out.Bytes()
}

func renderRoot(out *bytes.Buffer, root *cobra.Command, replacer *strings.Replacer) {
	commands := visibleCommands(root)

	fmt.Fprintf(out, "## Commands of `%s` {#%s-commands}\n\n", root.Name(), refdoc.Anchor(root.Name()))
	out.WriteString("| Command | Description |\n| --- | --- |\n")

	for _, command := range commands {
		fmt.Fprintf(out, "| [%s](#%s) | %s |\n",
			refdoc.Code(command.CommandPath()),
			anchor(command),
			dash(refdoc.Cell(command.Short)),
		)
	}

	global := root.PersistentFlags()
	root.InitDefaultHelpFlag()
	root.InitDefaultVersionFlag()

	fmt.Fprintf(out, "\n## Global flags of `%s` {#%s-global-flags}\n\n", root.Name(), refdoc.Anchor(root.Name()))
	out.WriteString("Every `" + root.Name() + "` command accepts these flags, and `-h`/`--help`.\n\n")

	if hasVisibleFlags(global) {
		writeFlags(out, global, replacer)
	} else {
		out.WriteString("None.\n")
	}

	for _, command := range commands {
		renderCommand(out, command, root, replacer)
	}
}

// visibleCommands lists the command tree depth first in name order, without
// hidden and deprecated commands.
func visibleCommands(root *cobra.Command) []*cobra.Command {
	out := []*cobra.Command{root}

	children := slices.Clone(root.Commands())
	slices.SortFunc(children, func(left, right *cobra.Command) int {
		return strings.Compare(left.Name(), right.Name())
	})

	for _, child := range children {
		if child.Hidden || child.Deprecated != "" {
			continue
		}

		out = append(out, visibleCommands(child)...)
	}

	return out
}

func renderCommand(out *bytes.Buffer, command, root *cobra.Command, replacer *strings.Replacer) {
	fmt.Fprintf(out, "\n## %s {#%s}\n\n", command.CommandPath(), anchor(command))

	description := command.Long
	if description == "" {
		description = command.Short
	}

	if description != "" {
		out.WriteString(refdoc.Block(replacer.Replace(description)) + "\n\n")
	}

	out.WriteString("```text\n" + usage(command) + "\n```\n\n")

	if len(command.Aliases) > 0 {
		aliases := make([]string, 0, len(command.Aliases))
		for _, alias := range command.Aliases {
			aliases = append(aliases, refdoc.Code(alias))
		}

		out.WriteString("Aliases: " + strings.Join(aliases, ", ") + "\n\n")
	}

	if command.Example != "" {
		out.WriteString("Examples:\n\n```sh\n" + strings.TrimRight(replacer.Replace(command.Example), "\n ") + "\n```\n\n")
	}

	subcommands := make([]string, 0)

	for _, child := range command.Commands() {
		if child.Hidden || child.Deprecated != "" {
			continue
		}

		subcommands = append(subcommands, "["+refdoc.Code(child.Name())+"](#"+anchor(child)+")")
	}

	slices.Sort(subcommands)

	if len(subcommands) > 0 {
		out.WriteString("Subcommands: " + strings.Join(subcommands, ", ") + "\n\n")
	}

	if command == root {
		local := command.LocalNonPersistentFlags()
		if hasVisibleFlags(local) {
			out.WriteString("Flags:\n\n")
			writeFlags(out, local, replacer)
		}

		return
	}

	local := command.LocalFlags()
	if hasVisibleFlags(local) {
		out.WriteString("Flags:\n\n")
		writeFlags(out, local, replacer)
	}

	inherited := inheritedFromParents(command, root)
	if len(inherited) > 0 {
		out.WriteString("\nAlso accepts the flags of " + strings.Join(inherited, ", ") + ".\n")
	}
}

// usage renders the usage line the way cobra's help does.
func usage(command *cobra.Command) string {
	line := command.UseLine()
	if command.HasAvailableSubCommands() && command.Runnable() {
		return line + "\n" + command.CommandPath() + " [command]"
	}

	if command.HasAvailableSubCommands() {
		return command.CommandPath() + " [command]"
	}

	return line
}

// inheritedFromParents names the parent commands, below the root, whose
// persistent flags the command inherits. The root's persistent flags are
// listed once as global flags.
func inheritedFromParents(command, root *cobra.Command) []string {
	var parents []string

	for parent := command.Parent(); parent != nil && parent != root; parent = parent.Parent() {
		if hasVisibleFlags(parent.PersistentFlags()) {
			parents = append([]string{"[" + refdoc.Code(parent.CommandPath()) + "](#" + anchor(parent) + ")"}, parents...)
		}
	}

	return parents
}

func writeFlags(out *bytes.Buffer, flags *pflag.FlagSet, replacer *strings.Replacer) {
	out.WriteString("| Flag | Shorthand | Type | Default | Description |\n| --- | --- | --- | --- | --- |\n")

	var rows []*pflag.Flag

	flags.VisitAll(func(flag *pflag.Flag) {
		if flag.Hidden || flag.Deprecated != "" || flag.Name == "help" {
			return
		}

		rows = append(rows, flag)
	})

	slices.SortFunc(rows, func(left, right *pflag.Flag) int {
		return strings.Compare(left.Name, right.Name)
	})

	for _, flag := range rows {
		shorthand := "—"
		if flag.Shorthand != "" && flag.ShorthandDeprecated == "" {
			shorthand = refdoc.Code("-" + flag.Shorthand)
		}

		fmt.Fprintf(out, "| %s | %s | %s | %s | %s |\n",
			refdoc.Code("--"+flag.Name),
			shorthand,
			flag.Value.Type(),
			defaultValue(flag, replacer),
			dash(refdoc.Cell(replacer.Replace(flag.Usage))),
		)
	}
}

func defaultValue(flag *pflag.Flag, replacer *strings.Replacer) string {
	value := replacer.Replace(flag.DefValue)

	if value == "" || value == "[]" || value == "map[]" {
		return "—"
	}

	return refdoc.Code(value)
}

func hasVisibleFlags(flags *pflag.FlagSet) bool {
	visible := false

	flags.VisitAll(func(flag *pflag.Flag) {
		if !flag.Hidden && flag.Deprecated == "" && flag.Name != "help" {
			visible = true
		}
	})

	return visible
}

func anchor(command *cobra.Command) string {
	return refdoc.Anchor(command.CommandPath())
}

func dash(value string) string {
	if value == "" {
		return "—"
	}

	return value
}

// newReplacer combines the page replacements with placeholders for the values
// of the generating machine. Longer values are replaced first, so the working
// directory wins over the home directory that contains it.
func newReplacer(replacements []Replacement) *strings.Replacer {
	pairs := make([]string, 0, 2*len(replacements))
	for _, replacement := range replacements {
		pairs = append(pairs, replacement.Old, replacement.New)
	}

	type machineValue struct {
		value       string
		placeholder string
	}

	lookups := []struct {
		lookup      func() (string, error)
		placeholder string
	}{
		{
			lookup:      os.Getwd,
			placeholder: "$PWD",
		},
		{
			lookup:      os.UserHomeDir,
			placeholder: "$HOME",
		},
		{
			lookup:      os.UserCacheDir,
			placeholder: "$XDG_CACHE_HOME",
		},
		{
			lookup:      os.UserConfigDir,
			placeholder: "$XDG_CONFIG_HOME",
		},
		{
			lookup:      tempDir,
			placeholder: "$TMPDIR",
		},
		{
			lookup:      os.Hostname,
			placeholder: "HOSTNAME",
		},
	}

	machine := make([]machineValue, 0, len(lookups))

	for _, entry := range lookups {
		value, err := entry.lookup()
		if err != nil {
			continue
		}

		machine = append(machine, machineValue{
			value:       value,
			placeholder: entry.placeholder,
		})
	}

	slices.SortStableFunc(machine, func(left, right machineValue) int {
		return len(right.value) - len(left.value)
	})

	for _, value := range machine {
		// A very short value would replace unrelated text, and a host named
		// localhost would replace the localhost of a default address.
		if len(value.value) < 3 || value.value == "localhost" {
			continue
		}

		pairs = append(pairs, value.value, value.placeholder)
	}

	return strings.NewReplacer(pairs...)
}

func tempDir() (string, error) {
	return filepath.Clean(os.TempDir()), nil
}

// WriteFile renders the page and writes it to path.
func WriteFile(path string, page Page) error {
	return refdoc.WriteFile(path, Render(page))
}
