// Package toolversions reads the .tool-versions file, the tool list asdf
// (https://asdf-vm.com) defines. Other tool managers read it too: mise loads
// it as a configuration file, vfox falls back to it when it has no
// .vfox.toml, and proto reads it only for tools that use its asdf backend.
//
// Reference: https://github.com/asdf-vm/asdf/blob/v0.20.2/docs/manage/configuration.md#tool-versions
package toolversions

import (
	"strings"
)

// File is the tool list at the repository root.
const File = ".tool-versions"

// Tool is one line of a .tool-versions file.
type Tool struct {
	// Name is the asdf plugin name, such as "nodejs" or "python".
	Name string
	// Versions are the versions in the order asdf tries them. The first is
	// the one installed; later ones are fallbacks.
	Versions []string
}

// Version returns the first version, the one asdf installs.
func (t Tool) Version() string {
	return t.Versions[0]
}

// Parse reads the tools of a .tool-versions file in file order. A line is
// "<tool> <version> [<fallback version>...]", and a "#" starts a comment
// anywhere on a line. Lines without a version are skipped.
//
// Ported from getAllToolsAndVersionsInContent and parseLine in asdf, which
// keeps its parser in an internal package that cannot be imported. Unlike
// asdf, Parse also splits on tabs.
// Source: https://github.com/asdf-vm/asdf/blob/v0.20.2/internal/toolversions/toolversions.go#L234-L259
// License: MIT, see enva/third_party/asdf/LICENSE.
func Parse(data []byte) []Tool {
	var tools []Tool

	for line := range strings.Lines(string(data)) {
		beforeComment, _, _ := strings.Cut(line, "#")

		tokens := strings.Fields(beforeComment)
		if len(tokens) < 2 {
			continue
		}

		tools = append(tools, Tool{
			Name:     tokens[0],
			Versions: tokens[1:],
		})
	}

	return tools
}
