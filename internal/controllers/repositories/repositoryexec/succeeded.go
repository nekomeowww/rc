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

package repositoryexecctrl

import (
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/oneshot"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// Reasons of the Succeeded condition that this controller adds to the ones
// of package oneshot.
const (
	reasonRepositoryNotFound   = "RepositoryNotFound"
	reasonRepositoryNotReady   = "RepositoryNotReady"
	reasonWaitingForRepository = "WaitingForRepository"
)

// SucceededPhase owns Succeeded: it admits the writer, runs the command Job once,
// and records its result.
type SucceededPhase struct {
	runnerImage string
}

// NewSucceededPhaseParams are the dependencies of SucceededPhase.
type NewSucceededPhaseParams struct {
	// RunnerImage runs the command.
	RunnerImage string
}

// NewSucceededPhase returns the constructor of SucceededPhase.
func NewSucceededPhase() func(params NewSucceededPhaseParams) (*SucceededPhase, error) {
	return func(params NewSucceededPhaseParams) (*SucceededPhase, error) {
		return &SucceededPhase{
			runnerImage: params.RunnerImage,
		}, nil
	}
}

// Observe reports the recorded result.
func (p *SucceededPhase) Observe(req *pass) (reconcilex.Observation, error) {
	return req.record.Observe(), nil
}

// Act reflects the Job of an accepted exec, or admits the writer and creates
// the Job. A terminal result is never rewritten.
func (p *SucceededPhase) Act(req *pass) (reconcilex.Observation, error) {
	if req.record.Terminal() != nil {
		req.record.Backfill()
		return reconcilex.Observation{}, nil
	}

	job, state, err := oneshot.FindJob(req.Pass, req.Object().Status.JobName)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	switch state {
	case oneshot.JobPresent:
		o, completed, terminal := oneshot.Outcome(job)
		if terminal {
			req.record.Finish(completed, req.Now())
		}

		return o, nil
	case oneshot.JobLost:
		req.record.Finish(nil, req.Now())
		return reconcilex.Unhealthy(oneshot.ReasonJobLost, "Command Job disappeared before its terminal result was recorded"), nil
	case oneshot.JobConflict:
		req.record.Finish(nil, req.Now())
		return reconcilex.Unhealthy(oneshot.ReasonJobConflict, "A Job with the requested name already exists"), nil
	default:
		return p.start(req)
	}
}

// start admits the exec as the Repository's writer and creates its Job.
func (p *SucceededPhase) start(req *pass) (reconcilex.Observation, error) {
	exec := req.Object()

	key := client.ObjectKey{Namespace: exec.Namespace, Name: exec.Spec.RepositoryRef.Name}

	repository, err := req.Get[repositoriesv1alpha1.Repository](key)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if repository == nil {
		// NOTICE: a missing Repository fails the exec for good, so a cache
		// that has not seen a new Repository yet must not cause it.
		repository, err = req.GetLive[repositoriesv1alpha1.Repository](key)
		if err != nil {
			return reconcilex.Observation{}, err
		}
	}

	if repository == nil {
		req.record.Finish(nil, req.Now())
		return reconcilex.Unhealthy(reasonRepositoryNotFound, "Referenced Repository does not exist"), nil
	}

	// A command must not run later against a parent that recovers after the
	// caller gave up, so a failed parent ends this one-shot execution.
	if message, failed := volumeaccess.Failure(repository); failed {
		req.record.Finish(nil, req.Now())
		return reconcilex.Unhealthy(volumeaccess.FailedReason, "%s", message), nil
	}

	if !conditions.ReadyAtGeneration(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady, repository.Generation, repository.Status.ObservedGeneration) || repository.Status.VolumeClaimName == "" {
		return reconcilex.Unknown(reasonRepositoryNotReady, "Referenced Repository parent volume is not ready"), nil
	}

	// Own the exec from its Repository even when it was applied without
	// rcctl, so deleting the Repository garbage-collects the exec and its Job
	// before PVC protection can stall the deletion.
	err = ensureOwner(req, repository)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	holder := volumeaccess.Holder(volumeaccess.KindRepositoryExec, exec, volumeaccess.Write)

	admission, err := oneshot.Gate(req.Pass).Acquire(req, repository, holder, true)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if admission != volumeaccess.Admitted {
		return reconcilex.Unknown(reasonWaitingForRepository, "Repository is in use"), nil
	}

	job := repoobj.BuildRepositoryExecJob(exec, repository, p.runnerImage)

	err = oneshot.Schedule(req.Pass, req.record, job, "Command Job is scheduled for creation")
	if err != nil {
		return reconcilex.Observation{}, err
	}

	logf.FromContext(req).Info("Created Repository Exec Job", "name", job.Name, "repository", repository.Name)

	return reconcilex.Unknown(oneshot.ReasonJobCreated, "Command Job was created"), nil
}

func ensureOwner(req *pass, repository *repositoriesv1alpha1.Repository) error {
	for _, owner := range req.Object().OwnerReferences {
		if owner.UID == repository.UID {
			return nil
		}
	}

	var setErr error

	err := req.PatchObject(func(exec *repositoriesv1alpha1.RepositoryExec) {
		setErr = controllerutil.SetOwnerReference(repository, exec, req.Kube().Scheme())
	})
	if setErr != nil {
		return fmt.Errorf("set owner reference to Repository %s: %w", repository.Name, setErr)
	}

	return err
}
