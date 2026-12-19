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

package workspaces

import (
	stderrors "errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

const (
	testPlannerNamespace = "team"
	testPlannerMountName = "repo"
	testPlannerEnvA      = "env-a"
)

func TestPlanRejection(t *testing.T) {
	t.Parallel()

	t.Run("permanent rejection implements error and unwraps", func(t *testing.T) {
		t.Parallel()

		rej := PermanentRejection("StorageRequired", "A blank Workspace requires spec.storage")
		assert.Equal(t, "StorageRequired: A blank Workspace requires spec.storage", rej.Error())
		assert.False(t, rej.Retryable)

		wrapped := fmt.Errorf("plan failed: %w", rej)
		got, ok := AsPlanRejection(wrapped)
		require.True(t, ok)
		assert.Equal(t, rej, got)
	})

	t.Run("retryable rejection sets Retryable true", func(t *testing.T) {
		t.Parallel()

		rej := RetryableRejection("EnvironmentNotFound", "Referenced WorkspaceEnvironment does not exist")
		assert.True(t, rej.Retryable)
		assert.Equal(t, "EnvironmentNotFound", rej.Reason)
	})

	t.Run("empty message formats as reason only", func(t *testing.T) {
		t.Parallel()

		rej := PermanentRejection("CustomReason", "")
		assert.Equal(t, "CustomReason", rej.Error())
	})

	t.Run("non-rejection error does not match", func(t *testing.T) {
		t.Parallel()

		got, ok := AsPlanRejection(stderrors.New("transient transport error"))
		assert.False(t, ok)
		assert.Nil(t, got)
	})
}

func TestPlatformCapabilities(t *testing.T) {
	t.Parallel()

	linux := platformCapabilities(corev1.Linux)
	assert.True(t, linux.SupportsEnvironments)
	assert.True(t, linux.SupportsMounts)
	assert.True(t, linux.SupportsProjections)
	assert.True(t, linux.SupportsServices)
	assert.True(t, linux.SupportsPVC)
	assert.True(t, linux.SupportsHotMounts)
	assert.True(t, linux.SupportsLXCFS)
	assert.True(t, linux.DefaultAutomountSAToken)

	windows := platformCapabilities(corev1.Windows)
	assert.True(t, windows.SupportsEnvironments)
	assert.True(t, windows.SupportsPVC)
	assert.False(t, windows.SupportsHotMounts)
	assert.False(t, windows.SupportsLXCFS)
	assert.True(t, windows.DefaultAutomountSAToken)

	darwin := platformCapabilities(rcplatform.Darwin)
	assert.False(t, darwin.SupportsEnvironments)
	assert.False(t, darwin.SupportsMounts)
	assert.False(t, darwin.SupportsProjections)
	assert.False(t, darwin.SupportsServices)
	assert.False(t, darwin.SupportsPVC)
	assert.False(t, darwin.SupportsHotMounts)
	assert.False(t, darwin.SupportsLXCFS)
	assert.False(t, darwin.DefaultAutomountSAToken)
}

func TestPlanHomeEnvironmentMatch(t *testing.T) {
	t.Parallel()

	t.Run("rejects mismatched home environment annotation", func(t *testing.T) {
		t.Parallel()

		home := &corev1.PersistentVolumeClaim{
			Name: "workspace-dev-home",
			Annotations: map[string]string{
				workspaceEnvironmentAnnotation: testPlannerEnvA,
			},
		}
		resolved := &RuntimePlan{
			Environment: "env-b",
		}

		err := PlanHomeEnvironmentMatch(home, resolved)
		rej, ok := AsPlanRejection(err)
		require.True(t, ok)
		assert.Equal(t, ReasonHomeEnvironmentChanged, rej.Reason)
		assert.False(t, rej.Retryable)
	})

	t.Run("allows matching home environment annotation", func(t *testing.T) {
		t.Parallel()

		home := &corev1.PersistentVolumeClaim{
			Name: "workspace-dev-home",
			Annotations: map[string]string{
				workspaceEnvironmentAnnotation: testPlannerEnvA,
			},
		}
		resolved := &RuntimePlan{
			Environment: testPlannerEnvA,
		}

		require.NoError(t, PlanHomeEnvironmentMatch(home, resolved))
	})
}

func TestPlanMountConstraints(t *testing.T) {
	t.Parallel()

	t.Run("rejects reserved LXCFS mount name when LXCFS is enabled", func(t *testing.T) {
		t.Parallel()

		mounts := []workspacesv1alpha1.WorkspaceMount{
			{
				Name: rcplatform.LXCFSVolumePrefix + "proc",
				Path: testPlannerMountName,
			},
		}

		err := PlanMountConstraints(mounts, corev1.Linux, "/var/lib/lxcfs")
		rej, ok := AsPlanRejection(err)
		require.True(t, ok)
		assert.Equal(t, "ReservedMountName", rej.Reason)
		assert.False(t, rej.Retryable)
	})

	t.Run("rejects overlapping hot mount paths on linux", func(t *testing.T) {
		t.Parallel()

		mounts := []workspacesv1alpha1.WorkspaceMount{
			{
				Name:        "a",
				Path:        "src",
				WorktreeRef: &workspacesv1alpha1.LocalReference{Name: "wt-a"},
			},
			{
				Name:        "b",
				Path:        "src/nested",
				WorktreeRef: &workspacesv1alpha1.LocalReference{Name: "wt-b"},
			},
		}

		err := PlanMountConstraints(mounts, corev1.Linux, "")
		rej, ok := AsPlanRejection(err)
		require.True(t, ok)
		assert.Equal(t, "OverlappingMountPaths", rej.Reason)
		assert.False(t, rej.Retryable)
	})
}

func TestPlanWorkspaceMountPath(t *testing.T) {
	t.Parallel()

	valid, err := PlanMountPath(workspacesv1alpha1.WorkspaceMount{
		Name: testPlannerMountName,
		Path: "code/app",
	})
	require.NoError(t, err)
	assert.Equal(t, "code/app", valid)

	for _, bad := range []string{".", "..", "../escape", "/abs", `win\path`, "c:drive"} {
		t.Run("rejects "+bad, func(t *testing.T) {
			t.Parallel()

			_, err := PlanMountPath(workspacesv1alpha1.WorkspaceMount{
				Name: "bad",
				Path: bad,
			})
			rej, ok := AsPlanRejection(err)
			require.True(t, ok)
			assert.Equal(t, "InvalidMountPath", rej.Reason)
			assert.False(t, rej.Retryable)
		})
	}
}

func TestPlanWorkspaceServiceAccount(t *testing.T) {
	t.Parallel()

	t.Run("defaults to rc-workspace with automount on linux", func(t *testing.T) {
		t.Parallel()

		sa, automount := PlanServiceAccount(&workspacesv1alpha1.Workspace{}, corev1.Linux)
		assert.Equal(t, DefaultWorkspaceServiceAccount, sa)
		assert.True(t, automount)
	})

	t.Run("defaults to disabled automount on darwin", func(t *testing.T) {
		t.Parallel()

		sa, automount := PlanServiceAccount(&workspacesv1alpha1.Workspace{}, rcplatform.Darwin)
		assert.Empty(t, sa)
		assert.False(t, automount)
	})

	t.Run("honors explicit automount true on darwin with custom service account", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				AutomountServiceAccountToken: new(true),
				ServiceAccountName:           "custom-sa",
			},
		}

		sa, automount := PlanServiceAccount(ws, rcplatform.Darwin)
		assert.Equal(t, "custom-sa", sa)
		assert.True(t, automount)
	})
}

