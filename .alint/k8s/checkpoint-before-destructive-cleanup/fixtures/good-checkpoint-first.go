package fixtures

import "context"

type GoodArchiveState string

const (
	GoodArchiveStateRestoring GoodArchiveState = "Restoring"
	GoodArchiveStateActive    GoodArchiveState = "Active"
)

type GoodWorkspace struct {
	Name       string
	State      GoodArchiveState
	SnapshotID string
}

type GoodArchiveReconciler struct {
	deleteJob    func(ctx context.Context, name string) (removed bool, err error)
	deletePrefix func(ctx context.Context, prefix string) error
	updateStatus func(ctx context.Context, ws *GoodWorkspace) error
	createPod    func(ctx context.Context, ws *GoodWorkspace) error
}

func (r *GoodArchiveReconciler) completeRestoreJob(ctx context.Context, ws *GoodWorkspace, jobName string) (requeue bool, err error) {
	// Checkpoint durable state before deleting the proof-of-completion Job.
	if ws.State != GoodArchiveStateActive {
		ws.State = GoodArchiveStateActive
		if err := r.updateStatus(ctx, ws); err != nil {
			return false, err
		}
	}

	removed, err := r.deleteJob(ctx, jobName)
	if err != nil {
		return false, err
	}
	if !removed {
		return true, nil
	}

	return false, r.createPod(ctx, ws)
}

func (r *GoodArchiveReconciler) cleanupArchive(ctx context.Context, ws *GoodWorkspace, pushJobName string) (requeue bool, err error) {
	removed, err := r.deleteJob(ctx, pushJobName)
	if err != nil {
		return false, err
	}
	if !removed {
		return true, nil
	}

	return false, r.deletePrefix(ctx, ws.Name)
}
