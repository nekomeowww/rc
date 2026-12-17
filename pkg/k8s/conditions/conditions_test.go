package conditions

import (
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestReadyAtGeneration(t *testing.T) {
	t.Parallel()

	ready := func(status metav1.ConditionStatus, generation int64) []metav1.Condition {
		return []metav1.Condition{{Type: "Ready", Status: status, ObservedGeneration: generation}}
	}
	for _, scenario := range []struct {
		name     string
		conds    []metav1.Condition
		observed int64
		want     bool
	}{
		{name: "current", conds: ready(metav1.ConditionTrue, 2), observed: 2, want: true},
		{name: "newer", conds: ready(metav1.ConditionTrue, 3), observed: 3, want: true},
		{name: "missing", observed: 2},
		{name: "false", conds: ready(metav1.ConditionFalse, 2), observed: 2},
		{name: "stale condition", conds: ready(metav1.ConditionTrue, 1), observed: 2},
		{name: "stale status", conds: ready(metav1.ConditionTrue, 2), observed: 1},
	} {
		if got := ReadyAtGeneration(scenario.conds, "Ready", 2, scenario.observed); got != scenario.want {
			t.Errorf("%s: ReadyAtGeneration() = %v, want %v", scenario.name, got, scenario.want)
		}
	}
}

func TestPodConditions(t *testing.T) {
	t.Parallel()

	readyPod := &corev1.Pod{
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			Conditions: []corev1.PodCondition{
				{Type: corev1.PodReady, Status: corev1.ConditionTrue},
			},
		},
	}
	assert.True(t, IsPodReady(readyPod))

	unschedulablePod := &corev1.Pod{
		Status: corev1.PodStatus{
			Phase: corev1.PodPending,
			Conditions: []corev1.PodCondition{
				{
					Type:    corev1.PodScheduled,
					Status:  corev1.ConditionFalse,
					Reason:  corev1.PodReasonUnschedulable,
					Message: "insufficient cpu",
				},
			},
		},
	}
	assert.False(t, IsPodReady(unschedulablePod))

	msg, unsched := PodUnschedulable(unschedulablePod)
	assert.True(t, unsched)
	assert.Equal(t, "insufficient cpu", msg)

	var conds []metav1.Condition
	Set(&conds, 3, "Ready", metav1.ConditionTrue, "OK", "all good")
	assert.True(t, ReadyAtGeneration(conds, "Ready", 3, 3))
}

func TestIsPodTerminal(t *testing.T) {
	t.Parallel()

	assert.False(t, IsPodTerminal(nil))
	assert.False(t, IsPodTerminal(&corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodPending}}))
	assert.False(t, IsPodTerminal(&corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodRunning}}))
	assert.True(t, IsPodTerminal(&corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodSucceeded}}))
	assert.True(t, IsPodTerminal(&corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodFailed}}))
}

func TestRemoveAndSync(t *testing.T) {
	t.Parallel()

	var conds []metav1.Condition

	Sync(&conds, 4, "DeletionBlocked", &metav1.Condition{
		Status:  metav1.ConditionTrue,
		Reason:  "InUse",
		Message: "still mounted",
	})
	assert.True(t, ReadyAtGeneration(conds, "DeletionBlocked", 4, 4))

	// Nil removes the condition.
	Sync(&conds, 5, "DeletionBlocked", nil)
	assert.Empty(t, conds)

	// Remove deletes an existing condition and is a no-op when absent.
	Set(&conds, 6, "Ready", metav1.ConditionTrue, "OK", "ready")
	Remove(&conds, "Ready")
	assert.Empty(t, conds)
	Remove(&conds, "Ready")
	assert.Empty(t, conds)
}
