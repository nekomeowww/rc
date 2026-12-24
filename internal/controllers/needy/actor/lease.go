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

package actorctrl

import (
	"fmt"
	"time"

	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspacesmodel "github.com/nekomeowww/rc/internal/models/workspaces"
	"github.com/nekomeowww/rc/internal/needypod"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const messageExecutorRefused = "Executor use refused by owner suspension, deletion, temporary retention, or maximum duration"

// admitExecutors holds a lease on every executor Workspace of the Actor, so
// that idle retention does not suspend it under the run. It returns the
// reason the owner refused one, or "".
//
// A lease is written only when it is due or the cached Workspace looks like
// it refuses: a Ready Actor whose leases are fresh makes no API call. force
// renews every lease, for example to cover the long CreateRun call.
func (s *pass) admitExecutors(force bool, opts ...workspacesmodel.LeaseOption) (string, error) {
	actor := s.Object()

	for _, binding := range actor.Spec.Executors {
		if binding.WorkspaceRef == nil {
			continue
		}

		if s.started() && !s.Now().Before(actor.Status.StartedAt.Add(needypod.ActorMaxRunDuration(actor))) {
			// Running owns stopping at the Actor deadline; an expired lease
			// must not replace its MaxRunDuration outcome with a refusal.
			continue
		}

		cached := s.workspaces[binding.WorkspaceRef.Name]
		if !force && !s.isLeaseDue(cached) {
			continue
		}

		refusal, err := s.acquireLease(binding.WorkspaceRef.Name, opts...)
		if err != nil || refusal != "" {
			return refusal, err
		}
	}

	return "", nil
}

// isLeaseDue reports whether the cached Workspace needs a lease write or a
// refusal check. When it does not, it asks for a pass when the lease is due.
func (s *pass) isLeaseDue(cached *workspacesv1alpha1.Workspace) bool {
	if cached == nil || looksRefused(cached, s.Now()) {
		return true
	}

	renewAt, held := workspacesmodel.ExecutorLeaseRenewAt(cached, s.Object().UID)
	if !held || !s.Now().Before(renewAt) {
		return true
	}

	// NOTICE: deadline. The lease expires LeaseDuration after its last
	// write, and is renewed when half of it is left.
	s.RequeueAt(renewAt)

	return false
}

// acquireLease admits the Actor to one executor Workspace.
func (s *pass) acquireLease(name string, opts ...workspacesmodel.LeaseOption) (string, error) {
	actor := s.Object()

	// NOTICE: uncached read right before lease admission, which either
	// refuses the Actor for good or wakes and holds the executor.
	live, err := s.GetLive[workspacesv1alpha1.Workspace](s.key(name))
	if err != nil {
		return "", fmt.Errorf("read executor Workspace: %w", err)
	}

	switch {
	case live == nil:
		return "Executor Workspace does not exist", nil
	case live.DeletionTimestamp != nil:
		return "Executor Workspace is deleting", nil
	case live.Spec.Needy == nil || live.Spec.Needy.Executor == nil:
		return "Workspace does not set spec.needy.executor", nil
	}

	now := s.Now()

	// TODO: workspacesmodel still takes the deprecated reconcilex.Session.
	// Pass the reader and client directly once that package moves off it
	// (T10 of the reconcile redesign).
	session := reconcilex.NewSession(s, s.Kube())

	admitted, err := workspacesmodel.AcquireExecutorLease(session, live, actor, now, needypod.ActorLeaseUntil(actor, now), opts...)
	if err != nil {
		return "", err
	}

	if !admitted {
		return messageExecutorRefused, nil
	}

	return "", nil
}

// releaseExecutorLeases removes this Actor's leases that the cache still
// shows.
func (s *pass) releaseExecutorLeases() error {
	actor := s.Object()

	for name, cached := range s.workspaces {
		if cached == nil {
			continue
		}

		if _, held := workspacesmodel.ExecutorLeaseRenewAt(cached, actor.UID); !held {
			continue
		}

		err := workspacesmodel.ReleaseExecutorLease(reconcilex.NewSession(s, s.Kube()), s.key(name), actor.UID)
		if err != nil {
			return fmt.Errorf("release executor lease on Workspace %s: %w", name, err)
		}

		logf.FromContext(s).V(1).Info("Released executor lease", "workspace", name)
	}

	return nil
}

// looksRefused reports whether the cached Workspace would refuse a lease at
// now, so that admission confirms it from the API server.
func looksRefused(workspace *workspacesv1alpha1.Workspace, now time.Time) bool {
	switch {
	case workspace.DeletionTimestamp != nil,
		workspace.Spec.Needy == nil || workspace.Spec.Needy.Executor == nil,
		workspace.Spec.IsTemporary(),
		workspace.Spec.DesiredState == workspacesv1alpha1.WorkspaceDesiredStateSuspended && !workspacesmodel.CanWakeExecutor(workspace):
		return true
	}

	maxRun := workspace.Spec.MaxRunDuration
	if maxRun == nil || maxRun.Duration <= 0 || workspace.Status.RunningSince == nil {
		return false
	}

	return !now.Before(workspace.Status.RunningSince.Add(maxRun.Duration))
}
