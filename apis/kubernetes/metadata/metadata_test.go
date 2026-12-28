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

package metadata_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	"github.com/nekomeowww/rc/pkg/metadatagen"
)

func TestRegistryEntries(t *testing.T) {
	t.Parallel()

	labels := metadata.AllLabels()
	annotations := metadata.AllAnnotations()

	require.NotEmpty(t, labels, "label registry must not be empty")
	require.NotEmpty(t, annotations, "annotation registry must not be empty")

	validateInstances := func(t *testing.T, expectedKind metadata.Kind, instances []metadata.Instance) {
		t.Helper()

		seen := make(map[string]struct{}, len(instances))
		for _, inst := range instances {
			assert.Equal(t, expectedKind, inst.Kind, "unexpected kind for %q", inst.Name)
			assert.NotEmpty(t, inst.Name, "key name must not be empty")
			assert.NotEmpty(t, inst.Group, "group must not be empty for %q", inst.Name)
			assert.NotEmpty(t, inst.Resources, "resources must not be empty for %q", inst.Name)
			assert.NotEmpty(t, strings.TrimSpace(inst.Description), "description must not be empty for %q", inst.Name)

			_, duplicate := seen[inst.Name]
			assert.False(t, duplicate, "duplicate %s key %q", expectedKind, inst.Name)
			seen[inst.Name] = struct{}{}

			domainPrefix, _, hasSlash := strings.Cut(inst.Name, "/")
			require.True(t, hasSlash, "key %q must have a domain prefix", inst.Name)
			assert.True(t,
				domainPrefix == metadatagen.DefaultDomain || strings.HasSuffix(domainPrefix, "."+metadatagen.DefaultDomain),
				"key %q must use %s or a subdomain", inst.Name, metadatagen.DefaultDomain,
			)

			candidate := inst.Name
			if inst.Prefix {
				assert.True(t, strings.HasSuffix(inst.Name, "-"), "prefix key %q must end with '-'", inst.Name)
				candidate = inst.Name + "example"
			}

			assert.Empty(t, validation.IsQualifiedName(candidate), "key %q must be a valid Kubernetes qualified name", inst.Name)

			switch inst.Stage {
			case metadata.StageAlpha, metadata.StageBeta, metadata.StageStable:
			default:
				assert.Failf(t, "invalid stage", "key %q has unexpected stage %q", inst.Name, inst.Stage)
			}
		}
	}

	t.Run("labels are valid and unique", func(t *testing.T) {
		t.Parallel()
		validateInstances(t, metadata.KindLabel, labels)
	})

	t.Run("annotations are valid and unique", func(t *testing.T) {
		t.Parallel()
		validateInstances(t, metadata.KindAnnotation, annotations)
	})

	t.Run("returned slices are defensive copies", func(t *testing.T) {
		t.Parallel()

		firstLabels := metadata.AllLabels()
		originalName := firstLabels[0].Name
		originalResource := firstLabels[0].Resources[0]

		firstLabels[0].Name = "mutated"
		firstLabels[0].Resources[0] = "MutatedResource"

		secondLabels := metadata.AllLabels()
		assert.Equal(t, originalName, secondLabels[0].Name)
		assert.Equal(t, originalResource, secondLabels[0].Resources[0])

		firstAnnotations := metadata.AllAnnotations()
		originalAnnName := firstAnnotations[0].Name
		firstAnnotations[0].Name = "mutated"

		secondAnnotations := metadata.AllAnnotations()
		assert.Equal(t, originalAnnName, secondAnnotations[0].Name)
	})
}

func TestGeneratedFilesUpToDate(t *testing.T) {
	t.Parallel()

	out, err := metadatagen.Generate(metadatagen.Config{
		InputDir:    filepath.Join("..", "..", "metadata"),
		Domain:      metadatagen.DefaultDomain,
		PackagePath: "github.com/nekomeowww/rc/apis/kubernetes/metadata",
		PackageName: "metadata",
	})
	require.NoError(t, err)

	// Normalize CRLF to LF so freshness checks stay platform-independent on
	// Windows Git checkouts with core.autocrlf=true.
	committedGo, err := os.ReadFile("zz_generated.metadata.go")
	require.NoError(t, err)
	assert.Equal(t, string(out.Go), strings.ReplaceAll(string(committedGo), "\r\n", "\n"),
		"zz_generated.metadata.go is out of date; run `go generate ./apis/kubernetes/metadata/...`")

	committedMarkdown, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "content", "en", "reference", "labels-and-annotations.md"))
	require.NoError(t, err)
	assert.Equal(t, string(out.Markdown), strings.ReplaceAll(string(committedMarkdown), "\r\n", "\n"),
		"docs/content/en/reference/labels-and-annotations.md is out of date; run `go generate ./apis/kubernetes/metadata/...`")
}
