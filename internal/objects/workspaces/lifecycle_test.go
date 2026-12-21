package workspaces

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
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
