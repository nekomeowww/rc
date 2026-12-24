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

package needypod

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

func TestNewDaemonDemand(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	executor := workspacesv1alpha1.Workspace{
		Name: "dev",
		Spec: workspacesv1alpha1.WorkspaceSpec{
			Needy: &workspacesv1alpha1.WorkspaceNeedy{
				Executor: &workspacesv1alpha1.WorkspaceNeedyExecutor{},
			},
		},
	}
	ended := func(completed time.Time, revoked bool) workspacesv1alpha1.Actor {
		actor := workspacesv1alpha1.Actor{
			Name: "review",
			Status: workspacesv1alpha1.ActorStatus{
				Phase:       workspacesv1alpha1.ActorPhaseSucceeded,
				RunnerName:  "actor-1",
				CompletedAt: &metav1.Time{Time: completed},
			},
		}
		if revoked {
			actor.Annotations = map[string]string{
				AnnotationCredentialRevoked: "true",
			}
		}

		return actor
	}

	t.Run("a namespace without executors or Actors needs no daemon", func(t *testing.T) {
		t.Parallel()

		plain := executor
		plain.Spec.Needy = nil
		demand := NewDaemonDemand([]workspacesv1alpha1.Workspace{plain}, nil, now)

		assert.False(t, demand.ShouldExist())
		assert.Zero(t, demand.DesiredReplicas())
		assert.Empty(t, demand.Executors)
	})

	t.Run("an executor Workspace keeps one replica", func(t *testing.T) {
		t.Parallel()

		demand := NewDaemonDemand([]workspacesv1alpha1.Workspace{executor}, nil, now)

		assert.Equal(t, int32(1), demand.DesiredReplicas())
		assert.Len(t, demand.Executors, 1)
		assert.True(t, demand.ScaleDownAt.IsZero())
	})

	t.Run("a deleting executor Workspace does not count", func(t *testing.T) {
		t.Parallel()

		deleting := executor
		deleting.DeletionTimestamp = &metav1.Time{Time: now}
		demand := NewDaemonDemand([]workspacesv1alpha1.Workspace{deleting}, nil, now)

		assert.False(t, demand.ShouldExist())
	})

	t.Run("a live Actor keeps the daemon", func(t *testing.T) {
		t.Parallel()

		demand := NewDaemonDemand(nil, []workspacesv1alpha1.Actor{{Name: "review"}}, now)

		assert.Equal(t, int32(1), demand.DesiredReplicas())
	})

	t.Run("an ended Actor keeps the daemon until its credential is revoked", func(t *testing.T) {
		t.Parallel()

		demand := NewDaemonDemand(nil, []workspacesv1alpha1.Actor{ended(now.Add(-time.Hour), false)}, now)

		assert.True(t, demand.ShouldExist())
		assert.True(t, demand.ScaleDownAt.IsZero(), "revocation has no deadline")
	})

	t.Run("a revoked ended Actor keeps the daemon for the grace", func(t *testing.T) {
		t.Parallel()

		demand := NewDaemonDemand(nil, []workspacesv1alpha1.Actor{ended(now, true)}, now)

		assert.True(t, demand.ShouldExist())
		assert.Equal(t, now.Add(DaemonGrace), demand.ScaleDownAt)
	})

	t.Run("an Actor ended longer than the grace ago does not count", func(t *testing.T) {
		t.Parallel()

		demand := NewDaemonDemand(nil, []workspacesv1alpha1.Actor{ended(now.Add(-DaemonGrace), true)}, now)

		assert.False(t, demand.ShouldExist())
	})
}
