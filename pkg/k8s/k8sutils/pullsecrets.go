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

package k8sutils

import (
	"slices"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
)

// MergeImagePullSecrets keeps the first occurrence of each non-empty name.
// No entries yield nil. A supplied list containing only blank names yields an
// empty slice, preserving the distinction in Device pool fingerprints.
func MergeImagePullSecrets(base, override []corev1.LocalObjectReference) []corev1.LocalObjectReference {
	if len(base) == 0 && len(override) == 0 {
		return nil
	}

	return lo.Uniq(lo.Filter(slices.Concat(base, override), func(secret corev1.LocalObjectReference, _ int) bool {
		return secret.Name != ""
	}))
}
