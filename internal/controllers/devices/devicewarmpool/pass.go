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

package devicewarmpoolctrl

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// pass is the state the phases of one DeviceWarmPool pass share. Fields are
// filled in table order: a phase reads only what an earlier phase set.
type pass struct {
	*reconcilex.Pass[*devicesv1alpha1.DeviceWarmPool]

	r *DeviceWarmPoolReconciler

	// available holds the pool's unclaimed warm Pods that are not
	// terminating, as the cache and this controller's own writes show them.
	// recycle.go removes what it deletes; replicas_ready.go appends what it
	// creates.
	available []corev1.Pod

	definition *devicesv1alpha1.DeviceDefinition // definition.go
	// plan is the resolved replica plan, nil when the resolver rejected the
	// pool (runtime_resolved.go).
	plan *deviceobj.RuntimePlan
}

func (r *DeviceWarmPoolReconciler) newPass(p *reconcilex.Pass[*devicesv1alpha1.DeviceWarmPool]) (*pass, error) {
	pool := p.Object()

	pods, err := p.List[corev1.PodList](
		client.InNamespace(pool.Namespace),
		client.MatchingLabels{
			deviceobj.LabelWarmPoolName:  pool.Name,
			deviceobj.LabelWarmPoolState: deviceobj.WarmPoolStateAvailable,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("list available warm Pods: %w", err)
	}

	s := &pass{
		Pass: p,
		r:    r,
	}

	// A Pod a Device claimed is controlled by the Device and is gone from
	// the pool; a Pod the pool does not control is never counted or deleted.
	for i := range pods.Items {
		pod := &pods.Items[i]
		if metav1.IsControlledBy(pod, pool) && pod.DeletionTimestamp.IsZero() {
			s.available = append(s.available, *pod)
		}
	}

	return s, nil
}
