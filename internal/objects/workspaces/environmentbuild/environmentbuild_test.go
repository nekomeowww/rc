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
	"strconv"
	"strings"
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

const (
	testBuildPodName     = "retry-env-build"
	testApplyName        = "apply"
	testDigestValue      = "digest"
	testImagePullBackOff = "ImagePullBackOff"
)

func TestPlanFailure(t *testing.T) {
	t.Parallel()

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
		assert.Equal(t, workspacesv1alpha1.EnvironmentBuildPhasePending, failure.Build.Phase, "rcctl --wait treats Failed as terminal")
		assert.Equal(t, workspacesv1alpha1.EnvironmentReasonBuilding, failure.Reason)
		assert.Equal(t, int32(1), failure.Build.Attempt, "the next attempt starts only after backoff")

		pod.Annotations[workspaceobj.EnvironmentBuildAttemptAnnotation] = strconv.Itoa(int(environmentbuild.MaxAttempts))
		build.Attempt = environmentbuild.MaxAttempts
		exhausted := environmentbuild.PlanFailure(env, pod, build, now)
		assert.False(t, exhausted.RetryNow)
		assert.Zero(t, exhausted.RetryAt)
		assert.Equal(t, workspacesv1alpha1.EnvironmentBuildPhaseFailed, exhausted.Build.Phase)
		assert.Equal(t, workspacesv1alpha1.EnvironmentReasonBuildFailed, exhausted.Reason)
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

func TestPodWaitingMessage(t *testing.T) {
	t.Parallel()

	longMessage := strings.Repeat("x", workspaceobj.MaxBuildErrorMessageLength+64)

	tests := []struct {
		name string
		pod  *corev1.Pod
		want string
	}{
		{
			name: "nil Pod returns empty",
			pod:  nil,
			want: "",
		},
		{
			name: "terminal Succeeded Pod is ignored",
			pod: &corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodSucceeded,
					ContainerStatuses: []corev1.ContainerStatus{
						{
							Name: testApplyName,
							State: corev1.ContainerState{
								Waiting: &corev1.ContainerStateWaiting{
									Reason:  testImagePullBackOff,
									Message: "stale waiting reason",
								},
							},
						},
					},
				},
			},
			want: "",
		},
		{
			name: "terminal Failed Pod is ignored",
			pod: &corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodFailed,
					ContainerStatuses: []corev1.ContainerStatus{
						{
							Name: testApplyName,
							State: corev1.ContainerState{
								Waiting: &corev1.ContainerStateWaiting{
									Reason:  "CrashLoopBackOff",
									Message: "back-off restarting",
								},
							},
						},
					},
				},
			},
			want: "",
		},
		{
			name: "routine ContainerCreating and PodInitializing stay quiet",
			pod: &corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodPending,
					InitContainerStatuses: []corev1.ContainerStatus{
						{
							Name: "prepare",
							State: corev1.ContainerState{
								Waiting: &corev1.ContainerStateWaiting{
									Reason: "ContainerCreating",
								},
							},
						},
					},
					ContainerStatuses: []corev1.ContainerStatus{
						{
							Name: testApplyName,
							State: corev1.ContainerState{
								Waiting: &corev1.ContainerStateWaiting{
									Reason: "PodInitializing",
								},
							},
						},
					},
				},
			},
			want: "",
		},
		{
			name: "main container ImagePullBackOff",
			pod: &corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodPending,
					ContainerStatuses: []corev1.ContainerStatus{
						{
							Name: testApplyName,
							State: corev1.ContainerState{
								Waiting: &corev1.ContainerStateWaiting{
									Reason:  testImagePullBackOff,
									Message: `Back-off pulling image "registry.example.com/runner:missing"`,
								},
							},
						},
					},
				},
			},
			want: `container apply (ImagePullBackOff): Back-off pulling image "registry.example.com/runner:missing"`,
		},
		{
			name: "main container ErrImagePull",
			pod: &corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodPending,
					ContainerStatuses: []corev1.ContainerStatus{
						{
							Name: testApplyName,
							State: corev1.ContainerState{
								Waiting: &corev1.ContainerStateWaiting{
									Reason:  "ErrImagePull",
									Message: "failed to pull image",
								},
							},
						},
					},
				},
			},
			want: "container apply (ErrImagePull): failed to pull image",
		},
		{
			name: "main container CreateContainerConfigError",
			pod: &corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodPending,
					ContainerStatuses: []corev1.ContainerStatus{
						{
							Name: testApplyName,
							State: corev1.ContainerState{
								Waiting: &corev1.ContainerStateWaiting{
									Reason:  "CreateContainerConfigError",
									Message: `secret "pip-token" not found`,
								},
							},
						},
					},
				},
			},
			want: `container apply (CreateContainerConfigError): secret "pip-token" not found`,
		},
		{
			name: "main container InvalidImageName without message omits trailing colon",
			pod: &corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodPending,
					ContainerStatuses: []corev1.ContainerStatus{
						{
							Name: testApplyName,
							State: corev1.ContainerState{
								Waiting: &corev1.ContainerStateWaiting{
									Reason: "InvalidImageName",
								},
							},
						},
					},
				},
			},
			want: "container apply (InvalidImageName)",
		},
		{
			name: "init container waiting reason is reported ahead of main container PodInitializing",
			pod: &corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodPending,
					InitContainerStatuses: []corev1.ContainerStatus{
						{
							Name: "prepare",
							State: corev1.ContainerState{
								Waiting: &corev1.ContainerStateWaiting{
									Reason:  testImagePullBackOff,
									Message: `Back-off pulling image "registry.example.com/env-tools:missing"`,
								},
							},
						},
					},
					ContainerStatuses: []corev1.ContainerStatus{
						{
							Name: testApplyName,
							State: corev1.ContainerState{
								Waiting: &corev1.ContainerStateWaiting{
									Reason: "PodInitializing",
								},
							},
						},
					},
				},
			},
			want: `container prepare (ImagePullBackOff): Back-off pulling image "registry.example.com/env-tools:missing"`,
		},
		{
			name: "Running Pod with CrashLoopBackOff container",
			pod: &corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodRunning,
					ContainerStatuses: []corev1.ContainerStatus{
						{
							Name: testApplyName,
							State: corev1.ContainerState{
								Waiting: &corev1.ContainerStateWaiting{
									Reason:  "CrashLoopBackOff",
									Message: "back-off 10s restarting failed container",
								},
							},
						},
					},
				},
			},
			want: "container apply (CrashLoopBackOff): back-off 10s restarting failed container",
		},
		{
			name: "PodScheduled False with Unschedulable reason and message",
			pod: &corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodPending,
					Conditions: []corev1.PodCondition{
						{
							Type:    corev1.PodScheduled,
							Status:  corev1.ConditionFalse,
							Reason:  corev1.PodReasonUnschedulable,
							Message: "0/3 nodes are available: 3 Insufficient cpu.",
						},
					},
				},
			},
			want: "Unschedulable: 0/3 nodes are available: 3 Insufficient cpu.",
		},
		{
			name: "PodScheduled False with reason only",
			pod: &corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodPending,
					Conditions: []corev1.PodCondition{
						{
							Type:   corev1.PodScheduled,
							Status: corev1.ConditionFalse,
							Reason: corev1.PodReasonSchedulingGated,
						},
					},
				},
			},
			want: corev1.PodReasonSchedulingGated,
		},
		{
			name: "PodScheduled True falls through to container waiting status",
			pod: &corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodPending,
					Conditions: []corev1.PodCondition{
						{
							Type:   corev1.PodScheduled,
							Status: corev1.ConditionTrue,
						},
					},
					ContainerStatuses: []corev1.ContainerStatus{
						{
							Name: testApplyName,
							State: corev1.ContainerState{
								Waiting: &corev1.ContainerStateWaiting{
									Reason:  "RunContainerError",
									Message: "failed to create shim task",
								},
							},
						},
					},
				},
			},
			want: "container apply (RunContainerError): failed to create shim task",
		},
		{
			name: "collapses multiline waiting message onto one line",
			pod: &corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodPending,
					ContainerStatuses: []corev1.ContainerStatus{
						{
							Name: testApplyName,
							State: corev1.ContainerState{
								Waiting: &corev1.ContainerStateWaiting{
									Reason:  "CreateContainerError",
									Message: "failed to mount volume\n  permission denied\t",
								},
							},
						},
					},
				},
			},
			want: "container apply (CreateContainerError): failed to mount volume permission denied",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tt.want, environmentbuild.PodWaitingMessage(tt.pod))
		})
	}

	t.Run("bounds long waiting details", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
				ContainerStatuses: []corev1.ContainerStatus{
					{
						Name: testApplyName,
						State: corev1.ContainerState{
							Waiting: &corev1.ContainerStateWaiting{
								Reason:  "ErrImagePull",
								Message: longMessage,
							},
						},
					},
				},
			},
		}

		got := environmentbuild.PodWaitingMessage(pod)
		assert.True(t, strings.HasPrefix(got, "container apply (ErrImagePull): "))
		assert.True(t, strings.HasSuffix(got, "..."))
		assert.LessOrEqual(t, len(got), len("container apply (ErrImagePull): ")+workspaceobj.MaxBuildErrorMessageLength)
	})
}
