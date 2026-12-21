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

package volumesnapshots_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/volumesnapshots"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

func TestVolumeSnapshotsLifecycle(t *testing.T) {
	t.Parallel()

	scheme := k8stest.NewScheme(t)
	ws := &workspacesv1alpha1.Workspace{
		Name:      "dev-ws",
		Namespace: "tenant-a",
		UID:       types.UID("ws-uid-1"),
	}

	cli := k8stest.NewFakeClient(t, ws)
	session := reconcilex.NewSession(t.Context(), reconcilex.NewKube(cli, reconcilex.WithLiveReader(cli), reconcilex.WithScheme(scheme)))

	t0 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	suspended1 := metav1.NewTime(t0)
	snap1 := volumesnapshots.New(ws, volumesnapshots.SnapshotName(ws.Name, t0), "ws-home", types.UID("pvc-1"), &suspended1, "ebs-csi-snapclass")
	snap1.SetCreationTimestamp(metav1.NewTime(t0))
	require.NoError(t, volumesnapshots.CreateOwned(session, ws, snap1))

	t1 := t0.Add(time.Minute)
	suspended2 := metav1.NewTime(t1)
	snap2 := volumesnapshots.New(ws, volumesnapshots.SnapshotName(ws.Name, t1), "ws-home", types.UID("pvc-2"), &suspended2, "ebs-csi-snapclass")
	snap2.SetCreationTimestamp(metav1.NewTime(t1))
	require.NoError(t, volumesnapshots.CreateOwned(session, ws, snap2))

	t2 := t1.Add(time.Minute)
	suspended3 := metav1.NewTime(t2)
	snap3 := volumesnapshots.New(ws, volumesnapshots.SnapshotName(ws.Name, t2), "ws-home", types.UID("pvc-3"), &suspended3, "ebs-csi-snapclass")
	snap3.SetCreationTimestamp(metav1.NewTime(t2))
	require.NoError(t, volumesnapshots.CreateOwned(session, ws, snap3))

	// Mark all three snapshots readyToUse=true.
	for _, s := range []*unstructured.Unstructured{snap1, snap2, snap3} {
		require.NoError(t, unstructured.SetNestedField(s.Object, true, "status", "readyToUse"))
		require.NoError(t, cli.Update(t.Context(), s))
	}

	owned, err := volumesnapshots.ListOwnedLive(session, ws)
	require.NoError(t, err)
	require.Len(t, owned, 3)

	found := volumesnapshots.FindForArchiveCycle(owned, types.UID("pvc-2"), &suspended2)
	require.NotNil(t, found)
	assert.Equal(t, snap2.GetName(), found.GetName())
	assert.True(t, volumesnapshots.IsReadyToUse(found))

	// Prune keeping latest 2 while preserving snap3 -> snap1 should be deleted.
	require.NoError(t, volumesnapshots.PruneOldReady(session, ws, owned, 2, snap3.GetName()))

	remaining, err := volumesnapshots.ListOwnedLive(session, ws)
	require.NoError(t, err)
	require.Len(t, remaining, 2)
	names := []string{remaining[0].GetName(), remaining[1].GetName()}
	assert.ElementsMatch(t, []string{snap2.GetName(), snap3.GetName()}, names)

	// DeleteAllOwned cleans up all remaining owned snapshots.
	_, err = volumesnapshots.DeleteAllOwned(session, ws)
	require.NoError(t, err)

	afterDelete, err := volumesnapshots.ListOwnedLive(session, ws)
	require.NoError(t, err)
	assert.Empty(t, afterDelete)
}
