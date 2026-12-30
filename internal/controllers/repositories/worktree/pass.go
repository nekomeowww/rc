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

package worktreectrl

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// pass is the state one pass shares.
type pass struct {
	*reconcilex.Pass[*repositoriesv1alpha1.Worktree]

	// recordedCheckout is CheckoutReady as read at the start of the pass, or
	// nil.
	recordedCheckout *metav1.Condition
	// recordedBootstrapRetry is status.observedBootstrapRetry as read at the
	// start of the pass, so ExpireBootstrapJob never expires a retry Job before
	// status commits.
	recordedBootstrapRetry string
	// claim is the child volume VolumeReady found. It is set whenever
	// VolumeReady is healthy.
	claim *corev1.PersistentVolumeClaim
}

func newPass(p *reconcilex.Pass[*repositoriesv1alpha1.Worktree]) *pass {
	recordedCheckout := meta.FindStatusCondition(p.Object().Status.Conditions, repositoriesv1alpha1.WorktreeConditionCheckoutReady)

	return &pass{
		Pass:                   p,
		recordedCheckout:       recordedCheckout.DeepCopy(),
		recordedBootstrapRetry: p.Object().Status.ObservedBootstrapRetry,
	}
}

// cachedReader reads from the manager cache.
func (req *pass) cachedReader() client.Reader {
	return req.Kube().Client()
}
