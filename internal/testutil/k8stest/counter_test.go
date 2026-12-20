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

package k8stest_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
)

func TestCallCounter(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	ws := &workspacesv1alpha1.Workspace{
		Name:      "budget-ws",
		Namespace: "default",
	}

	counter := k8stest.NewCallCounter()
	cli := counter.Wrap(k8stest.NewFakeClient(t, ws))

	got := new(workspacesv1alpha1.Workspace)
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(ws), got))
	require.NoError(t, cli.List(ctx, new(workspacesv1alpha1.WorkspaceList)))

	cm := &corev1.ConfigMap{
		Name:      "cm",
		Namespace: "default",
	}
	require.NoError(t, cli.Create(ctx, cm))

	before := got.DeepCopy()
	got.Status.ObservedGeneration = 2
	require.NoError(t, cli.Status().Patch(ctx, got, client.MergeFrom(before)))
	require.NoError(t, cli.Status().Update(ctx, got))
	require.NoError(t, cli.Delete(ctx, cm))

	snap := counter.Snapshot()
	assert.Equal(t, int64(1), snap.Gets)
	assert.Equal(t, int64(1), snap.Lists)
	assert.Equal(t, int64(2), snap.Reads())
	assert.Equal(t, int64(1), snap.Creates)
	assert.Equal(t, int64(1), snap.Deletes)
	assert.Equal(t, int64(2), snap.ObjectWrites())
	assert.Equal(t, int64(1), snap.StatusPatches)
	assert.Equal(t, int64(1), snap.StatusUpdates)
	assert.Equal(t, int64(2), snap.StatusWrites())

	counter.Reset()
	assert.Equal(t, k8stest.CallCounts{}, counter.Snapshot())
}
