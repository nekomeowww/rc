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

package runtimepods_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/runtimepods"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

func newTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()

	s := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(s))
	require.NoError(t, workspacesv1alpha1.AddToScheme(s))

	return s
}

func TestRuntimePods(t *testing.T) {
	t.Parallel()

	const (
		testNamespace = "default"
		adoptedPod    = "adopted-pod"
		createWSName  = "ws-create"
	)

	t.Run("reads live and cached Pods and returns nil on NotFound", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)
		ws := &workspacesv1alpha1.Workspace{
			Name:      "ws-1",
			Namespace: testNamespace,
			UID:       "ws-1-uid",
			Status:    workspacesv1alpha1.WorkspaceStatus{RuntimePodName: adoptedPod},
		}
		cachedPod := &corev1.Pod{
			Name:        adoptedPod,
			Namespace:   "default",
			UID:         "uid-1",
			Annotations: map[string]string{workspacesv1alpha1.WorkspaceTopologyAnnotation: "cached-topo"},
		}
		livePod := &corev1.Pod{
			Name:        adoptedPod,
			Namespace:   "default",
			UID:         "uid-1",
			Annotations: map[string]string{workspacesv1alpha1.WorkspaceTopologyAnnotation: "live-topo"},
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

		cachedClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cachedPod).Build()
		liveClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(livePod).Build()
		session := reconcilex.NewSession(t.Context(), reconcilex.NewKube(cachedClient, reconcilex.WithLiveReader(liveClient)))

		assert.Equal(t, types.NamespacedName{Namespace: testNamespace, Name: adoptedPod}, runtimepods.KeyOf(ws))

		gotCached, err := runtimepods.FindOneOf(session, ws)
		require.NoError(t, err)
		require.NotNil(t, gotCached)
		assert.Equal(t, "cached-topo", runtimepods.Topology(gotCached))
		assert.False(t, runtimepods.IsOwnedBy(gotCached, ws))

		gotLive, err := runtimepods.FindOneLiveOf(session, ws)
		require.NoError(t, err)
		require.NotNil(t, gotLive)
		assert.Equal(t, "live-topo", runtimepods.Topology(gotLive))
		assert.True(t, runtimepods.IsOwnedBy(gotLive, ws))

		missingWS := &workspacesv1alpha1.Workspace{Name: "missing", Namespace: testNamespace}
		missingCached, err := runtimepods.FindOneOf(session, missingWS)
		require.NoError(t, err)
		assert.Nil(t, missingCached)

		missingLive, err := runtimepods.FindOneLiveOf(session, missingWS)
		require.NoError(t, err)
		assert.Nil(t, missingLive)
	})

	t.Run("Create sets controller owner and returns AlreadyExists errors", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
		session := reconcilex.NewSession(t.Context(), reconcilex.NewKube(kubeClient, reconcilex.WithScheme(scheme)))
		ws := &workspacesv1alpha1.Workspace{Name: createWSName, Namespace: testNamespace, UID: "ws-create-uid"}
		pod := &corev1.Pod{Name: createWSName, Namespace: testNamespace}

		require.NoError(t, runtimepods.Create(session, ws, pod))
		assert.True(t, runtimepods.IsOwnedBy(pod, ws))

		err := runtimepods.Create(session, ws, &corev1.Pod{Name: createWSName, Namespace: testNamespace})
		require.Error(t, err)
		assert.True(t, apierrors.IsAlreadyExists(err))
	})

	t.Run("Delete passes UID precondition and ignores NotFound", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)
		pod := &corev1.Pod{Name: "ws-del", Namespace: testNamespace, UID: "uid-a"}

		var seenUID types.UID

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(pod).
			WithInterceptorFuncs(interceptor.Funcs{
				Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					var delOpts client.DeleteOptions
					for _, opt := range opts {
						opt.ApplyToDelete(&delOpts)
					}

					if delOpts.Preconditions != nil && delOpts.Preconditions.UID != nil {
						seenUID = *delOpts.Preconditions.UID
					}

					return c.Delete(ctx, obj, opts...)
				},
			}).
			Build()
		session := reconcilex.NewSession(t.Context(), reconcilex.NewKube(kubeClient))

		require.NoError(t, runtimepods.Delete(session, nil))
		require.NoError(t, runtimepods.Delete(session, pod))
		assert.Equal(t, pod.UID, seenUID)
		require.NoError(t, runtimepods.Delete(session, pod))
	})

	t.Run("Patch and PatchWithOptimisticLock persist Pod mutations", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)
		pod := &corev1.Pod{
			Name:      "ws-patch",
			Namespace: testNamespace,
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pod).Build()
		session := reconcilex.NewSession(t.Context(), reconcilex.NewKube(kubeClient))

		stored := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(t.Context(), client.ObjectKeyFromObject(pod), stored))

		before := stored.DeepCopy()
		stored.Annotations = map[string]string{workspacesv1alpha1.WorkspaceTopologyAnnotation: "topo-1"}
		require.NoError(t, runtimepods.Patch(session, before, stored))

		beforeMeta := stored.DeepCopy()
		stored.Labels = map[string]string{"app": "workspace"}
		require.NoError(t, runtimepods.PatchWithOptimisticLock(session, beforeMeta, stored))

		reloaded := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(t.Context(), client.ObjectKeyFromObject(pod), reloaded))
		assert.Equal(t, "topo-1", runtimepods.Topology(reloaded))
		assert.Equal(t, "workspace", reloaded.Labels["app"])
	})
}
