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

// Package helmdoc renders a Markdown reference of a Helm chart's values.yaml:
// every key path with its type, default, and the comment above it.
package helmdoc

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/nekomeowww/rc/pkg/refdoc"
)

// Page describes one generated values reference page.
type Page struct {
	// Title is the H1 heading.
	Title string
	// Intro is trusted Markdown placed below the title.
	Intro string
	// Header is placed verbatim at the top of the page.
	Header string
	// Values is the content of values.yaml.
	Values []byte
}

// Value is one key of values.yaml.
type Value struct {
	// Path is the dotted key path. A key that contains a dot is quoted.
	Path string
	// Type is the YAML type: string, int, float, bool, null, object, or list.
	Type string
	// Default is the value in values.yaml as compact JSON. It is empty for an
	// object whose keys are listed as their own values.
	Default string
	// Description is the comment above the key.
	Description string
	// Expanded reports whether the keys of an object are listed as their own
	// values.
	Expanded bool
}

// Parse reads every key of a values.yaml document in file order.
func Parse(values []byte) ([]Value, error) {
	var document yaml.Node

	err := yaml.Unmarshal(values, &document)
	if err != nil {
		return nil, fmt.Errorf("parse values: %w", err)
	}

	if document.Kind != yaml.DocumentNode || len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("values must be a YAML mapping")
	}

	var out []Value

	lines := strings.Split(string(values), "\n")

	err = walk(document.Content[0], "", lines, &out)
	if err != nil {
		return nil, err
	}

	return out, nil
}

func walk(mapping *yaml.Node, prefix string, lines []string, out *[]Value) error {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		key := mapping.Content[i]
		node := mapping.Content[i+1]
		path := joinPath(prefix, key.Value)

		value := Value{
			Path:        path,
			Type:        typeOf(node),
			Description: description(commentAbove(lines, key.Line, key.Column)),
		}

		if node.Kind == yaml.MappingNode && len(node.Content) > 0 && !isDataMap(node) {
			value.Expanded = true
			*out = append(*out, value)

			err := walk(node, path, lines, out)
			if err != nil {
				return err
			}

			continue
		}

		defaultValue, err := compactJSON(node)
		if err != nil {
			return fmt.Errorf("render default of %s: %w", path, err)
		}

		value.Default = defaultValue
		*out = append(*out, value)
	}

	return nil
}

// isDataMap reports whether a mapping holds data, such as node selector
// labels, rather than chart settings: its keys are label-like (they contain a
// dot or a slash) and cannot be addressed as plain value paths.
func isDataMap(mapping *yaml.Node) bool {
	for i := 0; i < len(mapping.Content); i += 2 {
		if strings.ContainsAny(mapping.Content[i].Value, "./") {
			return true
		}
	}

	return false
}

func joinPath(prefix, key string) string {
	if strings.ContainsAny(key, ". ") {
		key = `"` + key + `"`
	}

	if prefix == "" {
		return key
	}

	return prefix + "." + key
}

func typeOf(node *yaml.Node) string {
	switch node.Kind {
	case yaml.MappingNode:
		return "object"
	case yaml.SequenceNode:
		return "list"
	case yaml.AliasNode:
		return typeOf(node.Alias)
	case yaml.DocumentNode, yaml.ScalarNode, yaml.StreamNode:
		// A scalar's type is its tag, below.
	}

	switch node.ShortTag() {
	case "!!str":
		return "string"
	case "!!int":
		return "int"
	case "!!float":
		return "float"
	case "!!bool":
		return "bool"
	case "!!null":
		return "null"
	}

	return strings.TrimPrefix(node.ShortTag(), "!!")
}

func compactJSON(node *yaml.Node) (string, error) {
	var value any

	err := node.Decode(&value)
	if err != nil {
		return "", fmt.Errorf("decode value: %w", err)
	}

	var buf bytes.Buffer

	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)

	err = encoder.Encode(value)
	if err != nil {
		return "", fmt.Errorf("encode value as JSON: %w", err)
	}

	return strings.TrimSuffix(buf.String(), "\n"), nil
}

