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

// Package crddoc renders a Markdown field reference from the OpenAPI v3
// schemas of CustomResourceDefinitions.
package crddoc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"

	"github.com/nekomeowww/rc/pkg/refdoc"
)

// objectType is the OpenAPI type of an object schema.
const objectType = "object"

// Page describes the generated reference page of one kind.
type Page struct {
	// Header is placed verbatim at the top of the page, for example the
	// output of refdoc.Header.
	Header string
	// CRD is the CustomResourceDefinition of the kind.
	CRD *apiextensionsv1.CustomResourceDefinition
	// Intro is trusted Markdown placed after the kind's description, for
	// example links to the guide that explains the kind.
	Intro string
	// Rows are extra rows of the summary table, such as the Go types file
	// or a sample manifest. Their values are trusted Markdown.
	Rows []Row
}

// Row is one extra row of the summary table.
type Row struct {
	Name  string
	Value string
}

// LoadDir reads every CustomResourceDefinition in the YAML files of dir,
// sorted by file name.
func LoadDir(dir string) ([]*apiextensionsv1.CustomResourceDefinition, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		return nil, fmt.Errorf("list CustomResourceDefinitions in %s: %w", dir, err)
	}

	slices.Sort(paths)

	crds := make([]*apiextensionsv1.CustomResourceDefinition, 0, len(paths))

	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read CustomResourceDefinition %s: %w", path, err)
		}

		crd := new(apiextensionsv1.CustomResourceDefinition)

		err = yaml.UnmarshalStrict(data, crd)
		if err != nil {
			return nil, fmt.Errorf("parse CustomResourceDefinition %s: %w", path, err)
		}

		crds = append(crds, crd)
	}

	return crds, nil
}

// Render renders the page: the kind as the title, a one-line summary, the
// schema description of the kind, the intro, a summary table, the printer
// columns, and a field table for every object in the spec and status.
func Render(page Page) []byte {
	var out bytes.Buffer

	crd := page.CRD
	names := crd.Spec.Names

	out.WriteString(page.Header)
	out.WriteString("\n# " + names.Kind + "\n\n")

	summary := []string{
		refdoc.ProseCode(crd.Spec.Group + "/" + servedVersions(crd)),
		string(crd.Spec.Scope),
	}
	if len(names.ShortNames) > 0 {
		summary = append(summary, "short names "+proseCodeList(names.ShortNames))
	}

	out.WriteString(strings.Join(summary, " · ") + "\n\n")

	for _, version := range crd.Spec.Versions {
		prefix := names.Kind
		if len(crd.Spec.Versions) > 1 {
			prefix = names.Kind + "-" + version.Name
			fmt.Fprintf(&out, "## Version %s {#%s}\n\n", version.Name, refdoc.Anchor(prefix))
		}

		renderVersion(&out, page, version, prefix)
	}

	return out.Bytes()
}

func servedVersions(crd *apiextensionsv1.CustomResourceDefinition) string {
	names := make([]string, 0, len(crd.Spec.Versions))
	for _, version := range crd.Spec.Versions {
		names = append(names, version.Name)
	}

	return strings.Join(names, ", ")
}

