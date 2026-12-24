package fixtures

import "errors"

// Minimal stand-ins for a phase-table reconcile framework: phases change
// status in memory and the framework writes it once, at the end of a pass.
type GoodObservation struct{ Reason, Message string }

type GoodPass[T any] struct{ obj T }

func (p *GoodPass[T]) Object() T                                             { return p.obj }
func (p *GoodPass[T]) Create(child any) error                                { return nil }
func (p *GoodPass[T]) DeleteAndConfirmGone(child any) (gone bool, err error) { return true, nil }
func (p *GoodPass[T]) WriteAhead(record string) error                        { return nil }

type GoodJob struct {
	Name      string
	Succeeded bool
	Snapshot  string
}

type GoodPod struct{ Name string }

type GoodArchiveStatus struct {
	State            string
	RestoredSnapshot string
}

type GoodArchive struct {
	Name   string
	Status GoodArchiveStatus
}

type goodArchivePass struct {
	*GoodPass[*GoodArchive]
	restoreJob *GoodJob
	pushJob    *GoodJob
}

var errGoodNoRestoreJob = errors.New("no restore Job")

// finishRestore is the Act step of the Restored phase.
func finishGoodRestore(s *goodArchivePass) (GoodObservation, error) {
	archive := s.Object()

	if archive.Status.State != "Active" {
		if s.restoreJob == nil {
			return GoodObservation{}, errGoodNoRestoreJob
		}

		if !s.restoreJob.Succeeded {
			return GoodObservation{Reason: "Restoring"}, nil
		}

		archive.Status.State = "Active"
		archive.Status.RestoredSnapshot = s.restoreJob.Snapshot

		// NOTICE: the succeeded restore Job is the only proof of the restore.
		// A crash between deleting it and the end of the pass would restore
		// again, so the result is written ahead.
		err := s.WriteAhead("restored snapshot")
		if err != nil {
			return GoodObservation{}, err
		}
	}

	// The restore Job watch wakes the next pass once the Job is gone, so the
	// Pod never starts beside a restore that is still terminating.
	if s.restoreJob != nil {
		gone, err := s.DeleteAndConfirmGone(s.restoreJob)
		if err != nil {
			return GoodObservation{}, err
		}

		if !gone {
			return GoodObservation{Reason: "WaitingForRestoreJob"}, nil
		}
	}

	return GoodObservation{Reason: "Active"}, s.Create(&GoodPod{Name: archive.Name})
}

// cleanupGoodArchive is the Act step of a housekeeping phase. The push Job
// watch wakes the next pass once the Job is gone.
func cleanupGoodArchive(s *goodArchivePass, deletePrefix func(prefix string) error) (GoodObservation, error) {
	if s.pushJob != nil {
		gone, err := s.DeleteAndConfirmGone(s.pushJob)
		if err != nil {
			return GoodObservation{}, err
		}

		if !gone {
			return GoodObservation{Reason: "WaitingForPushJob"}, nil
		}
	}

	return GoodObservation{}, deletePrefix(s.Object().Name)
}
