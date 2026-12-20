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

package warmpods_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/warmpods"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

func TestWarmPods(t *testing.T) {
	t.Parallel()

	const testNamespace = "default"

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	pool := &workspacesv1alpha1.WorkspaceWarmPool{Name: "pool-a", Namespace: testNamespace, UID: "pool-uid"}
	ws := &workspacesv1alpha1.Workspace{Name: "ws-1", Namespace: testNamespace, UID: "ws-uid"}

	available := &corev1.Pod{
		Name:      "pool-a-1",
		Namespace: testNamespace,
		Labels: map[string]string{
			warmpods.PoolNameLabel: pool.Name,
			warmpods.StateLabel:    warmpods.StateAvailable,
		},
		Spec: corev1.PodSpec{
			Volumes: []corev1.Volume{
				{
					Name:                  rcplatform.HomeVolumeName,
					PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "pool-a-1-home"},
				},
				{
					Name:                  rcplatform.DockerDataVolumeName,
					PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "pool-a-1-docker"},
				},
			},
		},
	}
	claimed := &corev1.Pod{
		Name:      "pool-a-2",
		Namespace: testNamespace,
		Labels: map[string]string{
			workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name,
			warmpods.PoolNameLabel:                     pool.Name,
			warmpods.StateLabel:                        warmpods.StateClaimed,
		},
		OwnerReferences: []metav1.OwnerReference{
			{
				APIVersion: workspacesv1alpha1.GroupVersion.String(),
				Kind:       "Workspace",
				Name:       ws.Name,
				UID:        ws.UID,
				Controller: new(true),
			},
		},
	}

	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(available, claimed).Build()
	session := reconcilex.NewSession(t.Context(), reconcilex.NewKube(kubeClient))

	listed, err := warmpods.FindManyAvailableLiveIn(session, pool)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, available.Name, listed[0].Name)
	assert.Equal(t, "pool-a-1-home", warmpods.HomeClaimName(&listed[0]))
	assert.Equal(t, "pool-a-1-docker", warmpods.DockerClaimName(&listed[0]))

	gotClaimed, err := warmpods.FindOneClaimedLiveOf(session, ws)
	require.NoError(t, err)
	require.NotNil(t, gotClaimed)
	assert.Equal(t, claimed.Name, gotClaimed.Name)

	noneClaimed, err := warmpods.FindOneClaimedLiveOf(session, &workspacesv1alpha1.Workspace{Name: "other", Namespace: testNamespace})
	require.NoError(t, err)
	assert.Nil(t, noneClaimed)

	// Stale RV returns (false, nil) without deleting the Pod.
	stale := listed[0].DeepCopy()
	stale.ResourceVersion = "99999"
	deleted, err := warmpods.DeleteWithRV(session, stale)
	require.NoError(t, err)
	assert.False(t, deleted)

	// Matching RV deletes the Pod.
	deleted, err = warmpods.DeleteWithRV(session, &listed[0])
	require.NoError(t, err)
	assert.True(t, deleted)
}
