package fixtures

import "errors"

// Minimal stand-ins for a phase-table reconcile framework: phases change
// status in memory and the framework writes it once, at the end of a pass.
type Observation struct{ Reason, Message string }

type Pass[T any] struct{ obj T }

func (p *Pass[T]) Object() T                                             { return p.obj }
func (p *Pass[T]) Create(child any) error                                { return nil }
func (p *Pass[T]) Delete(child any) error                                { return nil }
func (p *Pass[T]) DeleteAndConfirmGone(child any) (gone bool, err error) { return true, nil }

type Job struct {
	Name      string
	Succeeded bool
	Snapshot  string
}

type Pod struct{ Name string }

type ArchiveStatus struct {
	State            string
	RestoredSnapshot string
}

type Archive struct {
	Name   string
	Status ArchiveStatus
}

type archivePass struct {
	*Pass[*Archive]
	restoreJob *Job
	pushJob    *Job
}

var errNoRestoreJob = errors.New("no restore Job")

// finishRestore is the Act step of the Restored phase.
func finishRestore(s *archivePass) (Observation, error) {
	if s.restoreJob == nil {
		return Observation{}, errNoRestoreJob
	}

	if !s.restoreJob.Succeeded {
		return Observation{Reason: "Restoring"}, nil
	}

	// alint-expect: deletes the succeeded restore Job, the only proof of the restore, while State=Active exists only in memory until the end-of-pass status write
	err := s.Delete(s.restoreJob)
	if err != nil {
		return Observation{}, err
	}

	s.Object().Status.State = "Active"
	s.Object().Status.RestoredSnapshot = s.restoreJob.Snapshot

	return Observation{Reason: "Active"}, s.Create(&Pod{Name: s.Object().Name})
}

// cleanupArchive is the Act step of a housekeeping phase.
func cleanupArchive(s *archivePass, deletePrefix func(prefix string) error) (Observation, error) {
	// alint-expect: ignores whether the push Job is gone before deleting the remote prefix it may still write
	_, err := s.DeleteAndConfirmGone(s.pushJob)
	if err != nil {
		return Observation{}, err
	}

	return Observation{}, deletePrefix(s.Object().Name)
}
