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

package workspace

import (
	"slices"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	testingclock "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/models/carrierpods"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	testHotNode  = "node-a"
	testHotImage = "registry.example.com/rc-kube:test"
	testHotHold  = "example.com/held-by-rc-node"
)

// hotMountFixture is a Workspace with a running runtime Pod on one fake
// client that serves as cache and API server. Tests play kubelet and rc-node
// by writing carrier phases and runtime Pod conditions.
type hotMountFixture struct {
	t       *testing.T
	client  client.WithWatch
	kube    *reconcilex.Kube
	mounter *HotMounter
	ws      *workspacesv1alpha1.Workspace
	podKey  client.ObjectKey
}

func newHotMountFixture(t *testing.T, claims ...*corev1.PersistentVolumeClaim) *hotMountFixture {
	t.Helper()

	scheme := workspacetest.NewScheme(t)
	ws := &workspacesv1alpha1.Workspace{
		Name:      "hot-ws",
		Namespace: testObjNamespace,
		UID:       types.UID("hot-ws-uid"),
	}
	runtimePod := &corev1.Pod{
		Name:      ws.Name,
		Namespace: ws.Namespace,
		UID:       types.UID("runtime-uid"),
		OwnerReferences: []metav1.OwnerReference{
			*metav1.NewControllerRef(ws, workspacesv1alpha1.GroupVersion.WithKind("Workspace")),
		},
		Spec: corev1.PodSpec{NodeName: testHotNode},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
		},
	}

	objects := make([]client.Object, 0, 2+len(claims))
	objects = append(objects, ws, runtimePod)

	for _, claim := range claims {
		objects = append(objects, claim)
	}

	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&corev1.Pod{}).WithObjects(objects...).Build()
	clk := testingclock.NewFakePassiveClock(time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC))

	return &hotMountFixture{
		t:       t,
		client:  kubeClient,
		kube:    reconcilex.NewKube(kubeClient, reconcilex.WithScheme(scheme)),
		mounter: NewHotMounter(clk, nil),
		ws:      ws,
		podKey:  client.ObjectKeyFromObject(runtimePod),
	}
}

func testClaim(name string, mode corev1.PersistentVolumeAccessMode) *corev1.PersistentVolumeClaim {
	return &corev1.PersistentVolumeClaim{
		Name:      name,
		Namespace: testObjNamespace,
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{mode},
		},
	}
}

func testHotMount(name string) workspaceobj.HotWorktreeMount {
	return workspaceobj.HotWorktreeMount{
		Name:      name,
		Worktree:  name,
		Path:      name,
		ClaimName: name,
	}
}

func (f *hotMountFixture) runtimePod() *corev1.Pod {
	f.t.Helper()

	pod := new(corev1.Pod)
	require.NoError(f.t, f.client.Get(f.t.Context(), f.podKey, pod))

	return pod
}

func (f *hotMountFixture) desired() hotmount.Desired {
	f.t.Helper()

	desired, err := hotmount.Decode(f.runtimePod().Annotations[hotmount.DesiredAnnotation])
	require.NoError(f.t, err)

	return desired
}

// sync runs one Sync in a new pass and returns its blocker, or nil.
func (f *hotMountFixture) sync(planned []workspaceobj.HotWorktreeMount, active bool) *conditions.BlockedError {
	f.t.Helper()

	pass, err := reconcilex.NewPass(f.t.Context(), f.kube, f.ws)
	require.NoError(f.t, err)

	err = f.mounter.Sync(f.t.Context(), passChildren{pass}, f.client, HotMountTarget{
		Workspace:    f.ws,
		RuntimePod:   f.runtimePod(),
		Planned:      planned,
		Active:       active,
		CarrierImage: testHotImage,
	})
	if err == nil {
		return nil
	}

	blocked, ok := conditions.AsBlockedError(err)
	require.True(f.t, ok, "unexpected error: %v", err)

	return blocked
}

func (f *hotMountFixture) carriers() []corev1.Pod {
	f.t.Helper()

	list := new(corev1.PodList)
	require.NoError(f.t, f.client.List(f.t.Context(), list, carrierpods.Of(f.ws)...))

	return list.Items
}

