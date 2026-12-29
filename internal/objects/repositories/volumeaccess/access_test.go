package volumeaccess

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

const (
	testSourceName    = "source"
	testRepositoryUID = "repository"
)

func holder(name string, mode Mode) holdset.Holder {
	return holdset.Holder{Kind: "Test", Name: name, UID: types.UID(name + "-uid"), Mode: mode}
}

func key(name string) string {
	return holder(name, "").Key()
}

func TestAdmissionSerializesWritersAndRetainsReaders(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, coordinationv1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))

	repository := &repositoriesv1alpha1.Repository{Name: testSourceName, Namespace: metav1.NamespaceDefault, UID: testRepositoryUID, Generation: 1, Status: repositoriesv1alpha1.RepositoryStatus{ObservedGeneration: 1, VolumeClaimName: testSourceName, Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.RepositoryConditionStorageReady, Status: metav1.ConditionTrue, ObservedGeneration: 1}}}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(repository).Build()
	gate := Gate{Client: c, Reader: c}
	// Two controllers must not both pass admission before either creates its Job.
	var workers sync.WaitGroup

	results := make(chan string, 2)

	for _, token := range []string{"first", "second"} {
		workers.Go(func() {
			acquired, err := gate.Acquire(t.Context(), repository, holder(token, Write), true)
			if err != nil {
				t.Error(err)
			}

			if acquired == Admitted {
				results <- token
			}
		})
	}

	workers.Wait()
	close(results)

	winners := []string{}
	for token := range results {
		winners = append(winners, token)
	}

	require.Len(t, winners, 1)
	require.NoError(t, gate.Release(t.Context(), repository, key(winners[0])))
	admitted, err := gate.Acquire(t.Context(), repository, holder("clone-one", Clone), true)
	require.NoError(t, err)
	require.Equal(t, Admitted, admitted)
	admitted, err = gate.Acquire(t.Context(), repository, holder("clone-two", Clone), true)
	require.NoError(t, err)
	require.Equal(t, Admitted, admitted)
	admitted, err = gate.Acquire(t.Context(), repository, holder("sync", Write), false)
	require.NoError(t, err)
	require.Equal(t, NotReserved, admitted)
	admitted, err = gate.Acquire(t.Context(), repository, holder("mount", Mount), true)
	require.NoError(t, err)
	require.Equal(t, NotReserved, admitted)
	require.NoError(t, gate.Release(t.Context(), repository, key("clone-one")))
	admitted, err = gate.Acquire(t.Context(), repository, holder("sync", Write), false)
	require.NoError(t, err)
	require.Equal(t, NotReserved, admitted)
	require.NoError(t, gate.Release(t.Context(), repository, key("clone-two")))
	admitted, err = gate.Acquire(t.Context(), repository, holder("sync", Write), false)
	require.NoError(t, err)
	require.Equal(t, Admitted, admitted)
}

func TestAdmissionRejectsStaleReadiness(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, coordinationv1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))

	repository := &repositoriesv1alpha1.Repository{Name: testSourceName, Namespace: metav1.NamespaceDefault, UID: testRepositoryUID, Generation: 2, Status: repositoriesv1alpha1.RepositoryStatus{ObservedGeneration: 1, VolumeClaimName: testSourceName, Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.RepositoryConditionStorageReady, Status: metav1.ConditionTrue, ObservedGeneration: 1}}}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(repository).Build()
	gate := Gate{Client: c, Reader: c}
	acquired, err := gate.Acquire(t.Context(), repository, holder("clone", Clone), true)
	require.NoError(t, err)
	require.Equal(t, NotReserved, acquired)
	busy, err := gate.Busy(t.Context(), repository, key("sync"))
	require.NoError(t, err)
	require.False(t, busy, "stale readiness must not leak a reservation")
}

