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

package admission

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

const (
	executorLeasePrefix = metadata.AnnotationExecutorLeasePrefix
	// IdleGenerationAnnotation records the generation suspended by idle policy.
	// A later owner spec edit invalidates automatic wake permission.
	IdleGenerationAnnotation = metadata.AnnotationExecutorIdleGeneration
	// LeaseDuration bounds capacity retention after controller or Actor loss.
	LeaseDuration = time.Minute
)

type leaseOptions struct {
	duration time.Duration
}

// LeaseOption configures executor lease acquisition.
type LeaseOption func(*leaseOptions)

// WithLeaseDuration bounds a lease across a blocking daemon operation. Regular
// reconciliation restores the short reasoning grace after the operation ends.
func WithLeaseDuration(duration time.Duration) LeaseOption {
	return func(settings *leaseOptions) {
		settings.duration = duration
	}
}

type executorLease struct {
	ActorName    string      `json:"actorName"`
	ActorUID     types.UID   `json:"actorUID"`
	WorkspaceUID types.UID   `json:"workspaceUID"`
	ExpiresAt    metav1.Time `json:"expiresAt"`
	Until        metav1.Time `json:"until"`
}

// CanWakeExecutor permits only an idle suspension at the recorded generation.
// Manual suspension, temporary Workspaces, and maximum-run suspension are never
// woken automatically.
func CanWakeExecutor(workspace *workspacesv1alpha1.Workspace) bool {
	return workspace.DeletionTimestamp == nil &&
		!workspace.Spec.IsTemporary() &&
		workspace.Spec.DesiredState == workspacesv1alpha1.WorkspaceDesiredStateSuspended &&
		workspace.Annotations[IdleGenerationAnnotation] == strconv.FormatInt(workspace.Generation, 10)
}

// AcquireExecutorLease renews only this Actor/Workspace incarnation's lease
// using optimistic concurrency. until is a fixed Actor deadline, not a sliding
// run limit. The returned false means owner policy or deletion refused
// admission.
func AcquireExecutorLease(
	ctx context.Context, kube client.Client, live client.Reader,
	workspace *workspacesv1alpha1.Workspace,
	actor *workspacesv1alpha1.Actor,
	now time.Time,
	until time.Time,
	opts ...LeaseOption,
) (bool, error) {
	settings := leaseOptions{duration: LeaseDuration}
	for _, opt := range opts {
		opt(&settings)
	}

	if settings.duration <= 0 {
		return false, errors.New("executor lease duration must be positive")
	}

	admitted := false

	err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		var current workspacesv1alpha1.Workspace

		err := live.Get(ctx, client.ObjectKeyFromObject(workspace), &current)
		if err != nil {
			return fmt.Errorf("read executor Workspace: %w", err)
		}

		admitted = false
		deadline := until

		if current.UID != workspace.UID || current.DeletionTimestamp != nil || current.Spec.IsTemporary() ||
			(current.Spec.DesiredState == workspacesv1alpha1.WorkspaceDesiredStateSuspended && !CanWakeExecutor(&current)) || !now.Before(deadline) {
			return nil
		}

		if current.Spec.MaxRunDuration != nil && current.Spec.MaxRunDuration.Duration > 0 && current.Status.RunningSince != nil {
			deadline = minTime(deadline, current.Status.RunningSince.Add(current.Spec.MaxRunDuration.Duration))
			if !now.Before(deadline) {
				return nil
			}
		}

		before := current.DeepCopy()
		key := executorLeasePrefix + string(actor.UID)

		var previous executorLease
		if raw := current.Annotations[key]; raw != "" {
			err := json.Unmarshal([]byte(raw), &previous)
			if err != nil {
				return fmt.Errorf("decode executor lease: %w", err)
			}

			if previous.ActorUID == actor.UID && previous.WorkspaceUID == current.UID {
				deadline = minTime(deadline, previous.Until.Time)
				if !now.Before(deadline) {
					return nil
				}

				if previous.ExpiresAt.After(now.Add(settings.duration/2)) && !previous.ExpiresAt.After(minTime(now.Add(settings.duration), deadline)) {
					admitted = true
					return nil
				}
			}
		}

		value := executorLease{
			ActorName:    actor.Name,
			ActorUID:     actor.UID,
			WorkspaceUID: current.UID,
			ExpiresAt:    metav1.NewTime(minTime(now.Add(settings.duration), deadline)),
			Until:        metav1.NewTime(deadline),
		}

		encoded, err := json.Marshal(value)
		if err != nil {
			return fmt.Errorf("encode executor lease: %w", err)
		}

		if current.Annotations == nil {
			current.Annotations = make(map[string]string)
		}

		current.Annotations[key] = string(encoded)

		err = kube.Patch(ctx, &current, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
		if err != nil {
			return fmt.Errorf("acquire executor lease: %w", err)
		}

		admitted = true

		return nil
	})

	return admitted, err
}

