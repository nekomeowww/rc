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

package crddoc_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/pkg/refdoc/crddoc"
)

const widgetCRD = `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: widgets.example.com
spec:
  group: example.com
  names:
    kind: Widget
    listKind: WidgetList
    plural: widgets
    shortNames:
    - wdg
    singular: widget
  scope: Namespaced
  versions:
  - name: v1alpha1
    served: true
    storage: true
    subresources:
      status: {}
    additionalPrinterColumns:
    - jsonPath: .status.phase
      name: Phase
      type: string
    schema:
      openAPIV3Schema:
        description: Widget is a test kind named rc-<owner-uid>.
        type: object
        properties:
          apiVersion:
            type: string
          kind:
            type: string
          metadata:
            type: object
          spec:
            description: spec of the Widget.
            type: object
            required:
            - mode
            x-kubernetes-validations:
            - rule: self.mode == 'A' || has(self.size)
              message: size is required unless mode is A
            properties:
              mode:
                description: mode selects the behavior.
                type: string
                default: A
                enum:
                - A
                - B
              command:
                type: array
                minItems: 1
                maxItems: 256
                items:
                  type: string
                  minLength: 1
              size:
                type: integer
                minimum: 1
              storage:
                description: storage of the Widget.
                type: object
                properties:
                  class:
                    type: string
              affinity:
                type: object
                properties:
                  nodeAffinity:
                    type: object
                  podAffinity:
                    type: object
                  podAntiAffinity:
                    type: object
              labels:
                type: object
                additionalProperties:
                  type: string
              items:
                type: array
                items:
                  type: object
                  properties:
                    name:
                      type: string
          status:
            type: object
            properties:
              phase:
                type: string
                enum:
                - ""
                - Ready
`

func writeCRD(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "example.com_widgets.yaml"), []byte(widgetCRD), 0o600))

	return dir
}

func TestLoadDir(t *testing.T) {
	t.Parallel()

	crds, err := crddoc.LoadDir(writeCRD(t))
	require.NoError(t, err)
	require.Len(t, crds, 1)
	assert.Equal(t, "Widget", crds[0].Spec.Names.Kind)
}

func TestRender(t *testing.T) {
	t.Parallel()

	crds, err := crddoc.LoadDir(writeCRD(t))
	require.NoError(t, err)

	page := string(crddoc.Render(crddoc.Page{
		Header: "<!-- header -->\n",
		CRD:    crds[0],
		Intro:  "See [Widgets](widgets.md).",
		Rows: []crddoc.Row{
			{
				Name:  "Go types",
				Value: "`widget_types.go`",
			},
		},
	}))

	t.Run("opens with the kind, a summary line, the description, and the intro", func(t *testing.T) {
		t.Parallel()

		assert.Contains(t, page, "<!-- header -->\n\n# Widget\n\n`example.com/v1alpha1` · Namespaced · short names `wdg`\n\n"+
			"Widget is a test kind named rc-&lt;owner-uid&gt;.\n\nSee [Widgets](widgets.md).\n")
	})

	t.Run("lists the kind metadata", func(t *testing.T) {
		t.Parallel()

		assert.Contains(t, page, "| Group | `example.com` |")
		assert.Contains(t, page, "| Version | `v1alpha1` |")
		assert.Contains(t, page, "| Short names | `wdg` |")
		assert.Contains(t, page, "| Go types | `widget_types.go` |")
		assert.Contains(t, page, "| Phase | string | `.status.phase` | 0 | — |")
	})

	t.Run("escapes descriptions", func(t *testing.T) {
		t.Parallel()

		assert.NotContains(t, page, "<owner-uid>")
	})

	t.Run("renders spec fields with validation and defaults", func(t *testing.T) {
		t.Parallel()

		assert.Contains(t, page, "| `mode` | string | Yes | `\"A\"` | Enum: `A`, `B` | mode selects the behavior. |")
		assert.Contains(t, page, "| `size` | integer | No | — | Minimum: 1 | — |")
		assert.Contains(t, page, "| `labels` | map[string]string | No | — | — | — |")
		assert.Contains(t, page, "- `self.mode == 'A' || has(self.size)`: size is required unless mode is A")
	})

	// ROOT CAUSE:
	//
	// Removing the quotes from an empty enum string left two adjacent
	// backticks in the table. Keep the JSON quotes to show the allowed value.
	t.Run("shows the empty string alongside named enum values", func(t *testing.T) {
		t.Parallel()

		assert.Contains(t, page, "| `phase` | string | No | — | Enum: `\"\"`, `Ready` | — |")
	})

	t.Run("shows each item constraint separately from list bounds", func(t *testing.T) {
		t.Parallel()

		assert.Contains(t, page, "| `command` | []string | No | — | Min items: 1<br>Max items: 256<br>Each item: Min length: 1 | — |")
	})

	t.Run("links nested objects to their own sections", func(t *testing.T) {
		t.Parallel()

		assert.Contains(t, page, "| `storage` | [object](#widget-spec-storage) |")
		assert.Contains(t, page, "### `spec.storage` {#widget-spec-storage}")
		assert.Contains(t, page, "| `items` | [][object](#widget-spec-items-items) |")
		assert.Contains(t, page, "### `spec.items[]` {#widget-spec-items-items}")
	})

	t.Run("links embedded Kubernetes types instead of expanding them", func(t *testing.T) {
		t.Parallel()

		assert.Contains(t, page, "| `affinity` | [Affinity](https://kubernetes.io/docs/reference/kubernetes-api/workload-resources/pod-v1/#affinity) |")
		assert.NotContains(t, page, "spec.affinity`")
	})

	t.Run("renders spec and its nested sections before status", func(t *testing.T) {
		t.Parallel()

		assert.Less(t, strings.Index(page, "{#widget-spec-storage}"), strings.Index(page, "{#widget-status}"))
	})
}
