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

package archive

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

// ROOT CAUSE:
//
// Archive helper naming functions concatenated workspace.Name with
// "-archive-hold" (13 chars), "-archive-creds" (14 chars), "-archive-push"
// (13 chars), or "-archive-restore" (16 chars) directly without enforcing the
// 63-character Kubernetes DNS-1123 label limit. A 60-character Workspace name
// exceeded 63 characters and risked API rejection or label-length violations.
//
// All four helpers now delegate to k8sutils.FormatDNS1123LabelWithHash,
// preserving short names while truncating and hashing oversized names into
// valid, collision-resistant DNS-1123 labels <= 63 characters.
func TestArchiveJobNames(t *testing.T) {
	t.Parallel()

	t.Run("keeps short Workspace names unchanged", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{}
		ws.Name = testWorkspaceName

		assert.Equal(t, "ws-1-archive-hold", HoldPodName(ws))
		assert.Equal(t, "ws-1-archive-creds", CredsSecretName(ws))
		assert.Equal(t, "ws-1-archive-push", PushJobName(ws))
		assert.Equal(t, "ws-1-archive-restore", RestoreJobName(ws))
	})

	t.Run("bounds 60-character Workspace names to valid 63-character DNS-1123 labels", func(t *testing.T) {
		t.Parallel()

		base := strings.Repeat("w", 59)
		wsA := &workspacesv1alpha1.Workspace{}
		wsA.Name = base + "a"

		wsB := &workspacesv1alpha1.Workspace{}
		wsB.Name = base + "b"

		holdA := HoldPodName(wsA)
		holdB := HoldPodName(wsB)
		credsA := CredsSecretName(wsA)
		credsB := CredsSecretName(wsB)
		pushA := PushJobName(wsA)
		pushB := PushJobName(wsB)
		restoreA := RestoreJobName(wsA)
		restoreB := RestoreJobName(wsB)

		for _, name := range []string{
			holdA,
			holdB,
			credsA,
			credsB,
			pushA,
			pushB,
			restoreA,
			restoreB,
		} {
			assert.LessOrEqual(t, len(name), validation.DNS1123LabelMaxLength)
			assert.Empty(t, validation.IsDNS1123Label(name))
		}

		assert.NotEqual(t, holdA, holdB)
		assert.NotEqual(t, credsA, credsB)
		assert.NotEqual(t, pushA, pushB)
		assert.NotEqual(t, restoreA, restoreB)
		assert.Len(t, map[string]struct{}{
			holdA:    {},
			credsA:   {},
			pushA:    {},
			restoreA: {},
		}, 4)
	})
}

func TestWorkspaceAndResourcePredicates(t *testing.T) {
	t.Parallel()

	assert.False(t, Enabled(nil))
	assert.False(t, IsArchived(nil))
	assert.False(t, IsArchiving(nil))
	assert.False(t, IsRestoring(nil))
	assert.False(t, IsBlockPushJob(nil))
	assert.False(t, IsNodePinnedHoldPod(nil, "home"))
	assert.False(t, PodHasRestoreInitContainer(nil))
	assert.False(t, RestoreInitSucceeded(nil))
	assert.False(t, JobSucceeded(nil))
	assert.False(t, JobFailed(nil))

	ws := &workspacesv1alpha1.Workspace{
		Spec: workspacesv1alpha1.WorkspaceSpec{
			Storage: &workspacesv1alpha1.PersistentStorageSpec{
				Archive: &workspacesv1alpha1.StorageArchiveSpec{
					Enabled: true,
				},
			},
		},
		Status: workspacesv1alpha1.WorkspaceStatus{
			StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
				State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
			},
		},
	}
	assert.True(t, Enabled(ws))
	assert.True(t, IsArchived(ws))
	assert.False(t, IsArchiving(ws))
	assert.False(t, IsRestoring(ws))

	ws.Status.StorageArchive.State = workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving
	assert.True(t, IsArchiving(ws))

	ws.Status.StorageArchive.State = workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring
	assert.True(t, IsRestoring(ws))

	succeededPod := &corev1.Pod{
		Status: corev1.PodStatus{
			InitContainerStatuses: []corev1.ContainerStatus{
				{
					Name: RestoreInitName,
					State: corev1.ContainerState{
						Terminated: &corev1.ContainerStateTerminated{
							ExitCode: 0,
						},
					},
				},
			},
		},
	}
	assert.True(t, RestoreInitSucceeded(succeededPod))

	completeJob := &batchv1.Job{
		Status: batchv1.JobStatus{
			Conditions: []batchv1.JobCondition{
				{
					Type:   batchv1.JobComplete,
					Status: corev1.ConditionTrue,
				},
			},
		},
	}
	assert.True(t, JobSucceeded(completeJob))
	assert.False(t, JobFailed(completeJob))

	succeededCountJob := &batchv1.Job{
		Status: batchv1.JobStatus{
			Succeeded: 1,
		},
	}
	assert.True(t, JobSucceeded(succeededCountJob))

	failedJob := &batchv1.Job{
		Status: batchv1.JobStatus{
			Conditions: []batchv1.JobCondition{
				{
					Type:   batchv1.JobFailed,
					Status: corev1.ConditionTrue,
				},
			},
		},
	}
	assert.True(t, JobFailed(failedJob))
	assert.False(t, JobSucceeded(failedJob))
}
