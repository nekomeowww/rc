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

package environmentbuild_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/environmentbuild"
)

func TestPlanFailure(t *testing.T) {
	t.Parallel()

	const (
		testBuildPodName = "retry-env-build"
		testApplyName    = "apply"
		testDigestValue  = "digest"
	)

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	env := &workspacesv1alpha1.WorkspaceEnvironment{
		Name:      "retry-env",
		Namespace: "default",
	}

	t.Run("schedules backoff before retrying a transient failure", func(t *testing.T) {
		t.Parallel()

		finishedAt := metav1.NewTime(now.Add(-10 * time.Second))
		pod := &corev1.Pod{
			Name: testBuildPodName,
			Annotations: map[string]string{
				workspaceobj.EnvironmentBuildAttemptAnnotation: "1",
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodFailed,
				ContainerStatuses: []corev1.ContainerStatus{
					{
						Name: testApplyName,
						State: corev1.ContainerState{
							Terminated: &corev1.ContainerStateTerminated{
								ExitCode:   1,
								Message:    "curl: (56) GnuTLS recv error (-110)",
								FinishedAt: finishedAt,
							},
						},
					},
				},
			},
		}
		build := &workspacesv1alpha1.EnvironmentBuildStatus{
			PodName:       pod.Name,
			BuildKey:      testDigestValue,
			EnvSpecDigest: testDigestValue,
			Request:       1,
			Attempt:       1,
		}

		failure := environmentbuild.PlanFailure(env, pod, build, now)
		assert.False(t, failure.RetryNow)
		assert.Equal(t, now.Add(20*time.Second), failure.RetryAt, "the 30s backoff of attempt 1 ends 20s after now")
		assert.Equal(t, workspacesv1alpha1.EnvironmentReasonBuildFailed, failure.Reason)
	})

	t.Run("requests immediate retry once backoff elapsed", func(t *testing.T) {
		t.Parallel()

		finishedAt := metav1.NewTime(now.Add(-45 * time.Second))
		pod := &corev1.Pod{
			Name: testBuildPodName,
			Annotations: map[string]string{
				workspaceobj.EnvironmentBuildAttemptAnnotation: "1",
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodFailed,
				ContainerStatuses: []corev1.ContainerStatus{
					{
						Name: testApplyName,
						State: corev1.ContainerState{
							Terminated: &corev1.ContainerStateTerminated{
								ExitCode:   1,
								Message:    "connection reset by peer",
								FinishedAt: finishedAt,
							},
						},
					},
				},
			},
		}
		build := &workspacesv1alpha1.EnvironmentBuildStatus{
			PodName:       pod.Name,
			BuildKey:      testDigestValue,
			EnvSpecDigest: testDigestValue,
			Request:       1,
			Attempt:       1,
		}

		failure := environmentbuild.PlanFailure(env, pod, build, now)
		assert.True(t, failure.RetryNow)
		assert.Zero(t, failure.RetryAt)
		assert.Equal(t, workspacesv1alpha1.EnvironmentReasonBuilding, failure.Reason)
		require.NotNil(t, failure.Build)
		assert.Equal(t, int32(2), failure.Build.Attempt)
	})

	t.Run("does not retry non-transient failures", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			Name: testBuildPodName,
			Status: corev1.PodStatus{
				Phase: corev1.PodFailed,
				ContainerStatuses: []corev1.ContainerStatus{
					{
						Name: testApplyName,
						State: corev1.ContainerState{
							Terminated: &corev1.ContainerStateTerminated{
								ExitCode: 1,
								Message:  "{\"activation\":{},\"failedStep\":{\"name\":\"tools\",\"logTail\":\"error: no matching package found for jq\"}}",
							},
						},
					},
				},
			},
		}
		build := &workspacesv1alpha1.EnvironmentBuildStatus{
			PodName: pod.Name,
		}

		failure := environmentbuild.PlanFailure(env, pod, build, now)
		assert.False(t, failure.RetryNow)
		assert.Zero(t, failure.RetryAt)
		assert.Equal(t, workspacesv1alpha1.EnvironmentReasonBuildFailed, failure.Reason)
		assert.Contains(t, failure.Message, "jq")
		assert.Equal(t, workspacesv1alpha1.EnvironmentBuildPhaseFailed, failure.Build.Phase)
	})
}
