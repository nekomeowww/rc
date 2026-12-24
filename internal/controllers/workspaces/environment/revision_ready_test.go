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
	"k8s.io/apimachinery/pkg/api/meta"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

// ROOT CAUSE:
//
// actRevisionReady recorded an activation-only revision on the blank
// revision's PVC while the first build of spec.envSpec was still
// outstanding. The new revision 2 was no longer the blank revision, so
// RevisionReady reported Built and Ready became True although Built was
// False with EnvSpecNotFound and nothing was ever built.
//
// actRevisionReady no longer records an activation-only revision while an
// EnvSpec Environment only has its blank revision.
func TestRevisionReady(t *testing.T) {
	t.Parallel()

	t.Run("records no activation revision before the first build", func(t *testing.T) {
		t.Parallel()

		env := newRegressionEnvironment("activation-before-build")
		withRegressionEnvSpec(env)
		env.Spec.PathPrepend = []string{"/opt/tools/bin"}
		fixture := newRegressionFixture(t, env, boundClaim(t, env, env.Status.CurrentVolumeClaimName))
		r := fixture.reconciler(fixture.server)

		for range 2 {
			require.NoError(t, fixture.reconcile(r))
		}

		persisted := fixture.environment()
		assert.Equal(t, int64(1), persisted.Status.CurrentRevision, "the blank revision stays current")

		built := meta.FindStatusCondition(persisted.Status.Conditions, condBuilt)
		require.NotNil(t, built)
		assert.Equal(t, workspacesv1alpha1.EnvironmentReasonEnvSpecNotFound, built.Reason)
		assert.False(t, meta.IsStatusConditionTrue(persisted.Status.Conditions, condRevisionReady), "nothing was built")
		assert.False(t, meta.IsStatusConditionTrue(persisted.Status.Conditions, condReady), "nothing was built")
	})
}
