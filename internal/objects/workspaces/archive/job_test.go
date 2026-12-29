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
	"github.com/nekomeowww/rc/internal/k8s/podspec"
)

func TestBuildPushAndRestoreJobs(t *testing.T) {
	t.Parallel()

	ws := &workspacesv1alpha1.Workspace{
		Name:      testWorkspaceName,
		Namespace: testNamespace,
	}
	placement := podspec.Placement{
		NodeSelector: map[string]string{
			testPoolLabelKey: testPoolWorkersValue,
		},
		Tolerations: []corev1.Toleration{
			{
				Key:      "dedicated",
				Operator: corev1.TolerationOpEqual,
				Value:    "workspaces",
				Effect:   corev1.TaintEffectNoSchedule,
			},
		},
	}

	t.Run("builds ext4-block push and restore Jobs with distinct tolerations", func(t *testing.T) {
		t.Parallel()

		target := Target{
			Bucket:     testBucket,
			Region:     testRegion,
			Prefix:     testArchivePrefix,
			SnapshotID: NewExt4BlockSnapshotID("abc123").String(),
		}

		pushBlock := BuildPushJob(JobSpec{
			Workspace:       ws,
			HomeClaimName:   testHomeClaimName,
			HomeBlockVolume: true,
			RCKubeImage:     testRCKubeImage,
			Config:          Config{Format: FormatExt4Block},
			Target:          target,
			Placement:       placement,
		})
		assert.Equal(t, PushJobName(ws), pushBlock.Name)
		require.Len(t, pushBlock.Spec.Template.Spec.Containers, 1)
		assert.Equal(t, BlockPushContainerName, pushBlock.Spec.Template.Spec.Containers[0].Name)
		assert.True(t, IsBlockPushJob(pushBlock))
		assert.Contains(t, pushBlock.Spec.Template.Spec.Tolerations, corev1.Toleration{
			Key:      KarpenterDisruptedKey,
			Operator: corev1.TolerationOpExists,
			Effect:   corev1.TaintEffectNoSchedule,
		})

		restoreBlock := BuildRestoreJob(JobSpec{
			Workspace:       ws,
			HomeClaimName:   testHomeClaimName,
			HomeBlockVolume: true,
			RCKubeImage:     testRCKubeImage,
			Config:          Config{},
			Target:          target,
			Placement:       placement,
		})
		assert.Equal(t, RestoreJobName(ws), restoreBlock.Name)
		require.Len(t, restoreBlock.Spec.Template.Spec.Containers, 1)
		assert.Equal(t, BlockRestoreContainerName, restoreBlock.Spec.Template.Spec.Containers[0].Name)
		assert.Equal(t, placement.Tolerations, restoreBlock.Spec.Template.Spec.Tolerations)
	})

	t.Run("builds Kopia push and restore Jobs for filesystem and block volumes", func(t *testing.T) {
		t.Parallel()

		target := Target{
			Bucket:     testBucket,
			Region:     testRegion,
			Prefix:     testArchivePrefix,
			SnapshotID: "snap-kopia-1",
		}
		cfg := Config{
			KopiaExtraArgs: []string{
				testExtraArgOverrideOpt,
			},
			RestoreParallel: 12,
		}

		pushFS := BuildPushJob(JobSpec{
			Workspace:     ws,
			HomeClaimName: testHomeClaimName,
			RCKubeImage:   testRCKubeImage,
			Config:        cfg,
			Target:        target,
			Placement:     placement,
		})
		require.Len(t, pushFS.Spec.Template.Spec.Containers, 1)
		pushC := pushFS.Spec.Template.Spec.Containers[0]
		assert.Equal(t, kopiaPushContainerName, pushC.Name)
		assert.Equal(t, []string{testExtraArgOverrideOpt}, pushC.Args)
		assert.True(t, pushC.VolumeMounts[0].ReadOnly)
		assert.Empty(t, pushFS.Spec.Template.Spec.InitContainers)

		restoreBlockKopia := BuildRestoreJob(JobSpec{
			Workspace:       ws,
			HomeClaimName:   testHomeClaimName,
			HomeBlockVolume: true,
			RCKubeImage:     testRCKubeImage,
			Config:          cfg,
			Target:          target,
			Placement:       placement,
		})
		require.Len(t, restoreBlockKopia.Spec.Template.Spec.InitContainers, 1)
		assert.Equal(t, "mount-home", restoreBlockKopia.Spec.Template.Spec.InitContainers[0].Name)
		require.Len(t, restoreBlockKopia.Spec.Template.Spec.Containers, 1)
		restoreC := restoreBlockKopia.Spec.Template.Spec.Containers[0]
		assert.Equal(t, RestoreInitName, restoreC.Name)
		assert.Equal(t, []string{testExtraArgOverrideOpt}, restoreC.Args)
		assert.False(t, restoreC.VolumeMounts[0].ReadOnly)
		assert.Equal(t, placement.Tolerations, restoreBlockKopia.Spec.Template.Spec.Tolerations)
		require.NotNil(t, restoreBlockKopia.Spec.Template.Spec.SecurityContext)
		require.NotNil(t, restoreC.SecurityContext)
		assert.Equal(t, new(false), restoreC.SecurityContext.AllowPrivilegeEscalation)
	})
}

func BenchmarkArchiveJobs(b *testing.B) {
	ws := &workspacesv1alpha1.Workspace{
		Name:      "ws",
		Namespace: "bench",
	}
	target := Target{
		Bucket:     testBucket,
		Region:     testRegion,
		Prefix:     "cluster/bench/ws",
		SnapshotID: Ext4BlockSnapshotPrefix + "abc123",
	}
	cfg := Config{Format: FormatExt4Block}

	b.Run("push", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			BuildPushJob(JobSpec{
				Workspace:       ws,
				HomeClaimName:   "ws-home",
				HomeBlockVolume: true,
				RCKubeImage:     testRCKubeImage,
				Config:          cfg,
				Target:          target,
			})
		}
	})
	b.Run("restore", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			BuildRestoreJob(JobSpec{
				Workspace:       ws,
				HomeClaimName:   "ws-home",
				HomeBlockVolume: true,
				RCKubeImage:     testRCKubeImage,
				Config:          cfg,
				Target:          target,
			})
		}
	})
}
