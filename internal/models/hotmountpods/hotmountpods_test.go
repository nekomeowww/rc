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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/hotmountpods"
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

	kubeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(helper, cleanup, other).
		Build()

	cachedHelpers, err := hotmountpods.FindManyHelpersOf(t.Context(), kubeClient, ws)
	require.NoError(t, err)
	require.Len(t, cachedHelpers, 1)
	assert.Equal(t, helper.Name, cachedHelpers[0].Name)

	cachedCleanups, err := hotmountpods.FindManyCleanupsOf(t.Context(), kubeClient, ws)
	require.NoError(t, err)
	require.Len(t, cachedCleanups, 1)
	assert.Equal(t, cleanup.Name, cachedCleanups[0].Name)

	helpers, err := hotmountpods.FindManyHelpersLiveOf(t.Context(), kubeClient, ws)
	require.NoError(t, err)
	require.Len(t, helpers, 1)
	assert.Equal(t, helper.Name, helpers[0].Name)

	cleanups, err := hotmountpods.FindManyCleanupsLiveOf(t.Context(), kubeClient, ws)
	require.NoError(t, err)
	require.Len(t, cleanups, 1)
	assert.Equal(t, cleanup.Name, cleanups[0].Name)

	gotCleanup, err := hotmountpods.FindOneCleanupLive(t.Context(), kubeClient, testNamespace, cleanup.Name)
	require.NoError(t, err)
	require.NotNil(t, gotCleanup)
	assert.Equal(t, cleanup.UID, gotCleanup.UID)

	missingCleanup, err := hotmountpods.FindOneCleanupLive(t.Context(), kubeClient, testNamespace, "missing-clean")
	require.NoError(t, err)
	assert.Nil(t, missingCleanup)
}
