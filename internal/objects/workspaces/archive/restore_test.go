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

package archive

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

func TestInjectRestoreInitContainer(t *testing.T) {
	t.Parallel()

	t.Run("no-ops when plan is nil", func(t *testing.T) {
		t.Parallel()

		pod := new(corev1.Pod)
		InjectRestoreInitContainer(pod, nil)
		assert.Empty(t, pod.Spec.InitContainers)
		assert.Empty(t, pod.Spec.Volumes)
	})

	t.Run("inserts restore-home after mount-home for block volumes", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			Spec: corev1.PodSpec{
				InitContainers: []corev1.Container{
					{Name: "mount-home"},
					{Name: "other-init"},
				},
			},
		}
		InjectRestoreInitContainer(pod, &RestorePlan{
			Target: Target{
				Bucket: testBucket,
				Region: testRegion,
				Prefix: testArchivePrefix,
			},
			SecretName:      "ws-1-archive-creds",
			HomeBlockVolume: true,
		})

		require.Len(t, pod.Spec.InitContainers, 3)
		assert.Equal(t, RestoreInitName, pod.Spec.InitContainers[1].Name)
		assert.True(t, PodHasRestoreInitContainer(pod))
		require.Len(t, pod.Spec.Volumes, 1)
		assert.Equal(t, KopiaTmpVolumeName, pod.Spec.Volumes[0].Name)
	})

	t.Run("prepends restore-home for filesystem volumes and merges pull secrets without duplicating kopia-tmp", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			Spec: corev1.PodSpec{
				ImagePullSecrets: []corev1.LocalObjectReference{
					{Name: "ws-secret"},
				},
				Volumes: []corev1.Volume{
					{Name: KopiaTmpVolumeName},
				},
				InitContainers: []corev1.Container{
					{Name: "seed-home"},
				},
			},
		}
		InjectRestoreInitContainer(pod, &RestorePlan{
			Target: Target{
				Bucket:     testBucket,
				Region:     testRegion,
				Prefix:     "cluster/default/ws-1",
				SnapshotID: "snap-1",
			},
			SecretName: "ws-1-archive-creds",
			Config: Config{
				KopiaExtraArgs: []string{
					"--parallel=6",
				},
			},
			Override: &workspacesv1alpha1.StorageArchiveSpec{
				ImagePullSecrets: []corev1.LocalObjectReference{
					{Name: "archive-secret"},
				},
			},
		})

		require.Len(t, pod.Spec.InitContainers, 2)
		assert.Equal(t, RestoreInitName, pod.Spec.InitContainers[0].Name)
		assert.Equal(t, []string{"--parallel=6"}, pod.Spec.InitContainers[0].Args)
		assert.Len(t, pod.Spec.Volumes, 1)
		assert.Equal(t, []corev1.LocalObjectReference{
			{Name: "ws-secret"},
			{Name: "archive-secret"},
		}, pod.Spec.ImagePullSecrets)
	})
}
