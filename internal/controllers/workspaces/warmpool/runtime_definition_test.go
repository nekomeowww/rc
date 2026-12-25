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

package warmpoolctrl

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/utils/ptr"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
)

func TestWarmPoolRolloutEvalContextPrecedence(t *testing.T) {
	t.Parallel()

	store := workspacetest.NewManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
		cfg.Docker.RuntimeClass = "docker-rc"
		cfg.Defaults.Workspace.RuntimeClassName = "default-rc"
		cfg.Defaults.Workspace.Docker = &managerconfig.DockerDefaults{Enabled: ptr.To(true)}
	})

	view := store.Current().Resolved()

	t.Run("ExplicitRuntimeClassWinsOverDockerRuntimeClass", func(t *testing.T) {
		t.Parallel()

		pool := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:      "pool-explicit-rc",
			Namespace: testNamespace,
			UID:       "pool-explicit-rc-uid",
			Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
				RuntimeClassName: ptr.To("gvisor"),
			},
		}

		evalCtx := view.ForWarmPool(pool)
		assert.Equal(t, "gvisor", evalCtx.RuntimeClassName().ToValue())
	})

	t.Run("DockerRuntimeClassWinsOverDefault", func(t *testing.T) {
		t.Parallel()

		pool := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:      "pool-docker-rc",
			Namespace: testNamespace,
			UID:       "pool-docker-rc-uid",
		}

		evalCtx := view.ForWarmPool(pool)
		assert.Equal(t, "docker-rc", evalCtx.RuntimeClassName().ToValue())
	})

	t.Run("DefaultRuntimeClassFallback", func(t *testing.T) {
		t.Parallel()

		pool := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:      "pool-default-rc",
			Namespace: testNamespace,
			UID:       "pool-default-rc-uid",
			Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: false},
			},
		}

		evalCtx := view.ForWarmPool(pool)
		assert.Equal(t, "default-rc", evalCtx.RuntimeClassName().ToValue())
	})
}