func renderVersion(
	out *bytes.Buffer,
	page Page,
	version apiextensionsv1.CustomResourceDefinitionVersion,
	prefix string,
) {
	crd := page.CRD
	names := crd.Spec.Names

	var root *apiextensionsv1.JSONSchemaProps
	if version.Schema != nil {
		root = version.Schema.OpenAPIV3Schema
	}

	if root != nil && root.Description != "" {
		out.WriteString(refdoc.Block(root.Description) + "\n\n")
	}

	if page.Intro != "" {
		out.WriteString(strings.TrimSpace(page.Intro) + "\n\n")
	}

	out.WriteString("| | |\n| --- | --- |\n")
	fmt.Fprintf(out, "| Group | %s |\n", refdoc.Code(crd.Spec.Group))
	fmt.Fprintf(out, "| Version | %s |\n", refdoc.Code(version.Name))
	fmt.Fprintf(out, "| Kind | %s |\n", refdoc.Code(names.Kind))
	fmt.Fprintf(out, "| Scope | %s |\n", crd.Spec.Scope)
	fmt.Fprintf(out, "| Plural | %s |\n", refdoc.Code(names.Plural))
	fmt.Fprintf(out, "| Short names | %s |\n", codeList(names.ShortNames))
	fmt.Fprintf(out, "| Categories | %s |\n", codeList(names.Categories))
	fmt.Fprintf(out, "| Subresources | %s |\n", subresources(version.Subresources))

	for _, row := range page.Rows {
		fmt.Fprintf(out, "| %s | %s |\n", row.Name, row.Value)
	}

	if version.Deprecated {
		fmt.Fprintf(out, "| Deprecated | %s |\n", refdoc.Cell(ptrString(version.DeprecationWarning)))
	}

	if len(version.AdditionalPrinterColumns) > 0 {
		out.WriteString("\n**Printer columns** (`kubectl get`)\n\n")
		out.WriteString("| Name | Type | JSONPath | Priority | Description |\n| --- | --- | --- | --- | --- |\n")

		for _, column := range version.AdditionalPrinterColumns {
			fmt.Fprintf(out, "| %s | %s | %s | %d | %s |\n",
				refdoc.Text(column.Name),
				column.Type,
				refdoc.Code(column.JSONPath),
				column.Priority,
				dash(refdoc.Cell(column.Description)),
			)
		}
	}

	if root == nil {
		return
	}

	renderer := &sectionRenderer{
		prefix: prefix,
	}

	for _, name := range sortedKeys(root.Properties) {
		if name == "apiVersion" || name == "kind" || name == "metadata" {
			continue
		}

		field := root.Properties[name]
		renderer.queue(name, &field)
	}

	// spec before status, whatever the property order.
	slices.SortStableFunc(renderer.pending, func(left, right section) int {
		return topLevelRank(left.path) - topLevelRank(right.path)
	})

	renderer.render(out)
}

// section is one object schema rendered as a field table.
type section struct {
	path   string
	schema *apiextensionsv1.JSONSchemaProps
}

// sectionRenderer renders object sections depth first, so the sections of a
// field's nested objects follow the section of that field.
type sectionRenderer struct {
	prefix string
	// pending holds the nested objects found while rendering one section.
	pending []section
}

func (r *sectionRenderer) anchor(path string) string {
	return refdoc.Anchor(r.prefix, strings.NewReplacer("[]", "-items", "{}", "-values").Replace(path))
}

func (r *sectionRenderer) queue(path string, schema *apiextensionsv1.JSONSchemaProps) {
	r.pending = append(r.pending, section{
		path:   path,
		schema: schema,
	})
}

func (r *sectionRenderer) render(out *bytes.Buffer) {
	roots := r.pending
	r.pending = nil

	for _, root := range roots {
		r.renderTree(out, root)
	}
}

func (r *sectionRenderer) renderTree(out *bytes.Buffer, s section) {
	r.renderSection(out, s)

	children := r.pending
	r.pending = nil

	for _, child := range children {
		r.renderTree(out, child)
	}
}

func (r *sectionRenderer) renderSection(out *bytes.Buffer, sec section) {
	level := "##"
	if strings.ContainsAny(sec.path, ".[{") {
		level = "###"
	}

	fmt.Fprintf(out, "\n%s `%s` {#%s}\n\n", level, sec.path, r.anchor(sec.path))

	if sec.schema.Description != "" {
		out.WriteString(refdoc.Block(sec.schema.Description) + "\n\n")
	}

	writeRules(out, sec.schema)

	if len(sec.schema.Properties) == 0 {
		fmt.Fprintf(out, "Type: %s.\n", r.typeOf(sec.path, sec.schema))

		return
	}

	out.WriteString("| Field | Type | Required | Default | Validation | Description |\n")
	out.WriteString("| --- | --- | --- | --- | --- | --- |\n")

	for _, name := range sortedKeys(sec.schema.Properties) {
		field := sec.schema.Properties[name]
		path := sec.path + "." + name

		fmt.Fprintf(out, "| %s | %s | %s | %s | %s | %s |\n",
			refdoc.Code(name),
			r.typeOf(path, &field),
			yesNo(slices.Contains(sec.schema.Required, name)),
			dash(defaultValue(field.Default)),
			dash(validation(&field)),
			dash(refdoc.Cell(field.Description)),
		)
	}
}

