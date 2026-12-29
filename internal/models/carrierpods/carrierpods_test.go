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

package carrierpods_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/models/carrierpods"
	"github.com/nekomeowww/rc/pkg/cliargs"
)

const testWorkspaceName = "ws-1"

const (
	testNamespace = "default"
	testNode      = "node-a"
	testImage     = "registry.example.com/rc-kube:test"
)

func testWorkspace() *workspacesv1alpha1.Workspace {
	return &workspacesv1alpha1.Workspace{
		Name:      testWorkspaceName,
		Namespace: testNamespace,
		UID:       "ws-1-uid",
		Spec: workspacesv1alpha1.WorkspaceSpec{
			ImagePullSecrets: []corev1.LocalObjectReference{
				{
					Name: "pull",
				},
			},
		},
	}
}

func testRuntimePod() *corev1.Pod {
	return &corev1.Pod{
		Name:      testWorkspaceName,
		Namespace: testNamespace,
		UID:       "runtime-uid",
		Spec: corev1.PodSpec{
			NodeName: testNode,
			Tolerations: []corev1.Toleration{
				{
					Key:      "dedicated",
					Operator: corev1.TolerationOpEqual,
					Value:    "agents",
					Effect:   corev1.TaintEffectNoSchedule,
				},
				{
					Key:      corev1.TaintNodeUnschedulable,
					Operator: corev1.TolerationOpExists,
					Effect:   corev1.TaintEffectNoSchedule,
				},
			},
		},
	}
}

func TestNew(t *testing.T) {
	t.Parallel()

	ws := testWorkspace()
	runtimePod := testRuntimePod()
	carrier := carrierpods.New(ws, runtimePod, carrierpods.Inputs{
		Name:   "ws-1-hot-0123456789",
		Claims: []string{"b-claim", "a-claim"},
		Image:  testImage,
	})

	t.Run("labels the carrier for its Workspace and refers to the runtime Pod", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, map[string]string{
			workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name,
			hotmount.CarrierLabel:                      hotmount.CarrierLabelValue,
		}, carrier.Labels)
		require.Len(t, carrier.OwnerReferences, 1)
		assert.Equal(t, runtimePod.UID, carrier.OwnerReferences[0].UID)
		assert.Nil(t, carrier.OwnerReferences[0].Controller, "the Workspace is the controller")
		assert.True(t, carrierpods.Serves(carrier, runtimePod))
		assert.False(t, carrierpods.Serves(carrier, &corev1.Pod{UID: "other"}))
	})

	t.Run("references every claim in sorted order and the control volume", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, []string{"a-claim", "b-claim"}, carrierpods.ClaimNames(carrier))
		require.Len(t, carrier.Spec.Volumes, 3)
		control := carrier.Spec.Volumes[0]
		assert.Equal(t, hotmount.ControlVolume, control.Name)
		require.NotNil(t, control.EmptyDir)
		assert.Equal(t, corev1.StorageMediumMemory, control.EmptyDir.Medium)
		assert.NotNil(t, control.EmptyDir.SizeLimit)
		assert.Equal(t, carrierpods.VolumeName("a-claim"), carrier.Spec.Volumes[1].Name)

		container := carrier.Spec.Containers[0]
		assert.Len(t, container.VolumeMounts, 3)
		assert.Equal(t, hotmount.ControlMountPath, container.VolumeMounts[0].MountPath)
	})

	t.Run("runs the rc-kube carrier subcommand with the release file", func(t *testing.T) {
		t.Parallel()

		container := carrier.Spec.Containers[0]
		assert.Equal(t, hotmount.CarrierContainer, container.Name)
		assert.Equal(t, testImage, container.Image)
		assert.Equal(t, []string{podmanifest.RCKubeImageExecutable}, container.Command)
		assert.Equal(t, hotmount.CarrierSubcommand, container.Args[0])

		release, found := cliargs.Lookup(container.Args, hotmount.ReleaseFileFlag)
		assert.True(t, found)
		assert.Equal(t, hotmount.ReleaseFilePath, release)
	})

	t.Run("passes Pod Security restricted", func(t *testing.T) {
		t.Parallel()

		spec := carrier.Spec
		assert.False(t, *spec.AutomountServiceAccountToken)
		assert.True(t, *spec.SecurityContext.RunAsNonRoot)
		assert.Equal(t, corev1.SeccompProfileTypeRuntimeDefault, spec.SecurityContext.SeccompProfile.Type)
		assert.Nil(t, spec.SecurityContext.FSGroup, "kubelet must not change Worktree ownership")

		security := spec.Containers[0].SecurityContext
		assert.False(t, *security.AllowPrivilegeEscalation)
		assert.True(t, *security.ReadOnlyRootFilesystem)
		assert.Equal(t, []corev1.Capability{"ALL"}, security.Capabilities.Drop)
		assert.Nil(t, security.Privileged)

		for _, volume := range spec.Volumes {
			assert.Nil(t, volume.HostPath, volume.Name)
		}
	})

	t.Run("pins the runtime node and tolerates its taints", func(t *testing.T) {
		t.Parallel()

		terms := carrier.Spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
		require.Len(t, terms, 1)
		assert.Equal(t, []corev1.NodeSelectorRequirement{
			{
				Key:      metav1.ObjectNameField,
				Operator: corev1.NodeSelectorOpIn,
				Values:   []string{testNode},
			},
		}, terms[0].MatchFields)

		keys := make([]string, 0, len(carrier.Spec.Tolerations))
		for _, toleration := range carrier.Spec.Tolerations {
			keys = append(keys, toleration.Key)
		}

		assert.Contains(t, keys, "dedicated")
		assert.Contains(t, keys, corev1.TaintNodeMemoryPressure)
		assert.Len(t, keys, 6, "the duplicate unschedulable toleration is removed")
		assert.Equal(t, ws.Spec.ImagePullSecrets, carrier.Spec.ImagePullSecrets)
		assert.Equal(t, int64(3600), *carrier.Spec.TerminationGracePeriodSeconds)
	})
}