func (f *hotMountFixture) carrier(claims ...string) *corev1.Pod {
	f.t.Helper()

	pod := new(corev1.Pod)
	require.NoError(f.t, f.client.Get(f.t.Context(), client.ObjectKey{Namespace: f.ws.Namespace, Name: workspaceobj.HotMountCarrierName(f.ws.Name, claims)}, pod))

	return pod
}

// startCarriers plays kubelet: every carrier runs. hold adds a finalizer, so
// a deleted carrier stays until the test releases it, as rc-node would.
func (f *hotMountFixture) startCarriers(hold bool) {
	f.t.Helper()

	for _, carrier := range f.carriers() {
		if hold && !slices.Contains(carrier.Finalizers, testHotHold) {
			carrier.Finalizers = append(carrier.Finalizers, testHotHold)
			require.NoError(f.t, f.client.Update(f.t.Context(), &carrier))
		}

		carrier.Status.Phase = corev1.PodRunning
		require.NoError(f.t, f.client.Status().Update(f.t.Context(), &carrier))
	}
}

// releaseCarriers plays rc-node writing the release files: held carriers
// that are being deleted go away.
func (f *hotMountFixture) releaseCarriers() {
	f.t.Helper()

	for _, carrier := range f.carriers() {
		if carrier.DeletionTimestamp.IsZero() {
			continue
		}

		carrier.Finalizers = nil
		require.NoError(f.t, f.client.Update(f.t.Context(), &carrier))
	}
}

// report plays rc-node: it writes the condition of the named mounts in the
// annotation with reason and message.
func (f *hotMountFixture) report(reason, message string, names ...string) {
	f.t.Helper()

	pod := f.runtimePod()
	desired, err := hotmount.Decode(pod.Annotations[hotmount.DesiredAnnotation])
	require.NoError(f.t, err)

	status := corev1.ConditionFalse
	if reason == hotmount.ReasonAttached {
		status = corev1.ConditionTrue
	}

	for _, mount := range desired.Mounts {
		if !slices.Contains(names, mount.Name) {
			continue
		}

		conditionType := corev1.PodConditionType(mount.ConditionType())
		pod.Status.Conditions = slices.DeleteFunc(pod.Status.Conditions, func(condition corev1.PodCondition) bool {
			return condition.Type == conditionType
		})
		pod.Status.Conditions = append(pod.Status.Conditions, corev1.PodCondition{
			Type:    conditionType,
			Status:  status,
			Reason:  reason,
			Message: message,
		})
	}

	require.NoError(f.t, f.client.Status().Update(f.t.Context(), pod))
}