// typeOf renders the type cell of the field at path and queues a section for
// every nested object it reaches.
func (r *sectionRenderer) typeOf(path string, schema *apiextensionsv1.JSONSchemaProps) string {
	if known, ok := matchKnownType(schema); ok {
		return "[" + known.name + "](" + known.url + ")"
	}

	switch {
	case schema.XIntOrString:
		return "int-or-string"
	case schema.XEmbeddedResource:
		return "object (embedded resource)"
	}

	switch schema.Type {
	case objectType:
		if len(schema.Properties) > 0 {
			r.queue(path, schema)

			return "[object](#" + r.anchor(path) + ")"
		}

		if schema.AdditionalProperties != nil && schema.AdditionalProperties.Schema != nil {
			return "map[string]" + r.typeOf(path+"{}", schema.AdditionalProperties.Schema)
		}

		if schema.XPreserveUnknownFields != nil && *schema.XPreserveUnknownFields {
			return "object (free-form)"
		}

		return objectType
	case "array":
		if schema.Items != nil && schema.Items.Schema != nil {
			return "[]" + r.typeOf(path+"[]", schema.Items.Schema)
		}

		return schema.Type
	case "":
		if schema.XPreserveUnknownFields != nil && *schema.XPreserveUnknownFields {
			return "any"
		}

		return "any"
	}

	if schema.Format != "" {
		return schema.Type + " (" + schema.Format + ")"
	}

	return schema.Type
}

func writeRules(out *bytes.Buffer, schema *apiextensionsv1.JSONSchemaProps) {
	var lines []string

	if schema.MinProperties != nil {
		lines = append(lines, "At least "+strconv.FormatInt(*schema.MinProperties, 10)+" field(s) must be set.")
	}

	if schema.MaxProperties != nil {
		lines = append(lines, "At most "+strconv.FormatInt(*schema.MaxProperties, 10)+" field(s) may be set.")
	}

	for _, rule := range schema.XValidations {
		lines = append(lines, ruleText(rule, false))
	}

	if len(lines) == 0 {
		return
	}

	out.WriteString("Validation rules:\n\n")

	for _, line := range lines {
		out.WriteString("- " + line + "\n")
	}

	out.WriteString("\n")
}

func ruleText(rule apiextensionsv1.ValidationRule, inTable bool) string {
	if inTable {
		text := refdoc.Code(rule.Rule)
		if rule.Message != "" {
			text += ": " + refdoc.Text(rule.Message)
		}

		return text
	}

	text := refdoc.ProseCode(rule.Rule)
	if rule.Message != "" {
		text += ": " + refdoc.Prose(rule.Message)
	}

	return text
}

func validation(schema *apiextensionsv1.JSONSchemaProps) string {
	return strings.Join(validationParts(schema), "<br>")
}

