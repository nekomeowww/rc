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

package environmentctrl

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// activeEdit returns a running WorkspaceExec that targets env.
func activeEdit(env *workspacesv1alpha1.WorkspaceEnvironment) *workspacesv1alpha1.WorkspaceExec {
	return &workspacesv1alpha1.WorkspaceExec{
		Name:      env.Name + "-edit",
		Namespace: env.Namespace,
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
				Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
				Name: env.Name,
			},
			Command:      []string{"true"},
			DesiredState: workspacesv1alpha1.WorkspaceExecDesiredStateRunning,
		},
		Status: workspacesv1alpha1.WorkspaceExecStatus{
			Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning,
		},
	}
}

// ROOT CAUSE:
//
// ensureDraft records the draft PVC name in status before it checks the
// owner, so a foreign PVC with the draft's name ends up in
// status.draftVolumeClaimName while DraftReady reports VolumeClaimConflict.
// ResizeStorage needs only StorageReady and expanded that foreign PVC to
// spec.storage.size.
//
// ResizeStorage now expands only a draft PVC this Environment controls.
func TestResizeStorage(t *testing.T) {
	t.Parallel()

	t.Run("does not expand a foreign PVC with the draft's name", func(t *testing.T) {
		t.Parallel()

		env := newRegressionEnvironment("resize-foreign-draft")
		current := boundClaim(t, env, env.Status.CurrentVolumeClaimName)
		foreign := environmentVolumeClaim(env, volumeclaim.Name(volumeclaim.EnvironmentDraft, env.Name, 2), env.Status.CurrentVolumeClaimName)
		foreign.OwnerReferences = nil
		foreign.Status.Phase = corev1.ClaimBound
		env.Spec.Storage.Size = resource.MustParse("20Gi")
		fixture := newRegressionFixture(t, env, current, foreign, activeEdit(env))

		require.NoError(t, fixture.reconcile(fixture.reconciler(fixture.server)))

		draftReady := meta.FindStatusCondition(fixture.environment().Status.Conditions, condDraftReady)
		require.NotNil(t, draftReady)
		assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimConflict, draftReady.Reason, "the foreign PVC is reported")

		persisted := new(corev1.PersistentVolumeClaim)
		require.True(t, fixture.exists(persisted, foreign.Name))
		size := persisted.Spec.Resources.Requests[corev1.ResourceStorage]
		assert.Equal(t, "10Gi", size.String(), "the foreign PVC keeps its size")
	})
}