func TestVolumeName(t *testing.T) {
	t.Parallel()

	t.Run("is a stable DNS label for a long claim name", func(t *testing.T) {
		t.Parallel()

		long := "worktree-" + strings.Repeat("a", 200)
		assert.Regexp(t, `^wt-[0-9a-f]{16}$`, carrierpods.VolumeName(long))
		assert.LessOrEqual(t, len(carrierpods.VolumeName(long)), 63)
		assert.NotEqual(t, carrierpods.VolumeName("a"), carrierpods.VolumeName("b"))
	})
}

func TestIsRunning(t *testing.T) {
	t.Parallel()

	t.Run("requires the Running phase and no deletion", func(t *testing.T) {
		t.Parallel()

		running := &corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodRunning}}
		assert.True(t, carrierpods.IsRunning(running))

		deleting := running.DeepCopy()
		deleting.DeletionTimestamp = new(metav1.Now())
		assert.False(t, carrierpods.IsRunning(deleting))
		assert.False(t, carrierpods.IsRunning(&corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodPending}}))
	})
}

func TestFindManyLiveOf(t *testing.T) {
	t.Parallel()

	t.Run("lists only the carriers of the Workspace", func(t *testing.T) {
		t.Parallel()

		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme))
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

		ws := testWorkspace()
		carrier := carrierpods.New(ws, testRuntimePod(), carrierpods.Inputs{Name: "ws-1-hot-a", Claims: []string{"a"}, Image: testImage})
		other := carrierpods.New(&workspacesv1alpha1.Workspace{Name: "ws-2", Namespace: testNamespace}, testRuntimePod(), carrierpods.Inputs{Name: "ws-2-hot-a", Claims: []string{"a"}, Image: testImage})
		plain := &corev1.Pod{
			Name:      testWorkspaceName,
			Namespace: testNamespace,
			Labels: map[string]string{
				workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name,
			},
		}

		kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(carrier, other, plain).Build()

		listed, err := carrierpods.FindManyLiveOf(t.Context(), kube, ws)
		require.NoError(t, err)
		require.Len(t, listed, 1)
		assert.Equal(t, carrier.Name, listed[0].Name)
	})
}
