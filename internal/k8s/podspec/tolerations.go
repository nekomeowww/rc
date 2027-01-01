package podspec

import (
	"cmp"
	"slices"

	"golang.org/x/exp/collection/set"
	corev1 "k8s.io/api/core/v1"
)

// MergeTolerations keeps the first of equal tolerations, in order.
func MergeTolerations(defaults, explicit []corev1.Toleration) []corev1.Toleration {
	tolerations := slices.Concat(defaults, explicit)

	type key struct {
		corev1.Toleration

		seconds    int64
		hasSeconds bool
	}

	seen := make(set.Set[key], len(tolerations))
	out := make([]corev1.Toleration, 0, len(tolerations))

	for _, toleration := range tolerations {
		k := key{Toleration: toleration}
		k.Operator = cmp.Or(k.Operator, corev1.TolerationOpEqual)
		k.TolerationSeconds = nil
		if toleration.TolerationSeconds != nil {
			k.seconds, k.hasSeconds = *toleration.TolerationSeconds, true
		}

		if seen.Contains(k) {
			continue
		}

		seen.Insert(k)

		out = append(out, *toleration.DeepCopy())
	}

	if len(out) == 0 {
		return nil
	}

	return out
}