func TestOldBootstrapCannotPublishOverNewSyncState(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, coordinationv1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))

	repository := &repositoriesv1alpha1.Repository{Name: testSourceName, Namespace: metav1.NamespaceDefault, UID: testRepositoryUID, Generation: 1}
	stale := repository.DeepCopy()
	repository.Status.Conditions = []metav1.Condition{{Type: repositoriesv1alpha1.RepositoryConditionStorageReady, Status: metav1.ConditionFalse, Reason: "SyncFailed", ObservedGeneration: 1}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(repository).Build()
	gate := Gate{Client: c, Reader: c}
	// A bootstrap reconcile can span an entire sync. Generation alone cannot
	// distinguish its old result from the newer status at the same generation.
	acquired, err := gate.Acquire(t.Context(), stale, holder("bootstrap", Write), false)
	require.NoError(t, err)
	require.Equal(t, NotReserved, acquired)
	busy, err := gate.Busy(t.Context(), repository, key("sync"))
	require.NoError(t, err)
	require.False(t, busy)
}

func TestAdmissionRetainsReservationWhileConsumersStop(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, coordinationv1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))

	repository := &repositoriesv1alpha1.Repository{Name: testSourceName, Namespace: metav1.NamespaceDefault, UID: testRepositoryUID, Generation: 1, Status: repositoriesv1alpha1.RepositoryStatus{ObservedGeneration: 1, VolumeClaimName: testSourceName, Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.RepositoryConditionStorageReady, Status: metav1.ConditionTrue, ObservedGeneration: 1}}}}
	pod := &corev1.Pod{
		Name: "earlier-consumer", Namespace: repository.Namespace,
		Spec: corev1.PodSpec{Volumes: []corev1.Volume{{Name: "parent",
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: repository.Status.VolumeClaimName}}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(repository, pod).Build()
	gate := Gate{Client: c, Reader: c}
	admission, err := gate.Acquire(t.Context(), repository, holder("sync", Write), true)
	require.NoError(t, err)
	require.Equal(t, Reserved, admission, "a reservation alone does not permit consumer creation")
	busy, err := gate.Busy(t.Context(), repository, key("another-writer"))
	require.NoError(t, err)
	require.True(t, busy)
	admission, err = gate.Acquire(t.Context(), repository, holder("another-writer", Write), true)
	require.NoError(t, err)
	require.Equal(t, NotReserved, admission)
	require.NoError(t, c.Delete(t.Context(), pod))
	admission, err = gate.Acquire(t.Context(), repository, holder("sync", Write), true)
	require.NoError(t, err)
	require.Equal(t, Admitted, admission, "the same reservation admits a retry after consumers stop")
	require.NoError(t, gate.Release(t.Context(), repository, key("sync")))
	busy, err = gate.Busy(t.Context(), repository, key("another-writer"))
	require.NoError(t, err)
	require.False(t, busy)
}

func TestHeldByMatchesAnyKindForUID(t *testing.T) {
	t.Parallel()

	owner := &repositoriesv1alpha1.Worktree{Name: "owner", UID: "owner-uid"}
	lease := &coordinationv1.Lease{}
	require.NoError(t, holdset.Encode(lease, StateAnnotation, holdset.State{Holders: []holdset.Holder{Holder(KindWorkspace, owner, Mount), {Kind: KindWorktree, Name: "x", UID: "other-uid", Mode: Mount}}}))
	held, err := HeldBy(lease, owner.UID)
	require.NoError(t, err)
	require.True(t, held)
	held, err = HeldBy(lease, "owner")
	require.NoError(t, err)
	require.False(t, held, "UID must match exactly")
	held, err = HeldBy(lease, "")
	require.NoError(t, err)
	require.False(t, held)

	lease.Annotations[StateAnnotation] = "{"
	_, err = HeldBy(lease, owner.UID)
	require.Error(t, err)
}

func TestLeaseCacheSelector(t *testing.T) {
	t.Parallel()

	t.Run("selects the access Lease the Gate creates", func(t *testing.T) {
		t.Parallel()

		repository := &repositoriesv1alpha1.Repository{Name: testSourceName, Namespace: metav1.NamespaceDefault, UID: testRepositoryUID}
		lease := &coordinationv1.Lease{Labels: Gate{}.Store(repository).Labels}

		require.True(t, LeaseCacheSelector().Matches(labels.Set(lease.Labels)))
	})

	t.Run("skips other Leases", func(t *testing.T) {
		t.Parallel()

		require.False(t, LeaseCacheSelector().Matches(labels.Set{"app": "leader-election"}))
	})
}

func TestHolds(t *testing.T) {
	t.Parallel()

	repository := &repositoriesv1alpha1.Repository{Name: testSourceName, Namespace: metav1.NamespaceDefault, UID: testRepositoryUID}
	lease := &coordinationv1.Lease{Name: LeaseKey(repository).Name, Namespace: repository.Namespace}
	require.NoError(t, holdset.Encode(lease, StateAnnotation, holdset.State{Holders: []holdset.Holder{holder("writer", Write)}}))

	t.Run("reports a recorded holder key", func(t *testing.T) {
		t.Parallel()

		assert.True(t, Holds(lease, key("writer")))
	})

	t.Run("does not report another key", func(t *testing.T) {
		t.Parallel()

		assert.False(t, Holds(lease, key("reader")))
	})

	t.Run("treats a missing Lease as holding nothing", func(t *testing.T) {
		t.Parallel()

		assert.False(t, Holds(nil, key("writer")))
	})

	t.Run("fails closed on an unreadable reservation", func(t *testing.T) {
		t.Parallel()

		broken := lease.DeepCopy()
		broken.Annotations = map[string]string{StateAnnotation: "{"}

		assert.True(t, Holds(broken, key("writer")), "a caller that releases only held keys must still try")
	})
}

func TestGateWaitsForVolumeAttachmentDetach(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, coordinationv1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, storagev1.AddToScheme(scheme))
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))

	pvName := "pv-parent-repo"
	repository := &repositoriesv1alpha1.Repository{
		Name: testSourceName, Namespace: metav1.NamespaceDefault, UID: testRepositoryUID, Generation: 1,
		Status: repositoriesv1alpha1.RepositoryStatus{
			ObservedGeneration: 1,
			VolumeClaimName:    testSourceName,
			Conditions: []metav1.Condition{{
				Type:               repositoriesv1alpha1.RepositoryConditionStorageReady,
				Status:             metav1.ConditionTrue,
				ObservedGeneration: 1,
			}},
		},
	}
	claim := &corev1.PersistentVolumeClaim{
		Name: testSourceName, Namespace: metav1.NamespaceDefault,
		Spec: corev1.PersistentVolumeClaimSpec{VolumeName: pvName},
	}
	va := &storagev1.VolumeAttachment{
		Name: "csi-parent-attach",
		Spec: storagev1.VolumeAttachmentSpec{
			Attacher: "tns.csi.io",
			NodeName: "node-1",
			Source:   storagev1.VolumeAttachmentSource{PersistentVolumeName: &pvName},
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(repository, claim, va).Build()
	gate := Gate{Client: c, Reader: c}

	admission, err := gate.Acquire(t.Context(), repository, holder("wt-clone", Clone), true)
	require.NoError(t, err)
	assert.Equal(t, Reserved, admission, "clone must wait while parent PV still has a VolumeAttachment")

	stopped, err := gate.ConsumersStopped(t.Context(), repository)
	require.NoError(t, err)
	assert.False(t, stopped)

	require.NoError(t, c.Delete(t.Context(), va))

	stopped, err = gate.ConsumersStopped(t.Context(), repository)
	require.NoError(t, err)
	assert.True(t, stopped)

	admission, err = gate.Acquire(t.Context(), repository, holder("wt-clone", Clone), true)
	require.NoError(t, err)
	assert.Equal(t, Admitted, admission, "clone admits once VolumeAttachment is deleted")
}
