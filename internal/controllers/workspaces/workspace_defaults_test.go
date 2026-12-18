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

package workspaces

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

const (
	testDefaultsNamespace    = "defaults-ns"
	testDefaultsRuntimeClass = "kata-defaults"
	testDefaultsRunnerImage  = "ghcr.io/example/runner:test"
)

func TestWorkspaceDockerDefaultEnabled(t *testing.T) {
	t.Parallel()

	defaultOn := workspaceobj.DockerConfig{
		DefaultEnabled: true,
		RuntimeClass:   testDefaultsRuntimeClass,
	}

	t.Run("inherits cluster default when spec.docker is omitted", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "ws-default",
			Namespace: testDefaultsNamespace,
		}

		r := &WorkspaceReconciler{Docker: defaultOn}
		assert.True(t, r.staticManagerConfig(ws).DockerEnabled().ToValue())

		r.Docker.DefaultEnabled = false
		assert.False(t, r.staticManagerConfig(ws).DockerEnabled().ToValue())
	})

	t.Run("explicit spec.docker.enabled=false opts out of cluster default", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "ws-opt-out",
			Namespace: testDefaultsNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
					Enabled: false,
				},
			},
		}

		r := &WorkspaceReconciler{Docker: defaultOn}
		assert.False(t, r.staticManagerConfig(ws).DockerEnabled().ToValue())
	})

	t.Run("non-Linux Workspace ignores cluster defaultEnabled when spec.docker is omitted", func(t *testing.T) {
		t.Parallel()

		r := &WorkspaceReconciler{
			Docker: defaultOn,
		}
		rt, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Windows})
		require.NoError(t, err)

		ws := &workspacesv1alpha1.Workspace{
			Name:      "ws-win",
			Namespace: testDefaultsNamespace,
		}
		resolved := &workspaceobj.ResolvedWorkspace{Runtime: rt}

		reason, msg, err := r.reconcileWorkspaceDocker(t.Context(), ws, resolved)
		require.NoError(t, err)
		assert.Empty(t, reason)
		assert.Empty(t, msg)
		assert.Nil(t, resolved.Docker)
	})
}

func TestWorkspaceDefaultWarmPoolAndPoolDockerDefault(t *testing.T) {
	t.Parallel()

	defaultOn := workspaceobj.DockerConfig{
		DefaultEnabled: true,
		RuntimeClass:   testDefaultsRuntimeClass,
	}

	t.Run("resolves defaultWarmPool when spec.warmPoolRef is omitted", func(t *testing.T) {
		t.Parallel()

		rt, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
		require.NoError(t, err)

		ws := &workspacesv1alpha1.Workspace{
			Name:      "ws-blank",
			Namespace: testDefaultsNamespace,
		}
		resolved := &workspaceobj.ResolvedWorkspace{
			Runtime: rt,
			Image:   testDefaultsRunnerImage,
		}

		assert.Equal(t, "pool-default", workspaceobj.WorkspaceWarmPoolName(ws, "pool-default"))
		assert.True(t, workspaceobj.WorkspaceEligibleForWarmPool(ws, resolved, "pool-default"))
		assert.False(t, workspaceobj.WorkspaceEligibleForWarmPool(ws, resolved, ""))

		ws.Spec.WarmPoolRef = &workspacesv1alpha1.LocalReference{Name: "pool-explicit"}
		assert.Equal(t, "pool-explicit", workspaceobj.WorkspaceWarmPoolName(ws, "pool-default"))
	})

	t.Run("warm pool inherits docker.defaultEnabled and matches Workspace", func(t *testing.T) {
		t.Parallel()

		pool := &workspacesv1alpha1.WorkspaceWarmPool{}
		rec := &WorkspaceWarmPoolReconciler{Docker: defaultOn}
		assert.True(t, rec.resolveManagerConfig(t.Context(), pool).DockerEnabled().ToValue())

		pool.Spec.Docker = &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: false}
		assert.False(t, rec.resolveManagerConfig(t.Context(), pool).DockerEnabled().ToValue())

		res := corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("1"),
				corev1.ResourceMemory: resource.MustParse("1Gi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("1"),
				corev1.ResourceMemory: resource.MustParse("1Gi"),
			},
		}
		runtimeRes, dockerRes := rcplatform.SplitDockerResources(res)
		candidate := &corev1.Pod{
			Spec: corev1.PodSpec{
				RuntimeClassName: new(testDefaultsRuntimeClass),
				InitContainers: []corev1.Container{
					{
						Name: rcplatform.DockerContainerName,
						SecurityContext: &corev1.SecurityContext{
							Privileged: new(true),
						},
						Resources: dockerRes,
					},
				},
				Containers: []corev1.Container{
					{
						Name:      "rc-kube",
						Image:     testDefaultsRunnerImage,
						Resources: runtimeRes,
					},
				},
			},
		}
		ws := &workspacesv1alpha1.Workspace{}
		r := &WorkspaceReconciler{Docker: defaultOn}
		cfg := r.staticManagerConfig(ws)
		resolved := plannedWarmWorkspace(t, ws, testRCPlatform(t), testDefaultsRunnerImage, cfg)

		assert.True(t, workspaceobj.WarmPodMatchesWorkspace(candidate, resolved, res))

		ws.Spec.Docker = &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: false}
		resolved = plannedWarmWorkspace(t, ws, testRCPlatform(t), testDefaultsRunnerImage, r.staticManagerConfig(ws))
		assert.False(t, workspaceobj.WarmPodMatchesWorkspace(candidate, resolved, res))
	})
}

// ROOT CAUSE:
//
// WorkspaceDockerSpec.Enabled previously had `json:"enabled,omitempty"` alongside
// `+kubebuilder:default=true`. When a Go client (such as `rcctl workspace create --docker=false`)
// serialized `&WorkspaceDockerSpec{Enabled: false}`, Go omitted `enabled` and emitted `{}`,
// causing the Kubernetes API server to default `spec.docker.enabled` back to `true`.
//
// Removing `omitempty` from `Enabled` guarantees `"enabled":false` is emitted on the wire
// whenever `spec.docker` is non-nil, while `spec.docker == nil` remains omitted.
func TestWorkspaceDockerSpecJSONPreservesExplicitFalse(t *testing.T) {
	t.Parallel()

	raw, err := json.Marshal(&workspacesv1alpha1.WorkspaceDockerSpec{Enabled: false})
	require.NoError(t, err)
	assert.JSONEq(t, `{"enabled":false}`, string(raw))
}
