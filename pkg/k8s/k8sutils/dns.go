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
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/util/validation"
)

const dns1123LabelHashLen = 8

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

// FormatDNS1123LabelWithHash joins prefix and suffix into a valid Kubernetes
// DNS-1123 label (at most 63 characters). When the combined input is already a
// valid DNS-1123 label within the 63-character limit (no sanitization or
// truncation needed), it is returned without a hash suffix. Whenever
// normalization changes the input or the name exceeds 63 characters,
// "-<8-hex-sha256>" derived from the full original input is appended so
// distinct names (such as "team.dev" vs "team-dev") never collide.
func FormatDNS1123LabelWithHash(prefix, suffix string) string {
	rawFull := prefix + suffix
	sanitizedPrefix := sanitizeDNS1123Label(prefix)
	sanitizedSuffix := sanitizeDNS1123Label(suffix)
	full := sanitizedPrefix + sanitizedSuffix

	if full == rawFull && len(full) <= validation.DNS1123LabelMaxLength {
		if trimmed := strings.Trim(full, "-"); trimmed == rawFull && trimmed != "" {
			return trimmed
		}
	}

	sum := sha256.Sum256([]byte(rawFull))
	hash := hex.EncodeToString(sum[:dns1123LabelHashLen/2])
	hashSuffix := "-" + hash
	maxBase := validation.DNS1123LabelMaxLength - len(hashSuffix)

	var base string
	if len(sanitizedSuffix) < maxBase {
		maxPrefix := maxBase - len(sanitizedSuffix)
		trimmedPrefix := sanitizedPrefix
		if len(trimmedPrefix) > maxPrefix {
			trimmedPrefix = trimmedPrefix[:maxPrefix]
		}

		trimmedPrefix = strings.TrimRight(trimmedPrefix, "-")
		base = strings.Trim(trimmedPrefix+sanitizedSuffix, "-")
	} else {
		truncated := full
		if len(truncated) > maxBase {
			truncated = truncated[:maxBase]
		}

		base = strings.Trim(truncated, "-")
	}

	if base == "" {
		return hash
	}

	return base + hashSuffix
}

func sanitizeDNS1123Label(s string) string {
	var b strings.Builder
	b.Grow(len(s))

	for i := range len(s) {
		ch := s[i]
		switch {
		case ch >= 'a' && ch <= 'z', ch >= '0' && ch <= '9', ch == '-':
			b.WriteByte(ch)
		case ch >= 'A' && ch <= 'Z':
			b.WriteByte(ch + ('a' - 'A'))
		default:
			b.WriteByte('-')
		}
	}

	return b.String()
}
