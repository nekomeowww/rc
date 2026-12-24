package bench

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	toolscache "k8s.io/client-go/tools/cache"
)

func workspaceWith(generation int64, desiredState, podName string, conditions ...map[string]any) *unstructured.Unstructured {
	items := make([]any, 0, len(conditions))
	for _, condition := range conditions {
		items = append(items, condition)
	}

	obj := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{
			"name":            "ws",
			"generation":      generation,
			"resourceVersion": "7",
		},
		"spec":   map[string]any{"desiredState": desiredState},
		"status": map[string]any{"conditions": items, "podName": podName},
	}}

	return obj
}

func condition(name, status, reason string, generation int64) map[string]any {
	return map[string]any{"type": name, "status": status, "reason": reason, "observedGeneration": generation}
}

func TestCheckConditions(t *testing.T) {
	t.Parallel()

	t.Run("accepts a consistent Ready Workspace", func(t *testing.T) {
		t.Parallel()

		obj := workspaceWith(2, "Running", "ws",
			condition("Ready", "True", "WorkspaceReady", 2),
			condition("Suspended", "False", "Running", 2),
			condition("RuntimeReady", "True", "Ready", 2),
		)
		assert.Empty(t, checkConditions(obj))
	})

	t.Run("rejects Ready with an unhealthy counted condition", func(t *testing.T) {
		t.Parallel()

		obj := workspaceWith(2, "Running", "ws",
			condition("Ready", "True", "WorkspaceReady", 2),
			condition("RuntimeReady", "False", "Starting", 2),
		)
		assert.Len(t, checkConditions(obj), 1)
	})

	t.Run("rejects Ready without a Pod name", func(t *testing.T) {
		t.Parallel()

		obj := workspaceWith(2, "Running", "", condition("Ready", "True", "WorkspaceReady", 2))
		assert.Len(t, checkConditions(obj), 1)
	})

	t.Run("rejects Ready for the current generation while suspending", func(t *testing.T) {
		t.Parallel()

		current := workspaceWith(3, "Suspended", "ws", condition("Ready", "True", "WorkspaceReady", 3))
		assert.Len(t, checkConditions(current), 1)

		stale := workspaceWith(3, "Suspended", "ws", condition("Ready", "True", "WorkspaceReady", 2))
		assert.Empty(t, checkConditions(stale), "Ready from an earlier generation is not yet stale")
	})

	t.Run("rejects reason Suspended without Suspended=True", func(t *testing.T) {
		t.Parallel()

		obj := workspaceWith(3, "Suspended", "",
			condition("Ready", "False", "Suspended", 3),
			condition("Suspended", "Unknown", "Stopping", 3),
		)
		assert.Len(t, checkConditions(obj), 1)
	})

	t.Run("rejects a condition from a future generation", func(t *testing.T) {
		t.Parallel()

		obj := workspaceWith(1, "Running", "", condition("StorageReady", "True", "Bound", 2))
		assert.Len(t, checkConditions(obj), 1)
	})
}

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

	t.Run("ignores hot-mount helper Pods", func(t *testing.T) {
		t.Parallel()

		helper := runtimePod("ws-mount", "c", false)
		helper.Labels[hotMountHelperLabel] = "true"

		watch := &PodWatch{records: map[string]*PodRecord{}, live: map[string][]string{}}
		watch.observe(runtimePod("ws", "a", false), false)
		watch.observe(helper, false)

		assert.Empty(t, watch.Overlaps())
	})
}
