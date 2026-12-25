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
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	configobj "github.com/nekomeowww/rc/internal/objects/configs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const testUserSecret = "user-config"

// secretLabelFixture runs the Workspace controller against a cache that,
// like the manager's, holds only Secrets labeled
// metadata.LabelSecretConsumer. The live reader sees every Secret.
type secretLabelFixture struct {
	client     client.WithWatch
	reconciler *WorkspaceReconciler
	workspace  *workspacesv1alpha1.Workspace
	patches    int
	liveGets   int
	// patchErr, when set, fails every Secret patch.
	patchErr error
}

func (f *secretLabelFixture) reconcile(t *testing.T) reconcile.Result {
	t.Helper()

	result, err := f.reconciler.Reconcile(t.Context(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.workspace)})
	require.NoError(t, err)
	require.NoError(t, f.client.Get(t.Context(), client.ObjectKeyFromObject(f.workspace), f.workspace))

	return result
}

func (f *secretLabelFixture) dependencies(t *testing.T) *metav1.Condition {
	t.Helper()

	cond := meta.FindStatusCondition(f.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDependenciesReady)
	require.NotNil(t, cond)

	return cond
}

func (f *secretLabelFixture) secret(t *testing.T) *corev1.Secret {
	t.Helper()

	secret := new(corev1.Secret)
	require.NoError(t, f.client.Get(t.Context(), client.ObjectKey{Namespace: testNamespace, Name: testUserSecret}, secret))

	return secret
}

func newSecretLabelFixture(t *testing.T, objects ...client.Object) *secretLabelFixture {
	t.Helper()

	scheme := newTestScheme(t)
	ws := &workspacesv1alpha1.Workspace{
		Name: "labels", Namespace: testNamespace, UID: "labels-uid",
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			Image:        testRuntimeImage,
			Storage:      &workspacesv1alpha1.PersistentStorageSpec{StorageClassName: testStorageClass, Size: resource.MustParse("1Gi")},
			SecretRefs:   []workspacesv1alpha1.LocalReference{{Name: testUserSecret}},
		},
	}
	base := fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(ws, &workspacesv1alpha1.WorkspaceExec{}, &corev1.PersistentVolumeClaim{}, &corev1.Pod{}).
		WithObjects(append(objects, ws)...).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
		WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).
		Build()
	f := &secretLabelFixture{client: base, workspace: ws}

	cached := interceptor.NewClient(base, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			err := c.Get(ctx, key, obj, opts...)
			if secret, ok := obj.(*corev1.Secret); ok && err == nil && !configobj.HasCacheLabel(secret) {
				return apierrors.NewNotFound(corev1.Resource("secrets"), key.Name)
			}

			return err
		},
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if _, ok := obj.(*corev1.Secret); ok {
				f.patches++

				if f.patchErr != nil {
					return f.patchErr
				}
			}

			return c.Patch(ctx, obj, patch, opts...)
		},
	})
	live := interceptor.NewClient(base, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*corev1.Secret); ok {
				f.liveGets++
			}

			return c.Get(ctx, key, obj, opts...)
		},
	})
	f.reconciler = &WorkspaceReconciler{Client: cached, APIReader: live, Scheme: scheme, Config: newTestManagerConfigStore(t)}

	return f
}

