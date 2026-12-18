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

package k8sutils_test

import (
	"strings"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
)

func TestFormatDNS1123With(t *testing.T) {
	t.Parallel()

	t.Run("applies modifier and trims trailing separators after truncation", func(t *testing.T) {
		t.Parallel()

		got := k8sutils.FormatDNS1123With("%s-%s", strings.ToLower, "WS", "GPU")
		assert.Equal(t, "ws-gpu", got)

		long := strings.Repeat("a", validation.DNS1123SubdomainMaxLength-1) + "--b"
		truncated := k8sutils.FormatDNS1123With("%s", nil, long)
		assert.LessOrEqual(t, len(truncated), validation.DNS1123SubdomainMaxLength)
		assert.Empty(t, validation.IsDNS1123Subdomain(truncated))
	})
}

func TestFormatDNS1123WithSuffix(t *testing.T) {
	t.Parallel()

	t.Run("preserves suffix on long prefix", func(t *testing.T) {
		t.Parallel()

		suffix := "-gpu-deadbeef"
		got := k8sutils.FormatDNS1123WithSuffix(strings.Repeat("a", 300), suffix)
		assert.LessOrEqual(t, len(got), validation.DNS1123SubdomainMaxLength)
		assert.True(t, strings.HasSuffix(got, suffix))
		assert.Empty(t, validation.IsDNS1123Subdomain(got))
	})

	t.Run("falls back to suffix without leading separator when prefix trims to empty", func(t *testing.T) {
		t.Parallel()

		got := k8sutils.FormatDNS1123WithSuffix("---...", "-gpu-deadbeef")
		assert.Equal(t, "gpu-deadbeef", got)
		assert.Empty(t, validation.IsDNS1123Subdomain(got))
	})
}

func TestDeepCopySlice(t *testing.T) {
	t.Parallel()

	t.Run("returns nil for empty slice", func(t *testing.T) {
		t.Parallel()

		assert.Nil(t, k8sutils.DeepCopySlice([]corev1.Toleration(nil)))
		assert.Nil(t, k8sutils.DeepCopySlice([]corev1.Toleration{}))
	})

	t.Run("deep-copies pointer fields inside Kubernetes structs", func(t *testing.T) {
		t.Parallel()

		in := []corev1.Toleration{
			{
				Key:               "gpu",
				Operator:          corev1.TolerationOpExists,
				TolerationSeconds: lo.ToPtr(int64(30)),
			},
		}

		copied := k8sutils.DeepCopySlice(in)
		require.Len(t, copied, 1)
		require.NotNil(t, copied[0].TolerationSeconds)
		assert.Equal(t, int64(30), *copied[0].TolerationSeconds)
		assert.NotSame(t, in[0].TolerationSeconds, copied[0].TolerationSeconds)

		*copied[0].TolerationSeconds = 99
		assert.Equal(t, int64(30), *in[0].TolerationSeconds)
	})
}

func TestMergeImagePullSecrets(t *testing.T) {
	t.Parallel()

	first := corev1.LocalObjectReference{Name: "first"}
	second := corev1.LocalObjectReference{Name: "second"}
	base := []corev1.LocalObjectReference{first, {}}
	extra := []corev1.LocalObjectReference{second, first}
	merged := k8sutils.MergeImagePullSecrets(base, extra)
	require.Equal(t, []corev1.LocalObjectReference{first, second}, merged)
	merged[0].Name = "changed"

	assert.Equal(t, first, base[0])
	assert.Nil(t, k8sutils.MergeImagePullSecrets(nil, nil))
	assert.Equal(t, []corev1.LocalObjectReference{}, k8sutils.MergeImagePullSecrets(nil, []corev1.LocalObjectReference{{}}))
}