// ExecutorLeaseRenewAt reads, from workspace as given (for example from the
// informer cache), when AcquireExecutorLease would next write this Actor's
// lease relative to now. A lease that extends past now+LeaseDuration (for
// example, one held across CreateRun) is due immediately so regular
// reconciliation restores the short grace. The boolean is false when workspace
// holds no lease of this Actor for its current incarnation, or the lease
// cannot be decoded.
func ExecutorLeaseRenewAt(workspace *workspacesv1alpha1.Workspace, actorUID types.UID, now time.Time) (time.Time, bool) {
	raw := workspace.Annotations[executorLeasePrefix+string(actorUID)]
	if raw == "" {
		return time.Time{}, false
	}

	var lease executorLease

	err := json.Unmarshal([]byte(raw), &lease)
	if err != nil || lease.ActorUID != actorUID || lease.WorkspaceUID != workspace.UID {
		return time.Time{}, false
	}

	// NOTICE: AcquireExecutorLease writes whenever a lease extends past
	// now+LeaseDuration (for example after WithLeaseDuration), so regular
	// reconciliation tightens it back to LeaseDuration immediately.
	if !now.IsZero() && lease.ExpiresAt.After(now.Add(LeaseDuration)) {
		return now, true
	}

	// NOTICE: AcquireExecutorLease skips the write while the lease expires
	// more than half a LeaseDuration from now, so that is when it is due.
	return lease.ExpiresAt.Add(-LeaseDuration / 2), true
}

// ReleaseExecutorLease removes only this Actor's lease, preserving concurrent
// users. A replacement Workspace never inherits or releases another
// incarnation's lease.
func ReleaseExecutorLease(ctx context.Context, kube client.Client, live client.Reader, key client.ObjectKey, actorUID types.UID) error {
	err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		var workspace workspacesv1alpha1.Workspace

		err := live.Get(ctx, key, &workspace)
		if err != nil {
			return client.IgnoreNotFound(err)
		}

		annotation := executorLeasePrefix + string(actorUID)
		if workspace.Annotations[annotation] == "" {
			return nil
		}

		before := workspace.DeepCopy()
		delete(workspace.Annotations, annotation)

		return kube.Patch(ctx, &workspace, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
	})

	return err
}

// SweepExecutorLeases removes expired, terminal, deleted, or replaced Actor
// leases and returns the earliest valid expiry. API failures preserve the
// leases and fail the lifecycle pass closed. The caller uses the same Workspace
// version when applying idle policy, so a concurrent acquisition conflicts with
// suspension.
func SweepExecutorLeases(ctx context.Context, kube client.Client, live client.Reader, workspace *workspacesv1alpha1.Workspace, now time.Time) (time.Time, error) {
	expired, next, err := FindExpiredExecutorLeases(ctx, live, workspace, now)
	if err != nil {
		return time.Time{}, err
	}

	if len(expired) == 0 {
		return next, nil
	}

	before := workspace.DeepCopy()
	RemoveExecutorLeases(workspace, expired)

	err = kube.Patch(ctx, workspace, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
	if err != nil {
		return time.Time{}, fmt.Errorf("sweep executor leases: %w", err)
	}

	return next, nil
}

// FindExpiredExecutorLeases returns the annotation keys of the expired,
// terminal, deleted, or replaced Actor leases on workspace, reading Actors
// through reader, and the earliest expiry of the leases that stay.
func FindExpiredExecutorLeases(ctx context.Context, reader client.Reader, workspace *workspacesv1alpha1.Workspace, now time.Time) ([]string, time.Time, error) {
	var (
		expired []string
		next    time.Time
	)

	for key, raw := range workspace.Annotations {
		if !strings.HasPrefix(key, executorLeasePrefix) {
			continue
		}

		var value executorLease

		err := json.Unmarshal([]byte(raw), &value)
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("decode executor lease: %w", err)
		}

		live := value.WorkspaceUID == workspace.UID && now.Before(value.ExpiresAt.Time) && now.Before(value.Until.Time)
		if live {
			var actor workspacesv1alpha1.Actor

			err := reader.Get(ctx, client.ObjectKey{Namespace: workspace.Namespace, Name: value.ActorName}, &actor)
			if err != nil && !apierrors.IsNotFound(err) {
				return nil, time.Time{}, fmt.Errorf("read executor lease owner: %w", err)
			}

			live = err == nil && actor.UID == value.ActorUID && actor.DeletionTimestamp == nil && !actor.Status.Phase.IsTerminal()
		}

		if !live {
			expired = append(expired, key)
			continue
		}

		if next.IsZero() || value.ExpiresAt.Before(&metav1.Time{Time: next}) {
			next = value.ExpiresAt.Time
		}
	}

	slices.Sort(expired)

	return expired, next, nil
}

// RemoveExecutorLeases deletes the lease annotations named by keys from
// workspace in memory.
func RemoveExecutorLeases(workspace *workspacesv1alpha1.Workspace, keys []string) {
	for _, key := range keys {
		delete(workspace.Annotations, key)
	}
}

func minTime(left, right time.Time) time.Time {
	if left.Before(right) {
		return left
	}

	return right
}
