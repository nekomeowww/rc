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

// Package metadatagen loads declarative Kubernetes label and annotation
// registry YAML files and generates Go constants, metadata catalogs, and
// Markdown reference documentation.
package metadatagen

import (
	"cmp"
	"errors"
	"fmt"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/yaml"
)

const (
	// DefaultDomain is the required Kubernetes key domain suffix for rc metadata.
	DefaultDomain = "rc.ayaka.io"

	stageAlpha  = "Alpha"
	stageBeta   = "Beta"
	stageStable = "Stable"

	kindLabel      = "Label"
	kindAnnotation = "Annotation"
)

// Document is the top-level YAML schema for one domain metadata file.
type Document struct {
	Group       string  `json:"group"`
	Labels      []Entry `json:"labels,omitempty"`
	Annotations []Entry `json:"annotations,omitempty"`
}

// Entry describes one Kubernetes label or annotation key in a YAML document.
type Entry struct {
	Name         string   `json:"name"`
	Const        string   `json:"const"`
	Resources    []string `json:"resources"`
	Values       []string `json:"values,omitempty"`
	InternalOnly bool     `json:"internalOnly,omitempty"`
	Stage        string   `json:"stage"`
	Deprecated   bool     `json:"deprecated,omitempty"`
	Prefix       bool     `json:"prefix,omitempty"`
	Description  string   `json:"description"`
}

// Item is a validated, normalized label or annotation entry belonging to a
// specific domain group.
type Item struct {
	Entry

	Kind  string
	Group string
}

// Catalog holds all validated labels and annotations loaded from YAML files.
type Catalog struct {
	Groups      []string
	Labels      []Item
	Annotations []Item
}

// LoadDir reads, validates, and deterministically sorts all *.yaml and *.yml
// registry files in dir.
func LoadDir(dir string, domain string) (*Catalog, error) {
	if domain == "" {
		domain = DefaultDomain
	}

	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read metadata directory %q: %w", dir, err)
	}

	var files []string

	for _, entry := range dirEntries {
		if entry.IsDir() {
			continue
		}

		ext := strings.ToLower(filepath.Ext(entry.Name()))
		if ext == ".yaml" || ext == ".yml" {
			files = append(files, entry.Name())
		}
	}

	if len(files) == 0 {
		return nil, fmt.Errorf("no YAML files found in %q", dir)
	}

	slices.Sort(files)

	catalog := &Catalog{}
	seenGroups := make(map[string]string, len(files))
	seenLabels := make(map[string]string)
	seenAnnotations := make(map[string]string)
	seenConsts := make(map[string]string)

	for _, filename := range files {
		fullPath := filepath.Join(dir, filename)

		raw, readErr := os.ReadFile(fullPath)
		if readErr != nil {
			return nil, fmt.Errorf("read %q: %w", fullPath, readErr)
		}

		var doc Document

		unmarshalErr := yaml.UnmarshalStrict(raw, &doc)
		if unmarshalErr != nil {
			return nil, fmt.Errorf("parse %q: %w", fullPath, unmarshalErr)
		}

		group := strings.TrimSpace(doc.Group)
		if group == "" {
			return nil, fmt.Errorf("%s: group must not be empty", filename)
		}

		if prev, exists := seenGroups[group]; exists {
			return nil, fmt.Errorf("%s: duplicate group %q (already defined in %s)", filename, group, prev)
		}

		seenGroups[group] = filename
		catalog.Groups = append(catalog.Groups, group)

		if len(doc.Labels) == 0 && len(doc.Annotations) == 0 {
			return nil, fmt.Errorf("%s: document must define at least one label or annotation", filename)
		}

		for _, entry := range doc.Labels {
			item, valErr := validateEntry(filename, group, kindLabel, domain, entry, seenLabels, seenConsts)
			if valErr != nil {
				return nil, valErr
			}

			catalog.Labels = append(catalog.Labels, item)
		}

		for _, entry := range doc.Annotations {
			item, valErr := validateEntry(filename, group, kindAnnotation, domain, entry, seenAnnotations, seenConsts)
			if valErr != nil {
				return nil, valErr
			}

			catalog.Annotations = append(catalog.Annotations, item)
		}
	}

	slices.Sort(catalog.Groups)
	slices.SortFunc(catalog.Labels, compareItems)
	slices.SortFunc(catalog.Annotations, compareItems)

	return catalog, nil
}

