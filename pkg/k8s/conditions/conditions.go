// Package conditions holds status condition predicates shared by rc kinds.
package conditions

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ReadyAtGeneration reports whether condType is True and both the condition
// and the status were observed at or after generation. A stale True condition
// from an earlier spec does not count.
func ReadyAtGeneration(conds []metav1.Condition, condType string, generation, observedGeneration int64) bool {
	if observedGeneration < generation {
		return false
	}

	condition := meta.FindStatusCondition(conds, condType)

	return condition != nil && condition.Status == metav1.ConditionTrue && condition.ObservedGeneration >= generation
}

// Set updates or appends a metav1.Condition with the given generation, status,
// reason, and message.
func Set(
	conds *[]metav1.Condition,
	generation int64,
	condType string,
	status metav1.ConditionStatus,
	reason string,
	message string,
) {
	meta.SetStatusCondition(conds, metav1.Condition{
		Type:               condType,
		Status:             status,
		ObservedGeneration: generation,
		Reason:             reason,
		Message:            message,
	})
}

// Remove deletes the condition matching condType when present.
func Remove(conds *[]metav1.Condition, condType string) {
	meta.RemoveStatusCondition(conds, condType)
}

// Sync sets cond in conds when cond is non-nil (stamping condType and
// generation when ObservedGeneration is zero), or removes condType when cond
// is nil.
func Sync(conds *[]metav1.Condition, generation int64, condType string, cond *metav1.Condition) {
	if cond == nil {
		meta.RemoveStatusCondition(conds, condType)
		return
	}

	copied := *cond
	copied.Type = condType
	if copied.ObservedGeneration == 0 {
		copied.ObservedGeneration = generation
	}

	meta.SetStatusCondition(conds, copied)
}

// FindTruePodCondition returns the matching PodCondition when its status is True.
func FindTruePodCondition(pod *corev1.Pod, condType corev1.PodConditionType) (corev1.PodCondition, bool) {
	if pod == nil {
		return corev1.PodCondition{}, false
	}

	for _, condition := range pod.Status.Conditions {
		if condition.Type == condType && condition.Status == corev1.ConditionTrue {
			return condition, true
		}
	}

	return corev1.PodCondition{}, false
}

// IsPodReady reports whether pod is Running with a True PodReady condition.
func IsPodReady(pod *corev1.Pod) bool {
	if pod == nil || pod.Status.Phase != corev1.PodRunning {
		return false
	}

	_, ready := FindTruePodCondition(pod, corev1.PodReady)

	return ready
}

// IsPodTerminal reports whether pod has reached a terminal phase (Succeeded or
// Failed).
func IsPodTerminal(pod *corev1.Pod) bool {
	return pod != nil && (pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed)
}

// PodUnschedulable reports a Pod the scheduler could not place, along with the
// scheduler's explanation message.
func PodUnschedulable(pod *corev1.Pod) (string, bool) {
	if pod == nil {
		return "", false
	}

	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodScheduled {
			return condition.Message, condition.Status == corev1.ConditionFalse && condition.Reason == corev1.PodReasonUnschedulable
		}
	}

	return "", false
}
