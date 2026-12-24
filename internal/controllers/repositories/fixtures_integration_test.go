//go:build integration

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
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repotest"
)

const (
	testRunnerImage         = repotest.RunnerImage
	testBackoffLimitMessage = "Job has reached the specified backoff limit"
	testWorktreeUID         = "worktree-uid"
	testWorkspaceUID        = "workspace-uid"
	syncTestRunnerImage     = repotest.RunnerImage
)

func readyRepository(name string) *repositoriesv1alpha1.Repository {
	return &repositoriesv1alpha1.Repository{
		Name: name, Namespace: testNamespace,
		Spec: repositoriesv1alpha1.RepositorySpec{
			Remote: repositoriesv1alpha1.RepositoryRemoteSpec{URL: testRemoteURL},
			Storage: repositoriesv1alpha1.RepositoryStorageSpec{
				StorageClassName: testStorageClassName,
				Size:             resource.MustParse("1Gi"),
			},
		},
	}
}

func readyRepositoryStatus(name string) repositoriesv1alpha1.RepositoryStatus {
	return repositoriesv1alpha1.RepositoryStatus{
		ObservedGeneration: 1,
		VolumeClaimName:    name,
		Conditions: []metav1.Condition{{
			Type:               repositoriesv1alpha1.RepositoryConditionStorageReady,
			Status:             metav1.ConditionTrue,
			ObservedGeneration: 1,
			LastTransitionTime: metav1.Now(),
			Reason:             "VolumeReady",
			Message:            "Parent volume is bound",
		}},
	}
}

func failedRepositoryStatus(name string) repositoriesv1alpha1.RepositoryStatus {
	status := readyRepositoryStatus(name)
	status.Conditions[0].Status = metav1.ConditionFalse
	status.Conditions[0].Reason = "SyncFailed"
	status.Conditions[0].Message = "fatal: remote error: upload-pack: not our ref c545def"

	return status
}
