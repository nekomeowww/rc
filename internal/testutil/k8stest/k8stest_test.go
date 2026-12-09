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

package k8stest

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

func TestNewScheme(t *testing.T) {
	t.Parallel()

	s := NewScheme(t)

	registered := []runtime.Object{
		&corev1.Pod{},
		&appsv1.Deployment{},
		&batchv1.Job{},
		&rbacv1.Role{},
		&storagev1.StorageClass{},
		&configsv1alpha1.AgentCredential{},
		&configsv1alpha1.Credential{},
		&repositoriesv1alpha1.Repository{},
		&repositoriesv1alpha1.RepositoryExec{},
		&repositoriesv1alpha1.RepositorySync{},
		&repositoriesv1alpha1.Worktree{},
		&repositoriesv1alpha1.WorktreeExec{},
		&workspacesv1alpha1.Actor{},
		&workspacesv1alpha1.Workspace{},
		&workspacesv1alpha1.WorkspaceEnvironment{},
		&workspacesv1alpha1.WorkspaceExec{},
	}

	for _, obj := range registered {
		gvks, _, err := s.ObjectKinds(obj)
		require.NoError(t, err, "object %T should be registered in scheme", obj)
		assert.NotEmpty(t, gvks)
	}
}

func TestNewFakeClient(t *testing.T) {
	t.Parallel()

	t.Run("serves preloaded objects and supports CRD status subresource updates", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "demo",
				Namespace: "default",
			},
		}
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "demo-pod",
				Namespace: "default",
			},
		}

		cl := NewFakeClient(t, ws, pod)

		var gotPod corev1.Pod
		require.NoError(t, cl.Get(t.Context(), client.ObjectKeyFromObject(pod), &gotPod))
		assert.Equal(t, "demo-pod", gotPod.Name)

		var gotWS workspacesv1alpha1.Workspace
		require.NoError(t, cl.Get(t.Context(), client.ObjectKeyFromObject(ws), &gotWS))

		gotWS.Status.RuntimeImage = "example.com/runner:v1"
		require.NoError(t, cl.Status().Update(t.Context(), &gotWS))

		var updated workspacesv1alpha1.Workspace
		require.NoError(t, cl.Get(t.Context(), client.ObjectKeyFromObject(ws), &updated))
		assert.Equal(t, "example.com/runner:v1", updated.Status.RuntimeImage)
	})
}
