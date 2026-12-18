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

package resourceclaim

import (
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

// ParseList parses Pod resource claims in input order and rejects duplicate
// claim names across all supported forms. An empty input yields nil.
func ParseList(items []string) ([]corev1.PodResourceClaim, error) {
	if len(items) == 0 {
		return nil, nil
	}

	claims := make([]corev1.PodResourceClaim, 0, len(items))
	seen := make(map[string]struct{}, len(items))

	for _, raw := range items {
		claim, err := Parse(raw)
		if err != nil {
			return nil, err
		}

		if _, exists := seen[claim.Name]; exists {
			return nil, fmt.Errorf("name %q is given more than once", claim.Name)
		}

		seen[claim.Name] = struct{}{}
		claims = append(claims, claim)
	}

	return claims, nil
}

// Parse parses a Pod resource claim from NAME=TEMPLATE, name=NAME,template=TEMPLATE,
// or name=NAME,claim=CLAIM. Structured keys may appear in any order.
func Parse(raw string) (corev1.PodResourceClaim, error) {
	var (
		name         string
		templateName string
		claimName    string
	)

	if strings.Contains(raw, ",") {
		seenKeys := make(map[string]struct{}, 2)

		for part := range strings.SplitSeq(raw, ",") {
			key, value, found := strings.Cut(part, "=")
			if !found || key == "" || value == "" {
				return corev1.PodResourceClaim{}, fmt.Errorf("%q: use NAME=TEMPLATE, name=NAME,template=TEMPLATE, or name=NAME,claim=CLAIM", raw)
			}

			if _, exists := seenKeys[key]; exists {
				return corev1.PodResourceClaim{}, fmt.Errorf("%q: duplicate key %q", raw, key)
			}

			seenKeys[key] = struct{}{}

			switch key {
			case "name":
				name = value
			case "template":
				templateName = value
			case "claim":
				claimName = value
			default:
				return corev1.PodResourceClaim{}, fmt.Errorf("%q: unsupported key %q (expected name, template, or claim)", raw, key)
			}
		}

		if name == "" {
			return corev1.PodResourceClaim{}, fmt.Errorf("%q: name is required", raw)
		}

		if (templateName == "") == (claimName == "") {
			return corev1.PodResourceClaim{}, fmt.Errorf("%q: set exactly one of template or claim", raw)
		}
	} else {
		var found bool

		name, templateName, found = strings.Cut(raw, "=")
		if !found || name == "" || templateName == "" {
			return corev1.PodResourceClaim{}, fmt.Errorf("%q: use NAME=TEMPLATE, name=NAME,template=TEMPLATE, or name=NAME,claim=CLAIM", raw)
		}
	}

	if problems := validation.IsDNS1123Label(name); len(problems) > 0 {
		return corev1.PodResourceClaim{}, fmt.Errorf("%q: invalid claim name %q: %s", raw, name, strings.Join(problems, "; "))
	}

	if templateName != "" {
		if problems := validation.IsDNS1123Subdomain(templateName); len(problems) > 0 {
			return corev1.PodResourceClaim{}, fmt.Errorf("%q: invalid template name %q: %s", raw, templateName, strings.Join(problems, "; "))
		}

		return corev1.PodResourceClaim{
			Name:                      name,
			ResourceClaimTemplateName: new(templateName),
		}, nil
	}

	if problems := validation.IsDNS1123Subdomain(claimName); len(problems) > 0 {
		return corev1.PodResourceClaim{}, fmt.Errorf("%q: invalid claim reference %q: %s", raw, claimName, strings.Join(problems, "; "))
	}

	return corev1.PodResourceClaim{
		Name:              name,
		ResourceClaimName: new(claimName),
	}, nil
}