func validateEntry(
	filename string,
	group string,
	kind string,
	domain string,
	entry Entry,
	seenKeys map[string]string,
	seenConsts map[string]string,
) (Item, error) {
	entry.Name = strings.TrimSpace(entry.Name)
	entry.Const = strings.TrimSpace(entry.Const)
	entry.Stage = strings.TrimSpace(entry.Stage)
	entry.Description = normalizeWhitespace(entry.Description)

	if entry.Name == "" {
		return Item{}, fmt.Errorf("%s: %s entry has empty name", filename, strings.ToLower(kind))
	}

	err := ValidateKey(entry.Name, domain, entry.Prefix)
	if err != nil {
		return Item{}, fmt.Errorf("%s: %s %q: %w", filename, strings.ToLower(kind), entry.Name, err)
	}

	if prev, exists := seenKeys[entry.Name]; exists {
		return Item{}, fmt.Errorf("%s: duplicate %s key %q (already defined in %s)", filename, strings.ToLower(kind), entry.Name, prev)
	}

	seenKeys[entry.Name] = filename

	if entry.Const == "" {
		return Item{}, fmt.Errorf("%s: %s %q: const must not be empty", filename, strings.ToLower(kind), entry.Name)
	}

	if !token.IsIdentifier(entry.Const) || !token.IsExported(entry.Const) {
		return Item{}, fmt.Errorf("%s: %s %q: const %q must be an exported Go identifier", filename, strings.ToLower(kind), entry.Name, entry.Const)
	}

	if prev, exists := seenConsts[entry.Const]; exists {
		return Item{}, fmt.Errorf("%s: duplicate const %q (already defined in %s)", filename, entry.Const, prev)
	}

	seenConsts[entry.Const] = filename

	if len(entry.Resources) == 0 {
		return Item{}, fmt.Errorf("%s: %s %q: resources must not be empty", filename, strings.ToLower(kind), entry.Name)
	}

	for idx, res := range entry.Resources {
		trimmed := strings.TrimSpace(res)
		if trimmed == "" {
			return Item{}, fmt.Errorf("%s: %s %q: resources[%d] must not be empty", filename, strings.ToLower(kind), entry.Name, idx)
		}

		entry.Resources[idx] = trimmed
	}

	for idx, val := range entry.Values {
		trimmed := strings.TrimSpace(val)
		if trimmed == "" {
			return Item{}, fmt.Errorf("%s: %s %q: values[%d] must not be empty", filename, strings.ToLower(kind), entry.Name, idx)
		}

		entry.Values[idx] = trimmed
	}

	switch entry.Stage {
	case stageAlpha, stageBeta, stageStable:
	default:
		return Item{}, fmt.Errorf("%s: %s %q: invalid stage %q (must be Alpha, Beta, or Stable)", filename, strings.ToLower(kind), entry.Name, entry.Stage)
	}

	if entry.Description == "" {
		return Item{}, fmt.Errorf("%s: %s %q: description must not be empty", filename, strings.ToLower(kind), entry.Name)
	}

	return Item{
		Entry: entry,
		Kind:  kind,
		Group: group,
	}, nil
}

// ValidateKey checks that key uses domain (either "<domain>/" or
// "*.<domain>/") and satisfies Kubernetes qualified-name validation.
// When prefix is true, key must end with "-" and key+"example" must be a valid
// qualified name.
func ValidateKey(key string, domain string, prefix bool) error {
	keyPrefix, _, hasSlash := strings.Cut(key, "/")
	if !hasSlash {
		return fmt.Errorf("key %q must include a domain prefix", key)
	}

	if keyPrefix != domain && !strings.HasSuffix(keyPrefix, "."+domain) {
		return fmt.Errorf("domain prefix %q must be %q or a subdomain of %q", keyPrefix, domain, domain)
	}

	candidate := key
	if prefix {
		if !strings.HasSuffix(key, "-") {
			return errors.New("prefix key must end with '-'")
		}

		candidate = key + "example"
	}

	if errs := validation.IsQualifiedName(candidate); len(errs) > 0 {
		return fmt.Errorf("invalid Kubernetes qualified name: %s", strings.Join(errs, "; "))
	}

	return nil
}

func compareItems(left, right Item) int {
	if result := cmp.Compare(left.Group, right.Group); result != 0 {
		return result
	}

	return cmp.Compare(left.Name, right.Name)
}

func normalizeWhitespace(text string) string {
	return strings.Join(strings.Fields(text), " ")
}
