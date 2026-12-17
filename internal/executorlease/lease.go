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

// Package executorlease coordinates bounded Actor use of executor Workspaces.
// Actors publish intent; the Workspace lifecycle controller alone wakes compute.
package executorlease

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

const (
	leasePrefix = "workspaces.rc.ayaka.io/executor-use-"
	// IdleGenerationAnnotation records the generation suspended by idle policy.
	// A later owner spec edit invalidates automatic wake permission.
	IdleGenerationAnnotation = "workspaces.rc.ayaka.io/executor-idle-generation"
	// Duration bounds capacity retention after controller or Actor loss.
	Duration = time.Minute
)

type options struct{ duration time.Duration }

// Option records executor lease configuration.
type Option func(*options)

// WithDuration bounds a lease across a blocking daemon operation. Regular
// reconciliation restores the short reasoning grace after the operation ends.
func WithDuration(duration time.Duration) Option {
	return func(settings *options) { settings.duration = duration }
}

type lease struct {
	ActorName    string      `json:"actorName"`
	ActorUID     types.UID   `json:"actorUID"`
	WorkspaceUID types.UID   `json:"workspaceUID"`
	ExpiresAt    metav1.Time `json:"expiresAt"`
	Until        metav1.Time `json:"until"`
}

// CanWake permits only an idle suspension at the recorded generation. Manual
// suspension, temporary Workspaces, and maximum-run suspension are never woken.
func CanWake(workspace *workspacesv1alpha1.Workspace) bool {
	return workspace.DeletionTimestamp == nil && !workspace.Spec.IsTemporary() && workspace.Spec.DesiredState == workspacesv1alpha1.WorkspaceDesiredStateSuspended &&
		workspace.Annotations[IdleGenerationAnnotation] == strconv.FormatInt(workspace.Generation, 10)
}

// Acquire renews only this Actor/Workspace incarnation's lease using optimistic
// concurrency. until is a fixed Actor deadline, not a sliding run limit.
// The returned false means owner policy or deletion refused admission.
func Acquire(ctx context.Context, kube client.Client, reader client.Reader, workspace *workspacesv1alpha1.Workspace, actor *workspacesv1alpha1.Actor, now, until time.Time, opts ...Option) (bool, error) {
	settings := options{duration: Duration}
	for _, opt := range opts {
		opt(&settings)
	}

	if settings.duration <= 0 {
		return false, errors.New("executor lease duration must be positive")
	}

	admitted := false
	err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		var current workspacesv1alpha1.Workspace

		err := reader.Get(ctx, client.ObjectKeyFromObject(workspace), &current)
		if err != nil {
			return fmt.Errorf("read executor Workspace: %w", err)
		}

		admitted = false

		if current.UID != workspace.UID || current.DeletionTimestamp != nil || current.Spec.IsTemporary() ||
			(current.Spec.DesiredState == workspacesv1alpha1.WorkspaceDesiredStateSuspended && !CanWake(&current)) || !now.Before(until) {
			return nil
		}

		if current.Spec.MaxRunDuration != nil && current.Spec.MaxRunDuration.Duration > 0 && current.Status.RunningSince != nil {
			until = minTime(until, current.Status.RunningSince.Add(current.Spec.MaxRunDuration.Duration))
			if !now.Before(until) {
				return nil
			}
		}

		before := current.DeepCopy()
		key := leasePrefix + string(actor.UID)

		var previous lease
		if raw := current.Annotations[key]; raw != "" {
			err := json.Unmarshal([]byte(raw), &previous)
			if err != nil {
				return fmt.Errorf("decode executor lease: %w", err)
			}

			if previous.ActorUID == actor.UID && previous.WorkspaceUID == current.UID {
				until = minTime(until, previous.Until.Time)
				if !now.Before(until) {
					return nil
				}

				if previous.ExpiresAt.After(now.Add(settings.duration/2)) && !previous.ExpiresAt.After(minTime(now.Add(settings.duration), until)) {
					admitted = true
					return nil
				}
			}
		}

		value := lease{
			ActorName:    actor.Name,
			ActorUID:     actor.UID,
			WorkspaceUID: current.UID,
			ExpiresAt:    metav1.NewTime(minTime(now.Add(settings.duration), until)),
			Until:        metav1.NewTime(until),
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

// Release removes only this Actor's lease, preserving concurrent users. A
// replacement Workspace never inherits or releases another incarnation's lease.
func Release(ctx context.Context, kube client.Client, reader client.Reader, key client.ObjectKey, actorUID types.UID) error {
	err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		var workspace workspacesv1alpha1.Workspace

		err := reader.Get(ctx, key, &workspace)
		if err != nil {
			return client.IgnoreNotFound(err)
		}

		annotation := leasePrefix + string(actorUID)
		if workspace.Annotations[annotation] == "" {
			return nil
		}

		before := workspace.DeepCopy()
		delete(workspace.Annotations, annotation)

		return kube.Patch(ctx, &workspace, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
	})

	return err
}

// Sweep removes expired, terminal, deleted, or replaced Actor leases and
// returns the earliest valid expiry. API failures preserve the leases and fail
// the lifecycle pass closed. The caller uses the same Workspace version when
// applying idle policy, so a concurrent acquisition conflicts with suspension.
func Sweep(ctx context.Context, kube client.Client, reader client.Reader, workspace *workspacesv1alpha1.Workspace, now time.Time) (time.Time, error) {
	before := workspace.DeepCopy()

	var next time.Time

	for key, raw := range workspace.Annotations {
		if !strings.HasPrefix(key, leasePrefix) {
			continue
		}

		var value lease

		err := json.Unmarshal([]byte(raw), &value)
		if err != nil {
			return time.Time{}, fmt.Errorf("decode executor lease: %w", err)
		}

		live := value.WorkspaceUID == workspace.UID && now.Before(value.ExpiresAt.Time) && now.Before(value.Until.Time)
		if live {
			var actor workspacesv1alpha1.Actor

			err := reader.Get(ctx, client.ObjectKey{Namespace: workspace.Namespace, Name: value.ActorName}, &actor)
			if err != nil && !apierrors.IsNotFound(err) {
				return time.Time{}, fmt.Errorf("read executor lease owner: %w", err)
			}

			live = err == nil && actor.UID == value.ActorUID && actor.DeletionTimestamp == nil && !actor.Status.Phase.IsTerminal()
		}

		if !live {
			delete(workspace.Annotations, key)
			continue
		}

		if next.IsZero() || value.ExpiresAt.Before(&metav1.Time{Time: next}) {
			next = value.ExpiresAt.Time
		}
	}

	if len(before.Annotations) != len(workspace.Annotations) {
		err := kube.Patch(ctx, workspace, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
		if err != nil {
			return time.Time{}, fmt.Errorf("sweep executor leases: %w", err)
		}
	}

	return next, nil
}

func minTime(left, right time.Time) time.Time {
	if left.Before(right) {
		return left
	}

	return right
}
