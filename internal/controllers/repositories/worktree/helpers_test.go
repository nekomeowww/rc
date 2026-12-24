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

package worktreectrl

import (
	"testing"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"

	"github.com/nekomeowww/rc/internal/controllers/repositories/repotest"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// csiClass is the StorageClass of the fake Repository volumes.
const csiClass = "csi"

// fatalHelper is the part of testing.TB and GinkgoT that newReconciler uses.
type fatalHelper interface {
	Helper()
	Fatalf(format string, args ...any)
}

// newReconciler builds a Worktree Reconciler that reads through cached and
// live.
func newReconciler(t fatalHelper, cached client.Client, live client.Reader) *Reconciler {
	t.Helper()

	reconciler, err := New(reconcilex.NewKube(cached, reconcilex.WithLiveReader(live), reconcilex.WithScheme(cached.Scheme())), repotest.RunnerImage)
	if err != nil {
		t.Fatalf("build Worktree Reconciler: %v", err)
	}

	return reconciler
}

// reconcileUntilGone runs passes until the Worktree is deleted. Clearing
// DeletionBlocked takes one pass, and removing the finalizer the next.
func reconcileUntilGone(t *testing.T, r *Reconciler, reader client.Reader, req ctrl.Request) {
	t.Helper()

	for range 3 {
		_, err := r.Reconcile(t.Context(), req)
		require.NoError(t, err)

		err = reader.Get(t.Context(), req.NamespacedName, new(repositoriesv1alpha1.Worktree))
		if apierrors.IsNotFound(err) {
			return
		}

		require.NoError(t, err)
	}

	t.Fatalf("Worktree %s was not deleted", req.NamespacedName)
}
