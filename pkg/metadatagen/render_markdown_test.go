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

package metadatagen_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/pkg/metadatagen"
)

func TestRenderMarkdown(t *testing.T) {
	t.Parallel()

	render := func(t *testing.T, fixture string) string {
		t.Helper()

		out, err := metadatagen.Generate(metadatagen.Config{
			InputDir: writeFixture(t, map[string]string{"workspaces.yaml": fixture}),
		})
		require.NoError(t, err)

		return string(out.Markdown)
	}

	t.Run("renders one section per key with metadata and prose", func(t *testing.T) {
		t.Parallel()

		md := render(t, `group: workspaces
labels:
  - name: workspaces.rc.ayaka.io/workspace
    const: LabelWorkspace
    resources: [Pod, PersistentVolumeClaim]
    values: [a, b]
    stage: Alpha
    description: Identifies the owning <Workspace>.
`)

		assert.Contains(t, md, "## Workspaces Labels {#workspaces-labels}\n")
		assert.Contains(t, md, "\n### `workspaces.rc.ayaka.io/workspace` {#workspaces-rc-ayaka-io-workspace}\n\n"+
			"- **Applies to:** `Pod`, `PersistentVolumeClaim` · **Stage:** Alpha · **Internal-only:** No\n"+
			"- **Values:** `a`, `b`\n\n"+
			"Identifies the owning &lt;Workspace&gt;.\n")
		assert.NotContains(t, md, "| --- |")
	})

	t.Run("marks prefix and deprecated keys", func(t *testing.T) {
		t.Parallel()

		md := render(t, `group: workspaces
annotations:
  - name: workspaces.rc.ayaka.io/executor-use-
    const: AnnotationExecutorLeasePrefix
    resources: [Workspace]
    internalOnly: true
    prefix: true
    deprecated: true
    stage: Beta
    description: Key prefix for per-Actor executor leases.
`)

		assert.Contains(t, md, "## Workspaces Annotations {#workspaces-annotations}\n")
		assert.Contains(t, md, "### `workspaces.rc.ayaka.io/executor-use-*` {#workspaces-rc-ayaka-io-executor-use}\n\n"+
			"- **Deprecated:** Yes\n"+
			"- **Matches:** every key that starts with `workspaces.rc.ayaka.io/executor-use-`\n"+
			"- **Applies to:** `Workspace` · **Stage:** Beta · **Internal-only:** Yes\n")
	})

	t.Run("keeps heading IDs unique when a label and an annotation share a key", func(t *testing.T) {
		t.Parallel()

		md := render(t, `group: workspaces
labels:
  - name: rc.ayaka.io/shared
    const: LabelShared
    resources: [Pod]
    stage: Alpha
    description: Label.
annotations:
  - name: rc.ayaka.io/shared
    const: AnnotationShared
    resources: [Pod]
    stage: Alpha
    description: Annotation.
`)

		assert.Equal(t, 1, strings.Count(md, "{#rc-ayaka-io-shared}"))
		assert.Equal(t, 1, strings.Count(md, "{#rc-ayaka-io-shared-annotation}"))
	})
}
