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

package archiveartifacts_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/archiveartifacts"
)

const (
	testNamespace   = "default"
	testPushJobName = "ws-arch-push"
)

func newTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()

	s := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(s))
	require.NoError(t, batchv1.AddToScheme(s))
	require.NoError(t, workspacesv1alpha1.AddToScheme(s))

	return s
}

func TestArchiveArtifacts(t *testing.T) {
	t.Parallel()

	baseWS := &workspacesv1alpha1.Workspace{
		Name:      "ws-arch",
		Namespace: testNamespace,
		UID:       "ws-arch-uid",
	}

	t.Run("creates and deletes owned Job with UID precondition and background propagation", func(t *testing.T) {
		t.Parallel()

		ws := baseWS.DeepCopy()
		scheme := newTestScheme(t)

		var (
			gotUID         types.UID
			gotPropagation metav1.DeletionPropagation
		)

		cl := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(ws).
			WithInterceptorFuncs(interceptor.Funcs{
				Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					var delOpts client.DeleteOptions
					for _, opt := range opts {
						opt.ApplyToDelete(&delOpts)
					}

					if delOpts.Preconditions != nil && delOpts.Preconditions.UID != nil {
						gotUID = *delOpts.Preconditions.UID
					}

					if delOpts.PropagationPolicy != nil {
						gotPropagation = *delOpts.PropagationPolicy
					}

					return c.Delete(ctx, obj, opts...)
				},
			}).
			Build()

		job := &batchv1.Job{
			Name:      testPushJobName,
			Namespace: testNamespace,
			UID:       "job-uid-1",
		}
		require.NoError(t, archiveartifacts.CreateOwned(context.Background(), cl, ws, job, "archive push Job"))
		assert.True(t, metav1.IsControlledBy(job, ws))

		// Idempotent re-create ignores AlreadyExists.
		require.NoError(t, archiveartifacts.CreateOwned(context.Background(), cl, ws, &batchv1.Job{Name: testPushJobName, Namespace: testNamespace}, "archive push Job"))

		key := client.ObjectKey{Namespace: testNamespace, Name: testPushJobName}

		removed, err := archiveartifacts.DeleteOwnedLive[batchv1.Job](context.Background(), cl, cl, ws, key, "archive push Job")
		require.NoError(t, err)
		assert.False(t, removed)
		assert.Equal(t, types.UID("job-uid-1"), gotUID)
		assert.Equal(t, metav1.DeletePropagationBackground, gotPropagation)

		removed, err = archiveartifacts.DeleteOwnedLive[batchv1.Job](context.Background(), cl, cl, ws, key, "archive push Job")
		require.NoError(t, err)
		assert.True(t, removed)
	})

	t.Run("foreign object errors normally but does not block Workspace deletion", func(t *testing.T) {
		t.Parallel()

		ws := baseWS.DeepCopy()
		scheme := newTestScheme(t)
		foreign := &corev1.Pod{Name: "ws-arch-hold", Namespace: testNamespace}
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, foreign).Build()

		key := client.ObjectKeyFromObject(foreign)
		_, err := archiveartifacts.DeleteOwnedLive[corev1.Pod](context.Background(), cl, cl, ws, key, "archive hold Pod")
		require.Error(t, err)

		now := metav1.Now()
		ws.DeletionTimestamp = &now
		removed, err := archiveartifacts.DeleteOwnedLive[corev1.Pod](context.Background(), cl, cl, ws, key, "archive hold Pod")
		require.NoError(t, err)
		assert.True(t, removed)
	})

	t.Run("finds terminated Job Pod status", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)
		job := &batchv1.Job{Name: testPushJobName, Namespace: testNamespace}
		pod := &corev1.Pod{
			Name:      "ws-arch-push-pod",
			Namespace: testNamespace,
			Labels:    map[string]string{"job-name": job.Name},
			Status: corev1.PodStatus{
				ContainerStatuses: []corev1.ContainerStatus{
					{
						State: corev1.ContainerState{
							Terminated: &corev1.ContainerStateTerminated{
								ExitCode: 0,
								Message:  "snap-abc",
							},
						},
					},
				},
			},
		}
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(job, pod).Build()

		term, err := archiveartifacts.FindJobTerminatedStatusLive(context.Background(), cl, job, func(s *corev1.ContainerStateTerminated) bool {
			return s.ExitCode == 0
		})
		require.NoError(t, err)
		require.NotNil(t, term)
		assert.Equal(t, "snap-abc", term.Message)
	})

	// ROOT CAUSE:
	//
	// DeleteSecret deleted the archive credentials Secret by its deterministic
	// name, with no owner check and no UID precondition, so a Secret of that
	// name that another controller made was deleted too.
	//
	// The delete now reads the Secret live, leaves a foreign one alone, and
	// deletes an owned one with its UID as a precondition.
	t.Run("leaves a foreign same-name creds Secret alone", func(t *testing.T) {
		t.Parallel()

		ws := baseWS.DeepCopy()
		foreign := &corev1.Secret{Name: "ws-arch-creds", Namespace: testNamespace, UID: "foreign-secret-uid"}
		cl := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(ws, foreign).Build()
		key := client.ObjectKeyFromObject(foreign)

		require.NoError(t, archiveartifacts.DeleteOwnedSecretLive(context.Background(), cl, cl, ws, key.Name))

		require.NoError(t, cl.Get(context.Background(), key, new(corev1.Secret)), "the foreign Secret survives")
	})

	t.Run("deletes the owned creds Secret by its UID", func(t *testing.T) {
		t.Parallel()

		ws := baseWS.DeepCopy()
		owned := &corev1.Secret{
			Name:      "ws-arch-creds",
			Namespace: testNamespace,
			UID:       "owned-secret-uid",
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       "Workspace",
					Name:       ws.Name,
					UID:        ws.UID,
					Controller: new(true),
				},
			},
		}

		var gotUID types.UID

		cl := fake.NewClientBuilder().
			WithScheme(newTestScheme(t)).
			WithObjects(ws, owned).
			WithInterceptorFuncs(interceptor.Funcs{
				Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					deleteOptions := new(client.DeleteOptions).ApplyOptions(opts)
					if deleteOptions.Preconditions != nil && deleteOptions.Preconditions.UID != nil {
						gotUID = *deleteOptions.Preconditions.UID
					}

					return c.Delete(ctx, obj, opts...)
				},
			}).
			Build()
		key := client.ObjectKeyFromObject(owned)

		require.NoError(t, archiveartifacts.DeleteOwnedSecretLive(context.Background(), cl, cl, ws, key.Name))
		require.NoError(t, archiveartifacts.DeleteOwnedSecretLive(context.Background(), cl, cl, ws, key.Name), "a missing Secret is not an error")

		err := cl.Get(context.Background(), key, new(corev1.Secret))
		assert.True(t, apierrors.IsNotFound(err), "the owned Secret is deleted")
		assert.Equal(t, owned.UID, gotUID)
	})
}
