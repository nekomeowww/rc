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
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

const (
	ExecJobTTLSeconds   = int32(3 * 24 * 60 * 60)
	repositoryUIDLabel  = metadata.LabelRepositoryUID
	WorkerVolumeName    = "repository"
	WorkerMountPath     = "/repository"
	allCapabilitiesDrop = "ALL"
)

func BuildRepositoryExecJob(
	exec *repositoriesv1alpha1.RepositoryExec,
	repository *repositoriesv1alpha1.Repository,
	runnerImage string,
) *batchv1.Job {
	backoffLimit := int32(0)
	ttlSecondsAfterFinished := ExecJobTTLSeconds
	allowPrivilegeEscalation := false
	command := []string{exec.Spec.Command[0]}
	args := append([]string(nil), exec.Spec.Command[1:]...)

	return &batchv1.Job{
		Name:      exec.Name,
		Namespace: exec.Namespace,
		Labels: map[string]string{
			repositoryManagedByLabel: repositoryManagedByValue,
			repositoryUIDLabel:       string(repository.UID),
		},
		Spec: batchv1.JobSpec{
			BackoffLimit:            &backoffLimit,
			TTLSecondsAfterFinished: &ttlSecondsAfterFinished,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{repositoryUIDLabel: string(repository.UID)}},
				Spec: corev1.PodSpec{
					RestartPolicy:   corev1.RestartPolicyNever,
					SecurityContext: rcplatform.AgentPodSecurityContext(),
					Containers: []corev1.Container{
						{
							// TODO(repository-exec-credentials): Repository credentials are
							// intentionally not mounted into arbitrary exec commands. Add an
							// owner-approved, non-exfiltrating credential boundary before
							// Repository Sync consumes Credential resources.
							Name:       "exec",
							Image:      runnerImage,
							Command:    command,
							Args:       args,
							WorkingDir: WorkerMountPath,
							SecurityContext: &corev1.SecurityContext{
								AllowPrivilegeEscalation: &allowPrivilegeEscalation,
								Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{allCapabilitiesDrop}},
							},
							VolumeMounts: []corev1.VolumeMount{{Name: WorkerVolumeName, MountPath: WorkerMountPath}},
						},
					},
					Volumes: []corev1.Volume{
						{
							Name: WorkerVolumeName,
							PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
								ClaimName: repository.Status.VolumeClaimName,
							},
						},
					},
				},
			},
		},
	}
}
