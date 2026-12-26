package fixtures

import (
	"context"
	"errors"
	"time"
)

// Minimal stand-ins for a client reader and a blocked-error type.
type Reader interface {
	Get(ctx context.Context, name string, dst *ElsewherePod) error
}

type ElsewherePod struct {
	Name  string
	Ready bool
}

type BlockedError struct{ RetryAfter time.Duration }

func (e *BlockedError) Error() string { return "blocked" }

type elsewherePass struct{ now time.Time }

func (p *elsewherePass) RequeueAt(deadline time.Time) {}
func (p *elsewherePass) Delete(child any) error       { return nil }

// FindPodLive reads the Pod named name from the live reader. Its callers
// state why each read must skip the cache.
func FindPodLive(ctx context.Context, live Reader, name string) (*ElsewherePod, error) {
	pod := new(ElsewherePod)

	err := live.Get(ctx, name, pod)
	if err != nil {
		return nil, err
	}

	return pod, nil
}

// releaseVolume deletes the volume once no Pod mounts it.
//
// NOTICE: the Pod is read live because deleting the volume is irreversible
// and a stale cache could still miss a Pod that mounts it.
func releaseVolume(ctx context.Context, p *elsewherePass, live Reader, volume any) error {
	pod := new(ElsewherePod)

	err := live.Get(ctx, "mounter", pod)
	if err != nil {
		return err
	}

	return p.Delete(volume)
}

// graceLeft returns how long the grace window still runs. The caller that
// schedules the requeue states the deadline.
func graceLeft(now, endsAt time.Time) time.Duration {
	return endsAt.Sub(now)
}

// requeueAtDeadline forwards a deadline its caller chose.
//
// NOTICE: callers choose the deadline and state its reason at the call.
func requeueAtDeadline(p *elsewherePass, deadline time.Time) {
	if !deadline.IsZero() {
		p.RequeueAt(deadline)
	}
}

// requeueBlocked maps a blocked error's retry delay to a requeue.
//
// NOTICE: the BlockFor call that built the error chose the delay and states
// its reason.
func requeueBlocked(p *elsewherePass, err error) {
	var blocked *BlockedError
	if errors.As(err, &blocked) {
		p.RequeueAt(p.now.Add(blocked.RetryAfter))
	}
}

func waitOutGrace(p *elsewherePass, endsAt time.Time) {
	// NOTICE: waits out the grace window; nothing in the cluster changes
	// when it ends.
	requeueAtDeadline(p, p.now.Add(graceLeft(p.now, endsAt)))
}
