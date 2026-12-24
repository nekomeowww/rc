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

package workspacectrl

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/repositoryaccess"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

func TestWorkspacesForRepositoryLease(t *testing.T) {
	t.Parallel()

	t.Run("wakes the Workspaces the hold set names and no other holder", func(t *testing.T) {
		t.Parallel()

		first := &workspacesv1alpha1.Workspace{Name: "first", Namespace: testNamespace, UID: "lease-first-uid"}
		second := &workspacesv1alpha1.Workspace{Name: "second", Namespace: testNamespace, UID: "lease-second-uid"}
		lease := &coordinationv1.Lease{Name: "rc-repository-example", Namespace: testNamespace}
		require.NoError(t, holdset.Encode(lease, repositoryaccess.StateAnnotation, holdset.State{Holders: []holdset.Holder{
			repositoryaccess.Holder(repositoryaccess.KindWorkspace, first, repositoryaccess.Mount),
			repositoryaccess.Holder(repositoryaccess.KindWorkspace, second, repositoryaccess.Mount),
			{Kind: repositoryaccess.KindRepositorySync, Name: "sync", UID: "sync-uid", Mode: repositoryaccess.Write},
		}}))

		assert.ElementsMatch(t, []reconcile.Request{
			{NamespacedName: client.ObjectKeyFromObject(first)},
			{NamespacedName: client.ObjectKeyFromObject(second)},
		}, workspacesForRepositoryLease(t.Context(), lease))
	})

	t.Run("wakes nothing for an unreadable hold set", func(t *testing.T) {
		t.Parallel()

		lease := &coordinationv1.Lease{
			Name:        "rc-repository-example",
			Namespace:   testNamespace,
			Annotations: map[string]string{repositoryaccess.StateAnnotation: "{"},
		}

		assert.Empty(t, workspacesForRepositoryLease(t.Context(), lease))
	})
}
