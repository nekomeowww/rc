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
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/volumesnapshots"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	testVolSnapWorkspace = "dev-ws"
	testVolSnapNamespace = "tenant-a"
)

func TestVolumeSnapshotsLifecycle(t *testing.T) {
	t.Parallel()

	scheme := k8stest.NewScheme(t)
	ws := &workspacesv1alpha1.Workspace{
		Name:      testVolSnapWorkspace,
		Namespace: testVolSnapNamespace,
		UID:       types.UID("ws-uid-1"),
	}

	cli := k8stest.NewFakeClient(t, ws)
	session := reconcilex.NewSession(t.Context(), reconcilex.NewKube(cli, reconcilex.WithLiveReader(cli), reconcilex.WithScheme(scheme)))

	t0 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	suspended1 := metav1.NewTime(t0)
	snap1 := volumesnapshots.New(
		ws,
		volumesnapshots.BuildName(ws.Name, t0, 0),
		"ws-home",
		volumesnapshots.WithHomeUID(types.UID("pvc-1")),
		volumesnapshots.WithSuspendedAt(&suspended1),
		volumesnapshots.WithSnapshotClassName("csi-snapclass"),
	)
	snap1.SetCreationTimestamp(metav1.NewTime(t0))
	require.NoError(t, volumesnapshots.CreateOwned(session, ws, snap1))

	t1 := t0.Add(time.Minute)
	suspended2 := metav1.NewTime(t1)
	snap2 := volumesnapshots.New(
		ws,
		volumesnapshots.BuildName(ws.Name, t1, 0),
		"ws-home",
		volumesnapshots.WithHomeUID(types.UID("pvc-2")),
		volumesnapshots.WithSuspendedAt(&suspended2),
		volumesnapshots.WithSnapshotClassName("csi-snapclass"),
	)
	snap2.SetCreationTimestamp(metav1.NewTime(t1))
	require.NoError(t, volumesnapshots.CreateOwned(session, ws, snap2))

	t2 := t1.Add(time.Minute)
	suspended3 := metav1.NewTime(t2)
	snap3 := volumesnapshots.New(
		ws,
		volumesnapshots.BuildName(ws.Name, t2, 0),
		"ws-home",
		volumesnapshots.WithHomeUID(types.UID("pvc-3")),
		volumesnapshots.WithSuspendedAt(&suspended3),
		volumesnapshots.WithSnapshotClassName("csi-snapclass"),
	)
	snap3.SetCreationTimestamp(metav1.NewTime(t2))
	require.NoError(t, volumesnapshots.CreateOwned(session, ws, snap3))

	for _, s := range []*unstructured.Unstructured{snap1, snap2, snap3} {
		require.NoError(t, unstructured.SetNestedField(s.Object, true, "status", "readyToUse"))
		require.NoError(t, cli.Update(t.Context(), s))
	}

	owned, err := volumesnapshots.ListOwnedLive(session, ws)
	require.NoError(t, err)
	require.Len(t, owned, 3)

	found := volumesnapshots.FindForArchiveCycle(owned, types.UID("pvc-2"), 1, &suspended2)
	require.NotNil(t, found)
	assert.Equal(t, snap2.GetName(), found.GetName())
	assert.True(t, volumesnapshots.IsReadyToUse(found))

	// Prune keeping latest 2 while preserving snap1 (oldest) -> retains exact keepLatest=2 (snap1 + snap3).
	require.NoError(t, volumesnapshots.PruneOldReady(session, owned, 2, snap1.GetName()))

	remaining, err := volumesnapshots.ListOwnedLive(session, ws)
	require.NoError(t, err)
	require.Len(t, remaining, 2)
	assert.ElementsMatch(t, []string{snap1.GetName(), snap3.GetName()}, []string{remaining[0].GetName(), remaining[1].GetName()})

	// DeleteAllOwned cleans up all remaining owned snapshots.
	_, err = volumesnapshots.DeleteAllOwned(session, ws)
	require.NoError(t, err)

	afterDelete, err := volumesnapshots.ListOwnedLive(session, ws)
	require.NoError(t, err)
	assert.Empty(t, afterDelete)
}