func TestHotMounterSync(t *testing.T) {
	t.Parallel()

	t.Run("does nothing without hot mounts", func(t *testing.T) {
		t.Parallel()

		f := newHotMountFixture(t)
		assert.Nil(t, f.sync(nil, false))
		assert.Empty(t, f.carriers())
		assert.NotContains(t, f.runtimePod().Annotations, hotmount.DesiredAnnotation)
	})

	t.Run("attaches a mount through one carrier", func(t *testing.T) {
		t.Parallel()

		f := newHotMountFixture(t, testClaim("code", corev1.ReadWriteOnce))
		planned := []workspaceobj.HotWorktreeMount{testHotMount("code")}

		blocked := f.sync(planned, false)
		require.NotNil(t, blocked)
		assert.Equal(t, workspaceobj.ReasonMounting, blocked.Reason)
		assert.Contains(t, blocked.Message, "carrier")

		carrier := f.carrier("code")
		assert.True(t, metav1.IsControlledBy(carrier, f.ws))
		assert.True(t, carrierpods.Serves(carrier, f.runtimePod()))

		desired := f.desired()
		require.Len(t, desired.Mounts, 1)
		assert.Equal(t, carrier.Name, desired.Mounts[0].Carrier)
		assert.Equal(t, carrierpods.VolumeName("code"), desired.Mounts[0].Volume)
		assert.False(t, desired.Mounts[0].Detach)

		f.startCarriers(false)
		blocked = f.sync(planned, false)
		require.NotNil(t, blocked)
		assert.Equal(t, workspaceobj.ReasonMounting, blocked.Reason, "the mount waits for rc-node")

		f.report(hotmount.ReasonAttached, "", "code")
		assert.Nil(t, f.sync(planned, false))
		assert.Len(t, f.carriers(), 1)
	})

	t.Run("replaces the carrier make-before-break when a mount is added", func(t *testing.T) {
		t.Parallel()

		f := newHotMountFixture(t, testClaim("a", corev1.ReadWriteOnce), testClaim("b", corev1.ReadWriteMany))
		first := []workspaceobj.HotWorktreeMount{testHotMount("a")}
		both := []workspaceobj.HotWorktreeMount{testHotMount("a"), testHotMount("b")}

		require.NotNil(t, f.sync(first, false), "the carrier Pod is still starting")
		f.startCarriers(true)
		f.report(hotmount.ReasonAttached, "", "a")
		require.Nil(t, f.sync(first, false))

		blocked := f.sync(both, false)
		require.NotNil(t, blocked)
		assert.Equal(t, workspaceobj.ReasonMounting, blocked.Reason)

		replacement := f.carrier("a", "b")
		assert.Equal(t, []string{"a", "b"}, carrierpods.ClaimNames(replacement))
		assert.True(t, f.carrier("a").DeletionTimestamp.IsZero(), "the old carrier stays until the new one runs")

		desired := f.desired()
		require.Len(t, desired.Mounts, 2)

		for _, mount := range desired.Mounts {
			assert.Equal(t, replacement.Name, mount.Carrier, "every mount points at the current carrier")
		}

		f.startCarriers(true)
		f.report(hotmount.ReasonAttached, "", "b")
		assert.Nil(t, f.sync(both, false), "an old carrier that only holds kept claims does not block")
		assert.False(t, f.carrier("a").DeletionTimestamp.IsZero(), "the old carrier is deleted once the new one runs")
	})

	t.Run("gives a ReadWriteOncePod claim a dedicated carrier", func(t *testing.T) {
		t.Parallel()

		f := newHotMountFixture(t, testClaim("shared", corev1.ReadWriteOnce), testClaim("single", corev1.ReadWriteOncePod))
		planned := []workspaceobj.HotWorktreeMount{testHotMount("shared"), testHotMount("single")}

		require.NotNil(t, f.sync(planned, false), "the carrier Pod is still starting")

		assert.Len(t, f.carriers(), 2)
		assert.Equal(t, []string{"shared"}, carrierpods.ClaimNames(f.carrier("shared")))
		assert.Equal(t, []string{"single"}, carrierpods.ClaimNames(f.carrier("single")))

		desired := f.desired()
		require.Len(t, desired.Mounts, 2)
		assert.Equal(t, f.carrier("shared").Name, desired.Mounts[0].Carrier)
		assert.Equal(t, f.carrier("single").Name, desired.Mounts[1].Carrier)
	})

	t.Run("detaches a removed mount only while processes are idle", func(t *testing.T) {
		t.Parallel()

		f := newHotMountFixture(t, testClaim("code", corev1.ReadWriteOnce))
		planned := []workspaceobj.HotWorktreeMount{testHotMount("code")}

		require.NotNil(t, f.sync(planned, false), "the carrier Pod is still starting")
		f.startCarriers(true)
		f.report(hotmount.ReasonAttached, "", "code")
		require.Nil(t, f.sync(planned, false))

		blocked := f.sync(nil, true)
		require.NotNil(t, blocked)
		assert.Equal(t, workspaceobj.ReasonHotUnmountBlocked, blocked.Reason)
		assert.False(t, f.desired().Mounts[0].Detach, "an active Workspace keeps the mount")

		blocked = f.sync(nil, false)
		require.NotNil(t, blocked)
		assert.Equal(t, workspaceobj.ReasonUnmounting, blocked.Reason)
		assert.True(t, f.desired().Mounts[0].Detach)

		f.report(hotmount.ReasonBusy, "pid 42 holds a file", "code")
		blocked = f.sync(nil, true)
		require.NotNil(t, blocked)
		assert.Equal(t, workspaceobj.ReasonHotUnmountBlocked, blocked.Reason)
		assert.Contains(t, blocked.Message, "pid 42 holds a file")
		assert.True(t, f.desired().Mounts[0].Detach, "a requested detach is not taken back")

		f.report(hotmount.ReasonReleased, "", "code")
		blocked = f.sync(nil, false)
		require.NotNil(t, blocked)
		assert.Equal(t, workspaceobj.ReasonUnmounting, blocked.Reason, "the carrier still references the released claim")
		assert.Empty(t, f.desired().Mounts, "a released mount leaves the annotation")
		assert.False(t, f.carrier("code").DeletionTimestamp.IsZero(), "the carrier of a released claim is deleted")

		f.releaseCarriers()
		assert.Nil(t, f.sync(nil, false))
		assert.Empty(t, f.carriers())
	})

	// ROOT CAUSE:
	//
	// Sync returned any error from syncCarriers before it wrote the desired
	// annotation, so while a new carrier could not be created (no image, an
	// admission rejection) a removed mount was never marked Detach and stayed
	// mounted until an unrelated carrier was admitted.
	//
	// Sync now writes the annotation before it returns a carrier error.
	// rc-node waits for a carrier that does not run yet, so a mount never
	// moves to a carrier that is missing.
	t.Run("detaches a removed mount while a new carrier cannot be created", func(t *testing.T) {
		t.Parallel()

		f := newHotMountFixture(t, testClaim("old", corev1.ReadWriteOnce), testClaim("new", corev1.ReadWriteOnce))
		first := []workspaceobj.HotWorktreeMount{testHotMount("old")}

		require.NotNil(t, f.sync(first, false), "the carrier Pod is still starting")
		f.startCarriers(true)
		f.report(hotmount.ReasonAttached, "", "old")
		require.Nil(t, f.sync(first, false))

		pass, err := reconcilex.NewPass(t.Context(), f.kube, f.ws)
		require.NoError(t, err)

		err = f.mounter.Sync(t.Context(), passChildren{pass}, f.client, HotMountTarget{
			Workspace:  f.ws,
			RuntimePod: f.runtimePod(),
			Planned:    []workspaceobj.HotWorktreeMount{testHotMount("new")},
		})
		blocked, ok := conditions.AsBlockedError(err)
		require.True(t, ok, "unexpected error: %v", err)
		assert.Equal(t, workspaceobj.ReasonHotMountFailed, blocked.Reason, "the missing carrier image is reported")

		desired := f.desired()
		old, found := lo.Find(desired.Mounts, func(mount hotmount.Mount) bool { return mount.Name == "old" })
		require.True(t, found)
		assert.True(t, old.Detach, "the removed mount is detached without waiting for the new carrier")
		assert.True(t, f.carrier("old").DeletionTimestamp.IsZero(), "the carrier that holds the mount stays")
	})

	t.Run("replaces a changed mount after the old one is released", func(t *testing.T) {
		t.Parallel()

		f := newHotMountFixture(t, testClaim("code", corev1.ReadWriteOnce))
		before := []workspaceobj.HotWorktreeMount{testHotMount("code")}
		after := []workspaceobj.HotWorktreeMount{testHotMount("code")}
		after[0].ReadOnly = true

		require.NotNil(t, f.sync(before, false), "the mount is not attached yet")
		f.startCarriers(false)
		f.report(hotmount.ReasonAttached, "", "code")
		require.Nil(t, f.sync(before, false))

		blocked := f.sync(after, false)
		require.NotNil(t, blocked)
		require.Len(t, f.desired().Mounts, 1)
		assert.True(t, f.desired().Mounts[0].Detach, "the old mount detaches first")
		assert.False(t, f.desired().Mounts[0].ReadOnly)

		f.report(hotmount.ReasonReleased, "", "code")
		require.NotNil(t, f.sync(after, false), "the mount is not attached yet")
		require.Len(t, f.desired().Mounts, 1)
		assert.True(t, f.desired().Mounts[0].ReadOnly, "the changed mount replaces it")
		assert.False(t, f.desired().Mounts[0].Detach)
	})

	t.Run("reports a failed mount with the rc-node message", func(t *testing.T) {
		t.Parallel()

		f := newHotMountFixture(t, testClaim("code", corev1.ReadWriteOnce))
		planned := []workspaceobj.HotWorktreeMount{testHotMount("code")}

		require.NotNil(t, f.sync(planned, false), "the mount is not attached yet")
		f.startCarriers(false)
		f.report(hotmount.ReasonFailed, "path component code is a symlink", "code")

		blocked := f.sync(planned, false)
		require.NotNil(t, blocked)
		assert.Equal(t, workspaceobj.ReasonHotMountFailed, blocked.Reason)
		assert.Contains(t, blocked.Message, "path component code is a symlink")
	})

	t.Run("recreates an exited carrier", func(t *testing.T) {
		t.Parallel()

		f := newHotMountFixture(t, testClaim("code", corev1.ReadWriteOnce))
		planned := []workspaceobj.HotWorktreeMount{testHotMount("code")}

		require.NotNil(t, f.sync(planned, false), "the mount is not attached yet")

		carrier := f.carrier("code")
		carrier.Status.Phase = corev1.PodFailed
		require.NoError(t, f.client.Status().Update(t.Context(), carrier))

		blocked := f.sync(planned, false)
		require.NotNil(t, blocked)
		assert.Equal(t, workspaceobj.ReasonHotMountFailed, blocked.Reason)
		assert.Empty(t, f.carriers(), "the exited carrier is deleted")

		require.NotNil(t, f.sync(planned, false), "the mount is not attached yet")
		assert.Len(t, f.carriers(), 1, "the next pass creates a new carrier")
	})

	t.Run("refuses a carrier another owner controls", func(t *testing.T) {
		t.Parallel()

		f := newHotMountFixture(t, testClaim("code", corev1.ReadWriteOnce))
		foreign := carrierpods.New(f.ws, f.runtimePod(), carrierpods.Inputs{Name: "foreign", Claims: []string{"code"}, Image: testHotImage})
		require.NoError(t, f.client.Create(t.Context(), foreign))

		blocked := f.sync([]workspaceobj.HotWorktreeMount{testHotMount("code")}, false)
		require.NotNil(t, blocked)
		assert.Equal(t, workspaceobj.ReasonHotMountConflict, blocked.Reason)
	})

	t.Run("reads only the cache", func(t *testing.T) {
		t.Parallel()

		f := newHotMountFixture(t, testClaim("code", corev1.ReadWriteOnce))
		liveCounter := k8stest.NewCallCounter()
		f.kube = reconcilex.NewKube(f.client, reconcilex.WithLiveReader(liveCounter.Wrap(f.client)), reconcilex.WithScheme(f.client.Scheme()))

		require.NotNil(t, f.sync([]workspaceobj.HotWorktreeMount{testHotMount("code")}, false), "the mount is not attached yet")
		assert.Zero(t, liveCounter.Snapshot().Reads(), "Sync must read only from the informer cache")
	})
}

