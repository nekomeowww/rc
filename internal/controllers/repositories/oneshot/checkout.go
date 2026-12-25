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

package oneshot

import (
	"fmt"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// ReadCheckoutResult reads the result of a checkout Job's latest terminated
// attempt from its Pods in the cache. Only success and a submodule policy
// failure write a structured result. found is false when the Pods are gone,
// for example after Job TTL cleanup.
func ReadCheckoutResult[T client.Object](pass *reconcilex.Pass[T], job *batchv1.Job) (repoobj.CheckoutResult, bool, error) {
	selector := []client.ListOption{client.InNamespace(job.Namespace), client.MatchingLabels{batchv1.JobNameLabel: job.Name}}

	pods, err := pass.List[corev1.PodList](selector...)
	if err != nil {
		return repoobj.CheckoutResult{}, false, err
	}

	latest := latestCheckoutAttempt(pods, job)
	if latest == nil && repoobj.JobFinished(job) {
		// NOTICE: the Job and Pod informers deliver independently, so a
		// finished Job can reach the cache before its terminated Pod. The
		// result is recorded for good, so a missing one is confirmed outside
		// the cache.
		pods, err = pass.ListLive[corev1.PodList](selector...)
		if err != nil {
			return repoobj.CheckoutResult{}, false, err
		}

		latest = latestCheckoutAttempt(pods, job)
	}

	if latest == nil {
		return repoobj.CheckoutResult{}, false, nil
	}

	if latest.ExitCode != 0 && latest.ExitCode != repoobj.RepositoryCheckoutExitSubmodules {
		return repoobj.CheckoutResult{Diagnostic: repoobj.CheckoutDiagnostic(latest.Message)}, true, nil
	}

	return repoobj.ParseCheckoutResult(latest.Message), true, nil
}

// latestCheckoutAttempt returns the last terminated checkout container of
// the Pods that job controls, or nil.
func latestCheckoutAttempt(pods *corev1.PodList, job *batchv1.Job) *corev1.ContainerStateTerminated {
	var latest *corev1.ContainerStateTerminated

	for _, pod := range pods.Items {
		if !metav1.IsControlledBy(&pod, job) {
			continue
		}

		for _, container := range pod.Status.ContainerStatuses {
			end := container.State.Terminated
			if container.Name == repoobj.RepositoryCheckoutContainer && end != nil && (latest == nil || latest.FinishedAt.Before(&end.FinishedAt)) {
				latest = end
			}
		}
	}

	return latest
}

// ReadCredential reads only the ReadCredential the Repository selects, or nil when it
// selects none. A missing ReadCredential returns nil and found false.
func ReadCredential[T client.Object](pass *reconcilex.Pass[T], repository *repositoriesv1alpha1.Repository) (*configsv1alpha1.Credential, bool, error) {
	ref := repository.Spec.Remote.CredentialRef
	if ref == nil {
		return nil, true, nil
	}

	// NOTICE: the Credential goes into a checkout Job that is about to be
	// created, and rc may only get Credentials, not watch them, so this read
	// bypasses the cache.
	credential, err := pass.GetLive[configsv1alpha1.Credential](client.ObjectKey{Namespace: repository.Namespace, Name: ref.Name})
	if err != nil {
		return nil, false, fmt.Errorf("get Credential %s: %w", ref.Name, err)
	}

	return credential, credential != nil, nil
}
