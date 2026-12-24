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
	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
)

// ROOT CAUSE:
//
// WorkspaceEnvironmentReconciler read only static RunnerImage fields and
// ignored r.Config (managerConfig). When a WorkspaceEnvironment was created
// without spec.image, status.currentImage fell back to stale defaults instead
// of managerConfig.config.runtime.runnerImage.
//
// Read runtime images from r.Config for Linux and Windows defaults.
func TestEnvironmentImageDefaults(t *testing.T) {
	t.Parallel()

	const (
		linuxImage   = "example.com/runner:linux"
		windowsImage = "example.com/runner:windows"
		customImage  = "example.com/runner:custom"
	)

	store := workspacetest.NewManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
		cfg.Runtime.RunnerImage = linuxImage
		cfg.Runtime.WindowsRunnerImage = windowsImage
	})

	for _, tc := range []struct {
		name  string
		os    corev1.OSName
		image string
		want  string
	}{
		{
			name: "uses the configured Linux runner",
			want: linuxImage,
		},
		{
			name: "uses the configured Windows runner",
			os:   corev1.Windows,
			want: windowsImage,
		},
		{
			name:  "preserves an explicit image",
			image: customImage,
			want:  customImage,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := &workspacesv1alpha1.WorkspaceEnvironment{
				Name:      "default-image-env",
				Namespace: testNamespace,
				UID:       "default-image-env-uid",
				Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
					OS:    tc.os,
					Image: tc.image,
					Storage: workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("5Gi"),
					},
				},
			}
			kube := k8stest.NewFakeClientBuilder(t, env).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
				WithIndex(&workspacesv1alpha1.Workspace{}, ReferenceIndexField, extractWorkspaceRefs).
				WithStatusSubresource(env, &corev1.PersistentVolumeClaim{}).
				Build()
			reconciler := &WorkspaceEnvironmentReconciler{
				Client: kube,
				Scheme: kube.Scheme(),
				Config: store,
			}
			key := client.ObjectKeyFromObject(env)
			_, err := reconciler.Reconcile(t.Context(), reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.NoError(t, kube.Get(t.Context(), key, env))
			assert.Equal(t, tc.want, env.Status.CurrentImage)
		})
	}
}

// ROOT CAUSE:
// An observed PVC with no volumeMode was rejected even when the request
// matched the Kubernetes Filesystem default (#526).
func TestEnvironmentStorageShape(t *testing.T) {
	t.Parallel()

	env := new(workspacesv1alpha1.WorkspaceEnvironment)
	env.Spec.Storage.VolumeMode = new(corev1.PersistentVolumeFilesystem)
	claim := environmentVolumeClaim(env, "draft", "")
	claim.Spec.VolumeMode = nil
	assert.True(t, workspaceobj.EnvironmentStorageShapeMatches(claim, env.Spec.Storage))
	env.Spec.Storage.VolumeMode = new(corev1.PersistentVolumeBlock)
	assert.False(t, workspaceobj.EnvironmentStorageShapeMatches(claim, env.Spec.Storage))
}