func TestHotMounterRemoveAll(t *testing.T) {
	t.Parallel()

	t.Run("deletes carriers and reports their absence from the live reader", func(t *testing.T) {
		t.Parallel()

		f := newHotMountFixture(t, testClaim("code", corev1.ReadWriteOnce))
		require.NotNil(t, f.sync([]workspaceobj.HotWorktreeMount{testHotMount("code")}, false), "the mount is not attached yet")
		f.startCarriers(true)

		// The cache shows no carrier; the live reader does.
		empty := fake.NewClientBuilder().WithScheme(f.client.Scheme()).WithObjects(f.ws).Build()
		liveCounter := k8stest.NewCallCounter()
		kube := reconcilex.NewKube(empty, reconcilex.WithLiveReader(liveCounter.Wrap(f.client)), reconcilex.WithScheme(f.client.Scheme()))
		pass, err := reconcilex.NewPass(t.Context(), kube, f.ws)
		require.NoError(t, err)

		removed, err := f.mounter.RemoveAll(t.Context(), livePassChildren{passChildren{pass}, f.client}, kube.LiveReader(), f.ws)
		require.NoError(t, err)
		assert.False(t, removed, "a carrier rc-node still holds keeps the Worktree reserved")
		assert.Positive(t, liveCounter.Snapshot().Reads())
		assert.False(t, f.carrier("code").DeletionTimestamp.IsZero())

		f.releaseCarriers()
		removed, err = f.mounter.RemoveAll(t.Context(), livePassChildren{passChildren{pass}, f.client}, kube.LiveReader(), f.ws)
		require.NoError(t, err)
		assert.True(t, removed)
	})
}

// livePassChildren deletes through the API server client, so RemoveAll can
// delete carriers that the empty test cache does not show.
type livePassChildren struct {
	passChildren

	live client.Client
}

func (c livePassChildren) Delete(child client.Object) error {
	return client.IgnoreNotFound(c.live.Delete(c.pass, child))
}
