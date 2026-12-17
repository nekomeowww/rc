package fixtures

import "context"

type ArchiveState string

const (
	ArchiveStateRestoring ArchiveState = "Restoring"
	ArchiveStateActive    ArchiveState = "Active"
)

type Workspace struct {
	Name       string
	State      ArchiveState
	SnapshotID string
}

type ArchiveReconciler struct {
	deleteJob    func(ctx context.Context, name string) (removed bool, err error)
	deletePrefix func(ctx context.Context, prefix string) error
	updateStatus func(ctx context.Context, ws *Workspace) error
	createPod    func(ctx context.Context, ws *Workspace) error
}

func (r *ArchiveReconciler) completeRestoreJob(ctx context.Context, ws *Workspace, jobName string) error {
	// alint-expect: deletes completed restore Job before checkpointing State=Active to Status and ignores removed
	_, err := r.deleteJob(ctx, jobName)
	if err != nil {
		return err
	}

	ws.State = ArchiveStateActive
	if err := r.updateStatus(ctx, ws); err != nil {
		return err
	}

	return r.createPod(ctx, ws)
}

func (r *ArchiveReconciler) cleanupArchive(ctx context.Context, ws *Workspace, pushJobName string) error {
	// alint-expect: ignores whether push Job has terminated before running destructive remote DeletePrefix
	_, err := r.deleteJob(ctx, pushJobName)
	if err != nil {
		return err
	}

	return r.deletePrefix(ctx, ws.Name)
}
