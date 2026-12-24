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

package repositoryaccess

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

func TestHolds(t *testing.T) {
	t.Parallel()

	repository := &repositoriesv1alpha1.Repository{Name: testSourceName, Namespace: metav1.NamespaceDefault, UID: testRepositoryUID}
	lease := &coordinationv1.Lease{Name: LeaseKey(repository).Name, Namespace: repository.Namespace}
	require.NoError(t, holdset.Encode(lease, StateAnnotation, holdset.State{Holders: []holdset.Holder{holder("writer", Write)}}))

	t.Run("reports a recorded holder key", func(t *testing.T) {
		t.Parallel()

		assert.True(t, Holds(lease, key("writer")))
	})

	t.Run("does not report another key", func(t *testing.T) {
		t.Parallel()

		assert.False(t, Holds(lease, key("reader")))
	})

	t.Run("treats a missing Lease as holding nothing", func(t *testing.T) {
		t.Parallel()

		assert.False(t, Holds(nil, key("writer")))
	})

	t.Run("fails closed on an unreadable reservation", func(t *testing.T) {
		t.Parallel()

		broken := lease.DeepCopy()
		broken.Annotations = map[string]string{StateAnnotation: "{"}

		assert.True(t, Holds(broken, key("writer")), "a caller that releases only held keys must still try")
	})
}