func TestPlanDesiredState(t *testing.T) {
	t.Parallel()

	assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, PlanDesiredState(workspacesv1alpha1.WorkspaceSpec{}))
	assert.Equal(
		t,
		workspacesv1alpha1.WorkspaceDesiredStateSuspended,
		PlanDesiredState(workspacesv1alpha1.WorkspaceSpec{DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended}),
	)
}

func TestHotWorktreePathsCannotOverlap(t *testing.T) {
	t.Parallel()

	mounts := []workspacesv1alpha1.WorkspaceMount{
		{Name: "code", Path: "code", WorktreeRef: &workspacesv1alpha1.LocalReference{Name: "first"}},
		{Name: "nested", Path: "code/nested", WorktreeRef: &workspacesv1alpha1.LocalReference{Name: "second"}},
	}
	reason, _ := validateHotMountPaths(mounts)
	assert.Equal(t, "OverlappingMountPaths", reason)
}

func TestHomeImageRecovery(t *testing.T) {
	t.Parallel()

	base := RuntimePlan{Image: "requested"}
	ws := new(workspacesv1alpha1.Workspace)
	home := &corev1.PersistentVolumeClaim{Annotations: map[string]string{
		WorkspaceImageAnnotation:    "original",
		WorkspaceRevisionAnnotation: "4",
	}}
	t.Run("the same request can be evaluated against a different Home", func(t *testing.T) {
		t.Parallel()

		original := base.RecoverHomeImage(ws, home)
		assert.Equal(t, "original", original.Image)
		assert.EqualValues(t, 4, original.Revision)

		fresh := base.RecoverHomeImage(ws, new(corev1.PersistentVolumeClaim))
		assert.Equal(t, "requested", fresh.Image)
		assert.Zero(t, fresh.Revision)
	})
}