func validationParts(schema *apiextensionsv1.JSONSchemaProps) []string {
	var parts []string

	if len(schema.Enum) > 0 {
		values := make([]string, 0, len(schema.Enum))
		for _, value := range schema.Enum {
			values = append(values, refdoc.Code(enumText(value.Raw)))
		}

		parts = append(parts, "Enum: "+strings.Join(values, ", "))
	}

	if schema.Pattern != "" {
		parts = append(parts, "Pattern: "+refdoc.Code(schema.Pattern))
	}

	parts = appendBound(parts, "Min length", schema.MinLength)
	parts = appendBound(parts, "Max length", schema.MaxLength)
	parts = appendBound(parts, "Min items", schema.MinItems)
	parts = appendBound(parts, "Max items", schema.MaxItems)

	if schema.Type == objectType && len(schema.Properties) == 0 {
		parts = appendBound(parts, "Min properties", schema.MinProperties)
		parts = appendBound(parts, "Max properties", schema.MaxProperties)
	}

	if schema.Minimum != nil {
		op := "Minimum: "
		if schema.ExclusiveMinimum {
			op = "Exclusive minimum: "
		}

		parts = append(parts, op+strconv.FormatFloat(*schema.Minimum, 'f', -1, 64))
	}

	if schema.Maximum != nil {
		op := "Maximum: "
		if schema.ExclusiveMaximum {
			op = "Exclusive maximum: "
		}

		parts = append(parts, op+strconv.FormatFloat(*schema.Maximum, 'f', -1, 64))
	}

	if schema.UniqueItems {
		parts = append(parts, "Unique items")
	}

	if schema.XListType != nil {
		text := "List type: " + refdoc.Code(*schema.XListType)
		if len(schema.XListMapKeys) > 0 {
			text += " (keys: " + codeList(schema.XListMapKeys) + ")"
		}

		parts = append(parts, text)
	}

	if schema.XMapType != nil {
		parts = append(parts, "Map type: "+refdoc.Code(*schema.XMapType))
	}

	if schema.Nullable {
		parts = append(parts, "Nullable")
	}

	// Object-level rules of a nested object are listed in its own section.
	if schema.Type != objectType || len(schema.Properties) == 0 {
		for _, rule := range schema.XValidations {
			parts = append(parts, "Rule: "+ruleText(rule, true))
		}
	}

	if schema.Type == "array" && schema.Items != nil && schema.Items.Schema != nil {
		for _, rule := range validationParts(schema.Items.Schema) {
			parts = append(parts, "Each item: "+rule)
		}
	}

	return parts
}

func topLevelRank(name string) int {
	switch name {
	case "spec":
		return 0
	case "status":
		return 2
	}

	return 1
}

func appendBound(parts []string, label string, value *int64) []string {
	if value == nil {
		return parts
	}

	return append(parts, label+": "+strconv.FormatInt(*value, 10))
}

// enumText removes JSON quotes from nonempty strings. An empty string needs
// its quotes so the Markdown code span has visible content.
func enumText(raw []byte) string {
	var text string

	err := json.Unmarshal(raw, &text)
	if err != nil || text == "" {
		return jsonText(raw)
	}

	return text
}

func defaultValue(value *apiextensionsv1.JSON) string {
	if value == nil {
		return ""
	}

	return refdoc.Code(jsonText(value.Raw))
}

// jsonText renders raw JSON compactly, so equal values render the same way.
func jsonText(raw []byte) string {
	var compact bytes.Buffer

	err := json.Compact(&compact, raw)
	if err != nil {
		return string(raw)
	}

	return compact.String()
}

func subresources(sub *apiextensionsv1.CustomResourceSubresources) string {
	if sub == nil {
		return "—"
	}

	var names []string
	if sub.Status != nil {
		names = append(names, refdoc.Code("status"))
	}

	if sub.Scale != nil {
		names = append(names, refdoc.Code("scale"))
	}

	return dash(strings.Join(names, ", "))
}

func proseCodeList(values []string) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		parts = append(parts, refdoc.ProseCode(value))
	}

	return strings.Join(parts, ", ")
}

func codeList(values []string) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		parts = append(parts, refdoc.Code(value))
	}

	return dash(strings.Join(parts, ", "))
}

func sortedKeys(properties map[string]apiextensionsv1.JSONSchemaProps) []string {
	keys := make([]string, 0, len(properties))
	for key := range properties {
		keys = append(keys, key)
	}

	slices.Sort(keys)

	return keys
}

func yesNo(value bool) string {
	if value {
		return "Yes"
	}

	return "No"
}

func dash(value string) string {
	if value == "" {
		return "—"
	}

	return value
}

func ptrString(value *string) string {
	if value == nil {
		return ""
	}

	return *value
}
