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

// Package k8sutils provides pure Kubernetes utility helpers (DNS-1123 name
// formatting and generic DeepCopy slice cloning) without coupling to CRDs.
package k8sutils

import (
	"fmt"
	"strings"

	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/util/validation"
)

// FormatDNS1123With applies modifier (when non-nil) to each value in vals,
// formats them using format, and truncates the result to the Kubernetes
// 253-character DNS-1123 subdomain limit while trimming trailing separators.
func FormatDNS1123With(format string, modifier func(val string) string, vals ...string) string {
	args := lo.Map(vals, func(val string, _ int) any {
		if modifier != nil {
			return modifier(val)
		}

		return val
	})

	formatted := fmt.Sprintf(format, args...)
	if len(formatted) > validation.DNS1123SubdomainMaxLength {
		formatted = formatted[:validation.DNS1123SubdomainMaxLength]
	}

	return strings.TrimRight(formatted, "-.")
}

// FormatDNS1123WithSuffix joins prefix and suffix while keeping suffix intact
// within the Kubernetes 253-character DNS-1123 subdomain limit. If prefix is
// empty after truncation and separator trimming, it falls back to suffix
// without leading separators.
func FormatDNS1123WithSuffix(prefix, suffix string) string {
	maxPrefix := validation.DNS1123SubdomainMaxLength - len(suffix)
	if maxPrefix <= 0 {
		return strings.TrimLeft(suffix, "-.")
	}

	trimmed := prefix
	if len(trimmed) > maxPrefix {
		trimmed = trimmed[:maxPrefix]
	}

	trimmed = strings.TrimRight(trimmed, "-.")
	if trimmed == "" {
		return strings.TrimLeft(suffix, "-.")
	}

	return trimmed + suffix
}
