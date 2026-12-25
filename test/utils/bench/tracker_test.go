package bench

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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