var (
	bannerPattern  = regexp.MustCompile(`^[=#-]{3,}$`)
	examplePattern = regexp.MustCompile(`^(?i)example:?$`)
)

// commentAbove returns the comment lines directly above the key at the
// 1-based line and column: consecutive lines whose "#" starts at the key's
// column. A blank line ends the comment, so a section banner or a document
// preface separated from the key by a blank line is not its description.
//
// NOTICE: the YAML parser attaches a comment block to the next key even
// across a blank line, so the source lines are read instead of
// yaml.Node.HeadComment.
func commentAbove(source []string, line, column int) string {
	var block []string

	for i := line - 2; i >= 0; i-- {
		text := source[i]
		indent := len(text) - len(strings.TrimLeft(text, " "))

		if indent != column-1 || !strings.HasPrefix(text[indent:], "#") {
			break
		}

		block = append([]string{text[indent:]}, block...)
	}

	return strings.Join(block, "\n")
}

// description turns the comment above a key into its description. A
// commented-out example that follows an "Example:" line is dropped, and so are
// banner lines. The helm-docs `# --` marker is accepted.
func description(comment string) string {
	var lines []string

	for line := range strings.SplitSeq(comment, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "#")
		line = strings.TrimPrefix(line, " ")
		line = strings.TrimPrefix(line, "-- ")

		trimmed := strings.TrimSpace(line)
		if examplePattern.MatchString(trimmed) {
			break
		}

		if bannerPattern.MatchString(trimmed) {
			continue
		}

		if trimmed == "" && len(lines) > 0 {
			// A bare "#" line inside a comment block separates paragraphs.
			lines = append(lines, "")

			continue
		}

		lines = append(lines, line)
	}

	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// Render renders the page. Top-level keys that hold nested keys get their
// own section; the other top-level keys share the first section.
func Render(page Page) ([]byte, error) {
	values, err := Parse(page.Values)
	if err != nil {
		return nil, err
	}

	var out bytes.Buffer

	out.WriteString(page.Header)
	out.WriteString("\n# " + page.Title + "\n\n")

	if page.Intro != "" {
		out.WriteString(strings.TrimSpace(page.Intro) + "\n\n")
	}

	var (
		general []Value
		order   []string
		groups  = make(map[string][]Value)
	)

	for _, value := range values {
		top := topKey(value.Path)

		if value.Path == top && !value.Expanded {
			general = append(general, value)

			continue
		}

		if _, ok := groups[top]; !ok {
			order = append(order, top)
		}

		groups[top] = append(groups[top], value)
	}

	out.WriteString("## Sections\n\n")
	out.WriteString("- [Top-level settings](#top-level-settings)\n")

	for _, top := range order {
		fmt.Fprintf(&out, "- [`%s`](#%s)\n", top, refdoc.Anchor("values", top))
	}

	out.WriteString("\n## Top-level settings {#top-level-settings}\n\n")
	writeTable(&out, general)

	for _, top := range order {
		fmt.Fprintf(&out, "\n## `%s` {#%s}\n\n", top, refdoc.Anchor("values", top))

		if desc := groups[top][0].Description; desc != "" {
			out.WriteString(refdoc.Block(desc) + "\n\n")
		}

		// The section text above already describes the top-level key.
		writeTable(&out, groups[top][1:])
	}

	return out.Bytes(), nil
}

func topKey(path string) string {
	if strings.HasPrefix(path, `"`) {
		end := strings.Index(path[1:], `"`)

		return path[:end+2]
	}

	top, _, _ := strings.Cut(path, ".")

	return top
}

func writeTable(out *bytes.Buffer, values []Value) {
	out.WriteString("| Key | Type | Default | Description |\n| --- | --- | --- | --- |\n")

	for _, value := range values {
		defaultValue := "—"
		if value.Default != "" {
			defaultValue = refdoc.Code(value.Default)
		}

		description := refdoc.Cell(value.Description)
		if description == "" {
			description = "—"
		}

		fmt.Fprintf(out, "| %s | %s | %s | %s |\n",
			refdoc.Code(value.Path),
			value.Type,
			defaultValue,
			description,
		)
	}
}
