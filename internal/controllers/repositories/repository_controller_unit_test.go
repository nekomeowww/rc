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

package repositories

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/util/validation"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
)

// ROOT CAUSE:
//
// repositoryBootstrapJobName concatenated repository.Name + "-bootstrap-" +
// generation directly without enforcing the 63-character Kubernetes DNS-1123
// label limit required for batch/v1 Job names (and the batch.kubernetes.io/job-name
// label value). A 60-character Repository name produced a 72-character Job name
// that the Kubernetes API server rejected on Create.
//
// repositoryBootstrapJobName now delegates to k8sutils.FormatDNS1123LabelWithHash,
// preserving short names while truncating and hashing oversized names into a
// valid, collision-resistant DNS-1123 label <= 63 characters.
func TestRepositoryBootstrapJobName(t *testing.T) {
	t.Parallel()

	t.Run("keeps short Repository names unchanged", func(t *testing.T) {
		t.Parallel()

		repo := &repositoriesv1alpha1.Repository{}
		repo.Name = "my-repo"
		repo.Generation = 3

		got := repositoryBootstrapJobName(repo)
		assert.Equal(t, "my-repo-bootstrap-3", got)
		assert.Empty(t, validation.IsDNS1123Label(got))
	})

	t.Run("bounds 60-character Repository names to valid 63-character DNS-1123 labels", func(t *testing.T) {
		t.Parallel()

		base := strings.Repeat("r", 59)
		repoA := &repositoriesv1alpha1.Repository{}
		repoA.Name = base + "a"
		repoA.Generation = 1

		repoB := &repositoriesv1alpha1.Repository{}
		repoB.Name = base + "b"
		repoB.Generation = 1

		nameA := repositoryBootstrapJobName(repoA)
		nameB := repositoryBootstrapJobName(repoB)

		assert.LessOrEqual(t, len(nameA), validation.DNS1123LabelMaxLength)
		assert.LessOrEqual(t, len(nameB), validation.DNS1123LabelMaxLength)
		assert.Empty(t, validation.IsDNS1123Label(nameA))
		assert.Empty(t, validation.IsDNS1123Label(nameB))
		assert.NotEqual(t, nameA, nameB)
	})
}
