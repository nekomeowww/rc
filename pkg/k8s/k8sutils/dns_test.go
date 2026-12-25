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

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
)

const testArchivePushSuffix = "-archive-push"

func TestFormatDNS1123LabelWithHash(t *testing.T) {
	t.Parallel()

	t.Run("returns combined label unchanged when within 63 characters", func(t *testing.T) {
		t.Parallel()

		got := k8sutils.FormatDNS1123LabelWithHash("ws-1", testArchivePushSuffix)
		assert.Equal(t, "ws-1-archive-push", got)
		assert.Empty(t, validation.IsDNS1123Label(got))
	})

	t.Run("keeps exact 63-character label without adding hash", func(t *testing.T) {
		t.Parallel()

		prefix := strings.Repeat("a", validation.DNS1123LabelMaxLength-len(testArchivePushSuffix))
		got := k8sutils.FormatDNS1123LabelWithHash(prefix, testArchivePushSuffix)
		assert.Equal(t, prefix+testArchivePushSuffix, got)
		assert.Len(t, got, validation.DNS1123LabelMaxLength)
		assert.Empty(t, validation.IsDNS1123Label(got))
	})

	t.Run("truncates and appends deterministic 8-hex hash when exceeding 63 characters", func(t *testing.T) {
		t.Parallel()

		prefix := strings.Repeat("a", 60)
		got1 := k8sutils.FormatDNS1123LabelWithHash(prefix, testArchivePushSuffix)
		got2 := k8sutils.FormatDNS1123LabelWithHash(prefix, testArchivePushSuffix)

		assert.Equal(t, got1, got2)
		assert.LessOrEqual(t, len(got1), validation.DNS1123LabelMaxLength)
		assert.Empty(t, validation.IsDNS1123Label(got1))
		assert.Contains(t, got1, "-archive-push-")
	})

	t.Run("avoids collisions for long prefixes sharing the same leading characters", func(t *testing.T) {
		t.Parallel()

		base := strings.Repeat("a", 59)
		a := k8sutils.FormatDNS1123LabelWithHash(base+"1", "-bootstrap-1")
		b := k8sutils.FormatDNS1123LabelWithHash(base+"2", "-bootstrap-1")

		assert.NotEqual(t, a, b)
		assert.LessOrEqual(t, len(a), validation.DNS1123LabelMaxLength)
		assert.LessOrEqual(t, len(b), validation.DNS1123LabelMaxLength)
		assert.Empty(t, validation.IsDNS1123Label(a))
		assert.Empty(t, validation.IsDNS1123Label(b))
	})

	t.Run("trims trailing hyphens before appending suffix and hash", func(t *testing.T) {
		t.Parallel()

		// 40 'a's + hyphens right at the truncation boundary (41 chars for -archive-push).
		prefix := strings.Repeat("a", 40) + "---" + strings.Repeat("b", 20)
		got := k8sutils.FormatDNS1123LabelWithHash(prefix, testArchivePushSuffix)

		assert.LessOrEqual(t, len(got), validation.DNS1123LabelMaxLength)
		assert.NotContains(t, got, "--")
		assert.Empty(t, validation.IsDNS1123Label(got))
	})

	t.Run("handles oversized suffix cleanly", func(t *testing.T) {
		t.Parallel()

		got := k8sutils.FormatDNS1123LabelWithHash("ws", "-"+strings.Repeat("s", 70))
		assert.LessOrEqual(t, len(got), validation.DNS1123LabelMaxLength)
		assert.Empty(t, validation.IsDNS1123Label(got))
	})

	t.Run("handles empty or hyphen-only inputs", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			prefix string
			suffix string
		}{
			{
				prefix: "",
				suffix: "",
			},
			{
				prefix: "---",
				suffix: "---",
			},
			{
				prefix: "",
				suffix: testArchivePushSuffix,
			},
		} {
			got := k8sutils.FormatDNS1123LabelWithHash(tc.prefix, tc.suffix)
			assert.NotEmpty(t, got)
			assert.LessOrEqual(t, len(got), validation.DNS1123LabelMaxLength)
			assert.Empty(t, validation.IsDNS1123Label(got))
		}
	})

	t.Run("sanitizes uppercase and dots with hash so distinct inputs never collide", func(t *testing.T) {
		t.Parallel()

		dotted := k8sutils.FormatDNS1123LabelWithHash("team.dev", testArchivePushSuffix)
		dashed := k8sutils.FormatDNS1123LabelWithHash("team-dev", testArchivePushSuffix)
		assert.Equal(t, "team-dev-archive-push", dashed)
		assert.NotEqual(t, dashed, dotted)
		assert.True(t, strings.HasPrefix(dotted, "team-dev-archive-push-"))
		assert.LessOrEqual(t, len(dotted), validation.DNS1123LabelMaxLength)
		assert.Empty(t, validation.IsDNS1123Label(dotted))
		assert.Empty(t, validation.IsDNS1123Label(dashed))

		upper := k8sutils.FormatDNS1123LabelWithHash("My.Repo", "-Bootstrap-1")
		assert.True(t, strings.HasPrefix(upper, "my-repo-bootstrap-1-"))
		assert.Empty(t, validation.IsDNS1123Label(upper))
	})
}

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
