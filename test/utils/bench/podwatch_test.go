package bench

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	toolscache "k8s.io/client-go/tools/cache"
)

func runtimePod(name, uid string, deleting bool) *corev1.Pod {
	pod := new(corev1.Pod)
	pod.Name = name
	pod.UID = types.UID(uid)
	pod.Labels = map[string]string{workspaceLabel: "ws"}
	pod.OwnerReferences = []metav1.OwnerReference{{
		APIVersion: workspaceOwnerGroupV1,
		Kind:       workspaceOwnerKind,
		Name:       "ws",
		Controller: new(true),
	}}

	if deleting {
		pod.DeletionTimestamp = new(metav1.Now())
	}

	return pod
}

func TestPodWatch(t *testing.T) {
	t.Parallel()

	t.Run("records an overlap when a second Pod appears before the first is gone", func(t *testing.T) {
		t.Parallel()

		watch := &PodWatch{records: map[string]*PodRecord{}, live: map[string][]string{}}
		watch.observe(runtimePod("ws", "a", false), false)
		watch.observe(runtimePod("ws", "a", true), false)
		watch.observe(runtimePod("ws", "b", false), false)

		overlaps := watch.Overlaps()
		require.Len(t, overlaps, 1)
		assert.Equal(t, "ws", overlaps[0].Workspace)
		assert.Len(t, watch.Records("ws"), 2)
	})

	t.Run("accepts a Pod that replaces a gone one", func(t *testing.T) {
		t.Parallel()

		watch := &PodWatch{records: map[string]*PodRecord{}, live: map[string][]string{}}
		watch.observe(runtimePod("ws", "a", false), false)
		watch.observe(toolscache.DeletedFinalStateUnknown{Obj: runtimePod("ws", "a", true)}, true)
		watch.observe(runtimePod("ws", "b", false), false)

		assert.Empty(t, watch.Overlaps())
		assert.False(t, watch.Records("ws")[0].Gone.IsZero())
	})

	t.Run("ignores hot-mount carrier Pods", func(t *testing.T) {
		t.Parallel()

		carrier := runtimePod("ws-hot", "c", false)
		carrier.Labels[hotMountCarrierLabel] = "true"

		watch := &PodWatch{records: map[string]*PodRecord{}, live: map[string][]string{}}
		watch.observe(runtimePod("ws", "a", false), false)
		watch.observe(carrier, false)

		assert.Empty(t, watch.Overlaps())
	})
}

func TestPodBinding(t *testing.T) {
	t.Parallel()

	watch := &PodWatch{records: map[string]*PodRecord{}, live: map[string][]string{}}
	pod := runtimePod("ws", "a", false)
	watch.observe(pod, false)
	assert.Zero(t, watch.Records("ws")[0].Bound)

	pod.Spec.NodeName = "node"
	watch.observe(pod, false)
	bound := watch.Records("ws")[0].Bound
	require.NotZero(t, bound)
	watch.observe(pod, false)
	assert.Equal(t, bound, watch.Records("ws")[0].Bound)
}
