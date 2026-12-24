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

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

func WorktreeExecStoppingFailure(condition *metav1.Condition) (string, string, bool) {
	if condition == nil || condition.Status != metav1.ConditionUnknown {
		return "", "", false
	}

	switch condition.Reason {
	case "StoppingAfterJobLost":
		return "JobLost", condition.Message, true
	case "StoppingAfterWorktreeUnavailable":
		return "WorktreeUnavailable", condition.Message, true
	case "StoppingAfterWriterLost", "StoppingAfterWriteLeaseLost":
		return "WriterLost", condition.Message, true
	case "StoppingAfterWriterVerificationFailed", "StoppingAfterWriteLeaseVerificationFailed":
		return "WriterVerificationFailed", condition.Message, true
	default:
		return "", "", false
	}
}

func ExecHolder(exec *repositoriesv1alpha1.WorktreeExec) holdset.Holder {
	return holdset.HolderFor(worktreeobj.KindWorktreeExec, exec, worktreeobj.Write)
}

func BuildWorktreeExecJob(exec *repositoriesv1alpha1.WorktreeExec, worktree *repositoriesv1alpha1.Worktree, runnerImage string) *batchv1.Job {
	backoffLimit := int32(0)
	ttl := ExecJobTTLSeconds
	allowPrivilegeEscalation := false
	root := worktreeobj.VolumeRootMountPath(worktree.Name)

	workingDirectory := worktreeobj.NativeWorktreeMountPath(worktree.Name)

	if worktree.Status.WorktreePath == WorkerMountPath {
		workingDirectory = root
	}

	return &batchv1.Job{
		Name: exec.Name, Namespace: exec.Namespace,
		Spec: batchv1.JobSpec{
			BackoffLimit: &backoffLimit, TTLSecondsAfterFinished: &ttl,
			Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{WorktreeExecUIDLabel: string(exec.UID)}}, Spec: corev1.PodSpec{
				RestartPolicy: corev1.RestartPolicyNever, SecurityContext: podspec.AgentPodSecurityContext(),
				Containers: []corev1.Container{{
					Name: "exec", Image: runnerImage, Command: []string{exec.Spec.Command[0]}, Args: append([]string(nil), exec.Spec.Command[1:]...), WorkingDir: workingDirectory,
					SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: &allowPrivilegeEscalation, Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{allCapabilitiesDrop}}},
					VolumeMounts:    []corev1.VolumeMount{{Name: WorkerVolumeName, MountPath: root}},
				}},
				Volumes: []corev1.Volume{{Name: WorkerVolumeName, PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: worktree.Status.VolumeClaimName}}},
			}},
		},
	}
}
