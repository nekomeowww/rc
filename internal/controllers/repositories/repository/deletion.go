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

package repositoryctrl

import (
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// observeDeletion reports why a deleting Repository is still present: live
// Pods using the parent volume, then the owned parent volume itself. It acts
// on nothing, so it reads only the cache; Pod and PVC events wake it.
func observeDeletion(p *reconcilex.Pass[*repositoriesv1alpha1.Repository]) error {
	repository := p.Object()

	reason, message, err := deletionWait(p)
	if err != nil {
		return err
	}

	if reason == "" {
		meta.RemoveStatusCondition(&repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionDeletionBlocked)
		return nil
	}

	conditions.Set(&repository.Status.Conditions, repository.Generation, repositoriesv1alpha1.RepositoryConditionDeletionBlocked, metav1.ConditionTrue, reason, message)

	return nil
}

func deletionWait(p *reconcilex.Pass[*repositoriesv1alpha1.Repository]) (string, string, error) {
	repository := p.Object()

	claimName := repository.Status.VolumeClaimName
	if claimName == "" {
		return "", "", nil
	}

	consumers, err := volumeclaim.ActivePodsUsingClaim(p, p.Kube().Client(), repository.Namespace, claimName)
	if err != nil {
		return "", "", fmt.Errorf("list Pods using deleting Repository volume: %w", err)
	}

	if len(consumers) > 0 {
		slices.Sort(consumers)
		return repositoriesv1alpha1.DeletionBlockedReasonWaitingForPods, "Waiting for Pods using the Repository volume to stop: " + strings.Join(consumers, ", "), nil
	}

	claim, err := p.Get[corev1.PersistentVolumeClaim](client.ObjectKey{Namespace: repository.Namespace, Name: claimName})
	if err != nil || claim == nil || !metav1.IsControlledBy(claim, repository) {
		return "", "", err
	}

	return repositoriesv1alpha1.DeletionBlockedReasonWaitingForVolume, fmt.Sprintf("Waiting for PersistentVolumeClaim %s to be deleted", claim.Name), nil
}