func TestWorkspaceStatusProjection(t *testing.T) {
	t.Parallel()

	ws := &workspacesv1alpha1.Workspace{
		Name: "example",
		Status: workspacesv1alpha1.WorkspaceStatus{
			RuntimePodName:        "previous",
			DockerVolumeClaimName: "previous-docker-claim",
			DataPlane:             &workspacesv1alpha1.WorkspaceDataPlaneStatus{AccessTokenSecretName: "old"},
			Conditions: []metav1.Condition{
				{Type: workspacesv1alpha1.WorkspaceConditionReady, Status: metav1.ConditionTrue},
				{Type: workspacesv1alpha1.WorkspaceConditionOutdated, Status: metav1.ConditionTrue, ObservedGeneration: 1},
			},
		},
	}
	before := ws.DeepCopy()
	ready := metav1.Condition{
		Type:               workspacesv1alpha1.WorkspaceConditionReady,
		Status:             metav1.ConditionFalse,
		Reason:             "ConfigMapNotFound",
		ObservedGeneration: 2,
	}
	now := time.Unix(100, 0)
	t.Run("withdraws only the rejected reference and leaves incomplete drift unchanged", func(t *testing.T) {
		t.Parallel()

		change := WorkspaceStatusUpdate{DataPlane: WithdrawDataPlane()}
		status := change.ProjectStatus(ws, ready, now)
		assert.Nil(t, status.DataPlane)
		assert.Equal(t, "previous-docker-claim", status.DockerVolumeClaimName)
		assert.Equal(t, "previous", status.RuntimePodName)
		assert.Equal(t, int64(2), status.ObservedGeneration)
		assert.Equal(t, before.Status.Conditions[1], status.Conditions[1])
		assert.Equal(t, before, ws)
	})
	t.Run("clearing a binding does not affect an independent publication", func(t *testing.T) {
		t.Parallel()

		change := WorkspaceStatusUpdate{}
		cleared := change.WithRuntimePod(ClearRuntimePod).ProjectStatus(ws, ready, now)
		assert.Empty(t, cleared.RuntimePodName)
		assert.Equal(t, "previous", change.ProjectStatus(ws, ready, now).RuntimePodName)
		assert.Equal(t, before, ws)
	})
}
