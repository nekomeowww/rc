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
	"strconv"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
)

const (
	repositoryBootstrapJobSuffix = "-bootstrap-"
	repositoryManagedByLabel     = "app.kubernetes.io/managed-by"
	repositoryManagedByValue     = "rc"
	repositoryNameLabel          = metadata.LabelRepository
)

func ParentVolumeClaim(repository *repositoriesv1alpha1.Repository, claimName string) *corev1.PersistentVolumeClaim {
	filesystem := corev1.PersistentVolumeFilesystem

	return &corev1.PersistentVolumeClaim{
		Name:      claimName,
		Namespace: repository.Namespace,
		Labels: map[string]string{
			repositoryManagedByLabel: repositoryManagedByValue,
			repositoryNameLabel:      repository.Name,
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			// TODO(repository-storage-options): Configurable access modes and
			// volume mode are deferred until a non-filesystem or multi-writer
			// Repository consumer is owner-approved.
			AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			StorageClassName: &repository.Spec.Storage.StorageClassName,
			VolumeMode:       &filesystem,
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: repository.Spec.Storage.Size},
			},
		},
	}
}

func RepositoryBootstrapJobName(repository *repositoriesv1alpha1.Repository) string {
	return k8sutils.FormatDNS1123LabelWithHash(
		repository.Name,
		repositoryBootstrapJobSuffix+strconv.FormatInt(repository.Generation, 10),
	)
}

func JobCondition(job *batchv1.Job, conditionType batchv1.JobConditionType) *batchv1.JobCondition {
	for index := range job.Status.Conditions {
		condition := &job.Status.Conditions[index]
		if condition.Type == conditionType {
			return condition
		}
	}

	return nil
}
