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

package hotmountpods_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/hotmountpods"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

func TestHotMountPods(t *testing.T) {
	t.Parallel()

	const testNamespace = "default"

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	ws := &workspacesv1alpha1.Workspace{Name: "ws-1", Namespace: testNamespace, UID: "ws-1-uid"}
	helper := &corev1.Pod{
		Name:      "ws-1-helper",
		Namespace: testNamespace,
		UID:       "helper-uid",
		Labels: map[string]string{
			workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name,
			hotmountpods.HelperLabel:                   hotmountpods.LabelValue,
		},
	}
	cleanup := &corev1.Pod{
		Name:      "ws-1-helper-clean",
		Namespace: testNamespace,
		UID:       "cleanup-uid",
		Labels: map[string]string{
			workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name,
			hotmountpods.CleanupLabel:                  hotmountpods.LabelValue,
		},
	}
	other := &corev1.Pod{
		Name:      "ws-2-helper",
		Namespace: testNamespace,
		Labels: map[string]string{
			workspacesv1alpha1.WorkspaceManagedByLabel: "ws-2",
			hotmountpods.HelperLabel:                   hotmountpods.LabelValue,
		},
	}

	var seenUID types.UID

	kubeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(helper, cleanup, other).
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
	session := reconcilex.NewSession(t.Context(), reconcilex.NewKube(kubeClient, reconcilex.WithScheme(scheme)))

	cachedHelpers, err := hotmountpods.FindManyHelpersOf(session, ws)
	require.NoError(t, err)
	require.Len(t, cachedHelpers, 1)
	assert.Equal(t, helper.Name, cachedHelpers[0].Name)

	cachedCleanups, err := hotmountpods.FindManyCleanupsOf(session, ws)
	require.NoError(t, err)
	require.Len(t, cachedCleanups, 1)
	assert.Equal(t, cleanup.Name, cachedCleanups[0].Name)

	helpers, err := hotmountpods.FindManyHelpersLiveOf(session, ws)
	require.NoError(t, err)
	require.Len(t, helpers, 1)
	assert.Equal(t, helper.Name, helpers[0].Name)

	cleanups, err := hotmountpods.FindManyCleanupsLiveOf(session, ws)
	require.NoError(t, err)
	require.Len(t, cleanups, 1)
	assert.Equal(t, cleanup.Name, cleanups[0].Name)

	gotCleanup, err := hotmountpods.FindOneCleanupLive(session, testNamespace, cleanup.Name)
	require.NoError(t, err)
	require.NotNil(t, gotCleanup)
	assert.Equal(t, cleanup.UID, gotCleanup.UID)

	missingCleanup, err := hotmountpods.FindOneCleanupLive(session, testNamespace, "missing-clean")
	require.NoError(t, err)
	assert.Nil(t, missingCleanup)

	created := &corev1.Pod{
		Name:      "ws-1-helper-new",
		Namespace: testNamespace,
		Labels: map[string]string{
			workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name,
			hotmountpods.HelperLabel:                   hotmountpods.LabelValue,
		},
	}
	require.NoError(t, hotmountpods.Create(session, ws, created))
	assert.True(t, metav1.IsControlledBy(created, ws))

	require.NoError(t, hotmountpods.Delete(session, helper))
	assert.Equal(t, helper.UID, seenUID)
	require.NoError(t, hotmountpods.Delete(session, helper))
}