func TestListOwnedLiveIgnoresMissingCRD(t *testing.T) {
	t.Parallel()

	scheme := k8stest.NewScheme(t)
	ws := &workspacesv1alpha1.Workspace{
		Name:      testVolSnapWorkspace,
		Namespace: testVolSnapNamespace,
		UID:       types.UID("ws-uid-1"),
	}

	cli := k8stest.NewFakeClientBuilder(t, ws).WithInterceptorFuncs(interceptor.Funcs{
		List: func(_ context.Context, _ client.WithWatch, _ client.ObjectList, _ ...client.ListOption) error {
			return &meta.NoKindMatchError{
				GroupKind:        volumesnapshots.GVK.GroupKind(),
				SearchedVersions: []string{volumesnapshots.GVK.Version},
			}
		},
	}).Build()

	session := reconcilex.NewSession(t.Context(), reconcilex.NewKube(cli, reconcilex.WithLiveReader(cli), reconcilex.WithScheme(scheme)))

	snaps, err := volumesnapshots.ListOwnedLive(session, ws)
	require.NoError(t, err)
	assert.Empty(t, snaps)

	done, err := volumesnapshots.DeleteAllOwned(session, ws)
	require.NoError(t, err)
	assert.True(t, done)
}

func TestFindForArchiveCycleMatchesNilSuspendedAtOnlyInSameGeneration(t *testing.T) {
	t.Parallel()

	ws := &workspacesv1alpha1.Workspace{
		Name:      testVolSnapWorkspace,
		Namespace: testVolSnapNamespace,
		UID:       types.UID("ws-uid-1"),
	}

	t0 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	snap := volumesnapshots.New(
		ws,
		volumesnapshots.BuildName(ws.Name, t0, 0),
		"ws-home",
		volumesnapshots.WithHomeUID(types.UID("pvc-1")),
		volumesnapshots.WithGeneration(2),
	)
	snap.SetCreationTimestamp(metav1.NewTime(t0))

	laterSuspended := metav1.NewTime(t0.Add(2 * time.Second))
	found := volumesnapshots.FindForArchiveCycle([]unstructured.Unstructured{*snap}, types.UID("pvc-1"), 2, &laterSuspended)
	require.NotNil(t, found, "snapshot created before Status.SuspendedAt was stamped must match within the same generation")
	assert.Equal(t, snap.GetName(), found.GetName())

	stale := volumesnapshots.FindForArchiveCycle([]unstructured.Unstructured{*snap}, types.UID("pvc-1"), 4, &laterSuspended)
	assert.Nil(t, stale, "snapshot from an earlier suspend generation must not be reused after a wake and re-suspend")
}

func TestResolveSourceMode(t *testing.T) {
	t.Parallel()

	ws := &workspacesv1alpha1.Workspace{
		Name:      testVolSnapWorkspace,
		Namespace: testVolSnapNamespace,
		UID:       "owner",
	}
	snap := volumesnapshots.New(ws, "home-snap", "home")
	snap.SetUID("snapshot")
	snap.SetOwnerReferences([]metav1.OwnerReference{
		*metav1.NewControllerRef(ws, workspacesv1alpha1.GroupVersion.WithKind("Workspace")),
	})
	require.NoError(t, unstructured.SetNestedField(snap.Object, true, "status", "readyToUse"))
	require.NoError(t, unstructured.SetNestedField(snap.Object, "content", "status", "boundVolumeSnapshotContentName"))

	content := new(unstructured.Unstructured)
	content.SetGroupVersionKind(volumesnapshots.GVK.GroupVersion().WithKind("VolumeSnapshotContent"))
	content.SetName("content")
	require.NoError(t, unstructured.SetNestedMap(content.Object, map[string]any{
		"name":      snap.GetName(),
		"namespace": ws.Namespace,
		"uid":       string(snap.GetUID()),
	}, "spec", "volumeSnapshotRef"))
	require.NoError(t, unstructured.SetNestedField(content.Object, "Block", "spec", "sourceVolumeMode"))
	cli := k8stest.NewFakeClient(t, ws, snap, content)
	session := reconcilex.NewSession(t.Context(), reconcilex.NewKube(cli, reconcilex.WithLiveReader(cli)))
	mode, err := volumesnapshots.ResolveSourceMode(session, ws, snap.GetName())
	require.NoError(t, err)
	assert.Equal(t, corev1.PersistentVolumeBlock, mode)

	require.NoError(t, cli.Get(t.Context(), client.ObjectKeyFromObject(content), content))
	require.NoError(t, unstructured.SetNestedField(content.Object, "previous", "spec", "volumeSnapshotRef", "uid"))
	require.NoError(t, cli.Update(t.Context(), content))

	_, err = volumesnapshots.ResolveSourceMode(session, ws, snap.GetName())
	require.ErrorContains(t, err, "binding does not match")
}