func TestLabelUserSecrets(t *testing.T) {
	t.Parallel()

	t.Run("labels a referenced Secret the cache cannot see, once", func(t *testing.T) {
		t.Parallel()

		f := newSecretLabelFixture(t, &corev1.Secret{Name: testUserSecret, Namespace: testNamespace})

		f.reconcile(t)
		assert.Equal(t, workspaceobj.ReasonSecretLabeled, f.dependencies(t).Reason)
		assert.Equal(t, configobj.SecretConsumerWorkspaces, f.secret(t).Labels[metadata.LabelSecretConsumer])
		assert.Equal(t, 1, f.patches)
		assert.Equal(t, 1, f.liveGets)

		f.reconcile(t)
		assert.Equal(t, metav1.ConditionTrue, f.dependencies(t).Status, "the cache shows the labeled Secret")
		assert.Equal(t, 1, f.patches, "a labeled Secret is not patched again")
		assert.Equal(t, 1, f.liveGets, "a cached Secret is not read live")
	})

	t.Run("keeps the label value another rc domain set", func(t *testing.T) {
		t.Parallel()

		f := newSecretLabelFixture(t, &corev1.Secret{
			Name:      testUserSecret,
			Namespace: testNamespace,
			Labels:    map[string]string{metadata.LabelSecretConsumer: configobj.SecretConsumerCredentials},
		})

		f.reconcile(t)
		assert.Equal(t, metav1.ConditionTrue, f.dependencies(t).Status)
		assert.Equal(t, configobj.SecretConsumerCredentials, f.secret(t).Labels[metadata.LabelSecretConsumer])
		assert.Zero(t, f.patches)
		assert.Zero(t, f.liveGets)
	})

	t.Run("rechecks a missing Secret it cannot watch", func(t *testing.T) {
		t.Parallel()

		f := newSecretLabelFixture(t)

		result := f.reconcile(t)
		assert.Equal(t, workspaceobj.ReasonSecretNotFound, f.dependencies(t).Reason)
		assert.Positive(t, result.RequeueAfter)
		assert.LessOrEqual(t, result.RequeueAfter, time.Minute, "a new unlabeled Secret makes no watch event")

		require.NoError(t, f.client.Create(t.Context(), &corev1.Secret{Name: testUserSecret, Namespace: testNamespace}))
		f.reconcile(t)
		assert.Equal(t, workspaceobj.ReasonSecretLabeled, f.dependencies(t).Reason)
		assert.Equal(t, configobj.SecretConsumerWorkspaces, f.secret(t).Labels[metadata.LabelSecretConsumer])
	})

	// ROOT CAUSE:
	//
	// DependenciesPhase.Act returned every failed label patch as an error.
	// An error ends the pass, so a patch the API server always refuses, such
	// as one denied by RBAC or by admission, failed every pass with backoff,
	// and Retention, a later phase, never ran: an idle Workspace with such a
	// Secret was never suspended or deleted.
	//
	// A Forbidden or Invalid patch is now an unhealthy DependenciesReady
	// observation, so the pass goes on to Retention. Other failures stay
	// errors and are retried with backoff.
	t.Run("reports a Secret that cannot be labeled as unhealthy and lets Retention run", func(t *testing.T) {
		t.Parallel()

		for name, patchErr := range map[string]error{
			"forbidden": apierrors.NewForbidden(corev1.Resource("secrets"), testUserSecret, errors.New("RBAC denies patch")),
			"invalid":   apierrors.NewInvalid(corev1.SchemeGroupVersion.WithKind("Secret").GroupKind(), testUserSecret, nil),
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				f := newSecretLabelFixture(t, &corev1.Secret{Name: testUserSecret, Namespace: testNamespace})
				f.patchErr = patchErr

				result := f.reconcile(t)

				cond := f.dependencies(t)
				assert.Equal(t, metav1.ConditionFalse, cond.Status)
				assert.Equal(t, workspaceobj.ReasonSecretNotLabeled, cond.Reason)
				assert.Contains(t, cond.Message, testUserSecret)
				assert.NotNil(t, f.workspace.Status.LastActivityTime, "Retention ran after DependenciesReady")
				assert.Positive(t, result.RequeueAfter)
				assert.LessOrEqual(t, result.RequeueAfter, time.Minute, "an unlabeled Secret makes no watch event")
			})
		}
	})

	t.Run("returns a transient labeling failure for backoff", func(t *testing.T) {
		t.Parallel()

		f := newSecretLabelFixture(t, &corev1.Secret{Name: testUserSecret, Namespace: testNamespace})
		f.patchErr = apierrors.NewServiceUnavailable("etcd is down")

		_, err := f.reconciler.Reconcile(t.Context(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.workspace)})
		require.ErrorIs(t, err, f.patchErr)
	})
}

func TestDependenciesPhase(t *testing.T) {
	t.Parallel()

	t.Run("waits for the Workspace plan", func(t *testing.T) {
		t.Parallel()

		phase, err := NewDependenciesPhase()(NewDependenciesPhaseParams{})
		require.NoError(t, err)

		observed, err := phase.Observe(newPhaseTestState(t, newPhaseTestWorkspace()))
		require.NoError(t, err)
		assert.False(t, observed.IsHealthy())
		assert.Equal(t, reconcilex.ReasonBlocked, observed.Reason())
	})

	t.Run("labels nothing when the Workspace reads no user Secret", func(t *testing.T) {
		t.Parallel()

		phase, err := NewDependenciesPhase()(NewDependenciesPhaseParams{})
		require.NoError(t, err)

		observed, err := phase.Act(newPhaseTestState(t, newPhaseTestWorkspace()))
		require.NoError(t, err)
		assert.True(t, observed.IsZero(), "Act keeps the observed condition")
	})
}
