package workspaces

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
)

func TestWorkspaceDeadlinesRequeueAndPublishedPrecision(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
	idle, deletion := now.Add(90*time.Second+300*time.Millisecond), now.Add(time.Hour)
	deadlines := WorkspaceDeadlines{IdleSuspendAt: &idle, DeleteAt: &deletion}
	assert.Equal(t, 90*time.Second+300*time.Millisecond, deadlines.RequeueAfter(now), "act at the precise earliest deadline")
	assert.Equal(t, TemporaryWorkspaceCleanupDelay, WorkspaceDeadlines{Recheck: TemporaryWorkspaceCleanupDelay}.RequeueAfter(now))
	assert.Zero(t, WorkspaceDeadlines{}.RequeueAfter(now))

	status := deadlines.Status(3, nil)
	assert.Equal(t, now.Add(91*time.Second), status.IdleSuspendAt.Time, "never publish a deadline before the action")
	assert.Equal(t, deletion, status.DeleteAt.Time)
	assert.Equal(t, int32(3), status.ActiveExecutions)
}

func TestNewLifecycleTimeoutsFromConfig(t *testing.T) {
	t.Parallel()

	t.Run("keeps the defaults for an empty config", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, DefaultLifecycleTimeouts(), NewLifecycleTimeoutsFromConfig(managerconfig.LifecycleConfig{}))
	})

	t.Run("takes positive timeouts and ignores zero ones", func(t *testing.T) {
		t.Parallel()

		got := NewLifecycleTimeoutsFromConfig(managerconfig.LifecycleConfig{
			WorkspaceStartTimeout:          &metav1.Duration{Duration: 7 * time.Minute},
			TemporaryWorkspaceStartTimeout: &metav1.Duration{},
			TemporaryWorkspaceCleanupDelay: &metav1.Duration{Duration: time.Hour},
		})

		assert.Equal(t, LifecycleTimeouts{
			StartTimeout:     7 * time.Minute,
			TempStartTimeout: TemporaryWorkspaceStartTimeout,
			TempCleanupDelay: time.Hour,
		}, got)
	})
}

func TestRecordActivity(t *testing.T) {
	t.Parallel()

	created := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
	now := created.Add(time.Hour)

	t.Run("takes the latest of creation, Ready, and the last completion", func(t *testing.T) {
		t.Parallel()

		completed := metav1.NewTime(created.Add(40 * time.Minute))
		ws := &workspacesv1alpha1.Workspace{
			CreationTimestamp: metav1.NewTime(created),
			Status: workspacesv1alpha1.WorkspaceStatus{
				Conditions: []metav1.Condition{{
					Type:               workspacesv1alpha1.WorkspaceConditionReady,
					Status:             metav1.ConditionTrue,
					LastTransitionTime: metav1.NewTime(created.Add(10 * time.Minute)),
				}},
			},
		}

		RecordActivity(ws, WorkspaceProcesses{LastCompletion: &completed}, now, time.Time{}, DefaultLifecycleTimeouts())

		require.NotNil(t, ws.Status.LastActivityTime)
		assert.Equal(t, completed.Time, ws.Status.LastActivityTime.Time)
		assert.NotNil(t, ws.Status.Lifecycle)
	})

	t.Run("clears SuspendedAt and counts now as activity on a wake", func(t *testing.T) {
		t.Parallel()

		suspended := metav1.NewTime(created.Add(5 * time.Minute))
		ws := &workspacesv1alpha1.Workspace{
			CreationTimestamp: metav1.NewTime(created),
			Spec:              workspacesv1alpha1.WorkspaceSpec{DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning},
			Status:            workspacesv1alpha1.WorkspaceStatus{SuspendedAt: &suspended},
		}

		RecordActivity(ws, WorkspaceProcesses{}, now, time.Time{}, DefaultLifecycleTimeouts())

		assert.Nil(t, ws.Status.SuspendedAt)
		require.NotNil(t, ws.Status.LastActivityTime)
		assert.Equal(t, now, ws.Status.LastActivityTime.Time)
	})

	t.Run("drops the idle deadline while an executor lease holds the Workspace", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			CreationTimestamp: metav1.NewTime(created),
			Spec:              workspacesv1alpha1.WorkspaceSpec{DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning},
		}
		leaseExpiry := now.Add(2 * time.Minute)

		deadlines := RecordActivity(ws, WorkspaceProcesses{}, now, leaseExpiry, DefaultLifecycleTimeouts())

		assert.Nil(t, deadlines.IdleSuspendAt)
		assert.Equal(t, 2*time.Minute, deadlines.Recheck)
	})
}
