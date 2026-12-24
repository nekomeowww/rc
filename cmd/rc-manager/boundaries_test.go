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

package main

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPackageImportBoundaries(t *testing.T) {
	t.Parallel()

	listPackages := func(t *testing.T, target, format string) []string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "go", "list", "-f", format, target)
		cmd.Dir = "../.."
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "go list %s: %s", target, string(out))

		return strings.Fields(string(out))
	}

	listDeps := func(t *testing.T, target string) []string {
		t.Helper()

		return listPackages(t, target, `{{range .Deps}}{{println .}}{{end}}`)
	}

	assertNoPrefix := func(t *testing.T, deps []string, forbidden ...string) {
		t.Helper()

		for _, dep := range deps {
			for _, prefix := range forbidden {
				assert.False(t, dep == prefix || strings.HasPrefix(dep, prefix+"/"),
					"unexpected dependency %q (forbidden prefix %q)", dep, prefix)
			}
		}
	}

	t.Run("rc-manager does not depend on in-pod runtime, sandbox servers, rcctl, or retired internal/cli", func(t *testing.T) {
		t.Parallel()
		assertNoPrefix(t,
			listDeps(t, "./cmd/rc-manager"),
			"github.com/nekomeowww/rc/internal/runtime/rckube",
			"github.com/nekomeowww/rc/internal/runtime/osprocess",
			"github.com/nekomeowww/rc/internal/datad/sandbox",
			"github.com/nekomeowww/rc/internal/rcctl",
			"github.com/nekomeowww/rc/internal/cli",
		)
	})

	t.Run("rc-kube does not depend on controllers, gateway, rcctl, or retired internal/cli", func(t *testing.T) {
		t.Parallel()
		assertNoPrefix(t,
			listDeps(t, "./cmd/rc-kube"),
			"github.com/nekomeowww/rc/internal/controllers/configs",
			"github.com/nekomeowww/rc/internal/datad/gateway",
			"github.com/nekomeowww/rc/internal/rcctl",
			"github.com/nekomeowww/rc/internal/cli",
		)
	})

	t.Run("rcctl does not depend on controllers, gateway, sandbox servers, or retired internal/cli", func(t *testing.T) {
		t.Parallel()
		assertNoPrefix(t,
			listDeps(t, "./cmd/rcctl"),
			"github.com/nekomeowww/rc/internal/controllers",
			"github.com/nekomeowww/rc/internal/datad/gateway",
			"github.com/nekomeowww/rc/internal/datad/sandbox",
			"github.com/nekomeowww/rc/internal/cli",
		)
	})

	t.Run("rcctl does not link the storage archive S3 client or the AWS SDK", func(t *testing.T) {
		t.Parallel()
		assertNoPrefix(t,
			listDeps(t, "./cmd/rcctl"),
			"github.com/nekomeowww/rc/internal/storagearchive/s3archive",
			"github.com/nekomeowww/rc/pkg/aws",
			"github.com/aws/aws-sdk-go-v2",
		)
	})

	t.Run("object packages do not import controllers or manager wiring", func(t *testing.T) {
		t.Parallel()
		assertNoPrefix(t,
			listPackages(t, "./internal/objects/...", `{{range .Imports}}{{println .}}{{end}}`),
			"github.com/nekomeowww/rc/internal/controllers",
			"sigs.k8s.io/controller-runtime/pkg/manager",
			"sigs.k8s.io/controller-runtime/pkg/builder",
			"sigs.k8s.io/controller-runtime/pkg/source",
			"sigs.k8s.io/controller-runtime/pkg/predicate",
		)
	})

	t.Run("model packages do not import controllers, objects, or sibling model packages", func(t *testing.T) {
		t.Parallel()

		imports := listPackages(t, "./internal/models/...", `{{range .Imports}}{{println .}}{{end}}`)
		assertNoPrefix(t,
			imports,
			"github.com/nekomeowww/rc/internal/controllers",
			"github.com/nekomeowww/rc/internal/objects",
			"github.com/nekomeowww/rc/internal/models",
		)
	})

	t.Run("pkg packages do not import internal packages", func(t *testing.T) {
		t.Parallel()
		assertNoPrefix(t,
			listDeps(t, "./pkg/..."),
			"github.com/nekomeowww/rc/internal",
		)
	})
}
