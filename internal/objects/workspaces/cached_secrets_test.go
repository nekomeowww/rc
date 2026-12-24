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

package workspaces_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
)

const dataPlaneSecret = "data-plane"

func TestCachedUserSecretNames(t *testing.T) {
	t.Parallel()

	secretVar := func(name, secret string, optional bool) corev1.EnvVar {
		return corev1.EnvVar{
			Name: name,
			ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
				Name:     secret,
				Key:      "value",
				Optional: &optional,
			}},
		}
	}

	t.Run("lists secretRefs, required service variables, and the Data Plane token in spec order", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{Spec: workspacesv1alpha1.WorkspaceSpec{
			SecretRefs: []workspacesv1alpha1.LocalReference{{Name: "mounted"}, {Name: "shared"}},
			Env:        []corev1.EnvVar{secretVar("INHERITED", "inherited", false)},
			Services: []workspacesv1alpha1.WorkspaceService{{
				Name: "api",
				Env: []corev1.EnvVar{
					secretVar("TOKEN", "shared", false),
					secretVar("EXTRA", "optional", true),
					{Name: "PLAIN", Value: "value"},
				},
			}},
			DataPlane: &workspacesv1alpha1.WorkspaceDataPlaneSpec{
				Enabled:              true,
				AccessTokenSecretRef: &corev1.SecretKeySelector{Name: dataPlaneSecret},
			},
		}}

		assert.Equal(t, []string{"mounted", "shared", "inherited", dataPlaneSecret}, workspaceobj.CachedUserSecretNames(ws))
	})

	t.Run("leaves out spec.env without services and a disabled Data Plane", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{Spec: workspacesv1alpha1.WorkspaceSpec{
			Env: []corev1.EnvVar{secretVar("INHERITED", "inherited", false)},
			DataPlane: &workspacesv1alpha1.WorkspaceDataPlaneSpec{
				AccessTokenSecretRef: &corev1.SecretKeySelector{Name: dataPlaneSecret},
			},
		}}

		assert.Empty(t, workspaceobj.CachedUserSecretNames(ws))
	})
}
