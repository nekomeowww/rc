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

package repositories

import (
	"context"
	"fmt"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories/v1alpha1"
)

// readCheckoutResult reads the result of a checkout Job's latest terminated
// attempt. Only success and a submodule policy failure write a structured
// result. found is false when its Pods are gone, for example after Job TTL
// cleanup.
func readCheckoutResult(ctx context.Context, reader client.Reader, job *batchv1.Job) (repoobj.CheckoutResult, bool, error) {
	pods := new(corev1.PodList)

	err := reader.List(ctx, pods, client.InNamespace(job.Namespace), client.MatchingLabels{batchv1.JobNameLabel: job.Name})
	if err != nil {
		return repoobj.CheckoutResult{}, false, fmt.Errorf("list: %w", err)
	}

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

	if latest == nil {
		return repoobj.CheckoutResult{}, false, nil
	}

	if latest.ExitCode != 0 && latest.ExitCode != repoobj.RepositoryCheckoutExitSubmodules {
		return repoobj.CheckoutResult{Diagnostic: repoobj.CheckoutDiagnostic(latest.Message)}, true, nil
	}

	return repoobj.ParseCheckoutResult(latest.Message), true, nil
}

// repositoryCredential resolves only the credential selected by the Repository.
func repositoryCredential(ctx context.Context, reader client.Reader, repository *repositoriesv1alpha1.Repository) (*configsv1alpha1.Credential, error) {
	if repository.Spec.Remote.CredentialRef == nil {
		return nil, nil
	}

	credential := new(configsv1alpha1.Credential)

	key := types.NamespacedName{
		Name:      repository.Spec.Remote.CredentialRef.Name,
		Namespace: repository.Namespace,
	}

	err := reader.Get(ctx, key, credential)
	if err != nil {
		return nil, fmt.Errorf("get: %w", err)
	}

	return credential, nil
}
