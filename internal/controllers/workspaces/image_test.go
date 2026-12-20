package workspaces

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
)

const (
	testUpgradedImage       = "ghcr.io/example/rc/runner:upgraded"
	testUpgradedRunnerImage = "ghcr.io/example/rc/runner:next"
)

// runtimeContainerImage returns the image of the rc-kube container of the
// Workspace runtime Pod.
func (fixture *admissionFixture) runtimeContainerImage(t *testing.T) string {
	t.Helper()

	pod := new(corev1.Pod)
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), pod))

	for _, container := range pod.Spec.Containers {
		if container.Name == workspaceobj.RuntimeContainerName {
			return container.Image
		}
	}

	require.Fail(t, "the runtime Pod has no rc-kube container")

	return ""
}

func (fixture *admissionFixture) outdated(t *testing.T) *metav1.Condition {
	t.Helper()

	condition := meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionOutdated)
	require.NotNil(t, condition)

	return condition
}

func (fixture *admissionFixture) update(t *testing.T, change func(*workspacesv1alpha1.Workspace)) {
	t.Helper()
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), fixture.workspace))
	change(fixture.workspace)

	fixture.workspace.Generation++ // The fake client does not advance generation.
	require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))
}

// suspend stops the runtime Pod and confirms the suspension.
func (fixture *admissionFixture) suspend(t *testing.T) {
	t.Helper()
	fixture.update(t, func(workspace *workspacesv1alpha1.Workspace) {
		workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
	})
	fixture.reconcile(t)
	fixture.reconcile(t)
	err := fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), new(corev1.Pod))
	require.True(t, apierrors.IsNotFound(err), "the suspended Workspace has no runtime Pod")
	require.Equal(t, workspaceobj.ReasonSuspended, fixture.ready(t).Reason)
}

func (fixture *admissionFixture) start(t *testing.T) {
	t.Helper()
	fixture.update(t, func(workspace *workspacesv1alpha1.Workspace) {
		workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
	})
	fixture.reconcile(t)
}

func TestWorkspaceImage(t *testing.T) {
	t.Parallel()

	t.Run("waits for the next start to apply a change", func(t *testing.T) {
		t.Parallel()
		fixture := newAdmissionFixture(t, true)
		fixture.reconcile(t)
		require.Equal(t, testRuntimeImage, fixture.runtimeContainerImage(t))
		require.Equal(t, testRuntimeImage, fixture.workspace.Status.RuntimeImage)

		pod := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), pod))

		fixture.update(t, func(workspace *workspacesv1alpha1.Workspace) {
			workspace.Spec.Image = testUpgradedImage
		})
		fixture.reconcile(t)

		running := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), running), "an image change does not replace the running Pod")
		assert.Equal(t, pod.UID, running.UID)
		assert.Equal(t, testRuntimeImage, fixture.runtimeContainerImage(t))
		assert.Equal(t, testRuntimeImage, fixture.workspace.Status.RuntimeImage, "status keeps the image of the running Pod")
		outdated := fixture.outdated(t)
		assert.Equal(t, metav1.ConditionTrue, outdated.Status)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonImageChangePending, outdated.Reason)
		assert.Contains(t, outdated.Message, testUpgradedImage)

		fixture.suspend(t)
		assert.Equal(t, testRuntimeImage, fixture.workspace.Status.RuntimeImage, "a suspended Workspace records the change only when it starts")
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonImageChangePending, fixture.outdated(t).Reason)

		fixture.start(t)
		assert.Equal(t, testUpgradedImage, fixture.runtimeContainerImage(t), "the next runtime Pod uses the new image")
		assert.Equal(t, testUpgradedImage, fixture.workspace.Status.RuntimeImage)
		outdated = fixture.outdated(t)
		assert.Equal(t, metav1.ConditionFalse, outdated.Status)
		assert.Equal(t, "Current", outdated.Reason)

		// Rollback is the same operation in the other direction.
		fixture.suspend(t)
		fixture.update(t, func(workspace *workspacesv1alpha1.Workspace) {
			workspace.Spec.Image = testRuntimeImage
		})
		fixture.start(t)
		assert.Equal(t, testRuntimeImage, fixture.runtimeContainerImage(t))
		assert.Equal(t, testRuntimeImage, fixture.workspace.Status.RuntimeImage)
	})

	t.Run("follows the base runner image without spec.image", func(t *testing.T) {
		t.Parallel()
		fixture := newAdmissionFixture(t, true)
		fixture.update(t, func(workspace *workspacesv1alpha1.Workspace) {
			workspace.Spec.Image = ""
		})
		fixture.reconcile(t)
		require.Equal(t, testRunnerImage, fixture.runtimeContainerImage(t))
		require.Equal(t, testRunnerImage, fixture.workspace.Status.RuntimeImage)

		// A controller upgrade changes --runner-image.
		fixture.reconciler.Config = newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
			cfg.Runtime.RunnerImage = testUpgradedRunnerImage
		})
		fixture.reconcile(t)
		assert.Equal(t, testRunnerImage, fixture.runtimeContainerImage(t), "a new base image does not replace the running Pod")
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonImageChangePending, fixture.outdated(t).Reason)

		fixture.suspend(t)
		fixture.start(t)
		assert.Equal(t, testUpgradedRunnerImage, fixture.runtimeContainerImage(t))
		assert.Equal(t, testUpgradedRunnerImage, fixture.workspace.Status.RuntimeImage)
		assert.Equal(t, metav1.ConditionFalse, fixture.outdated(t).Status)
	})

	t.Run("applies a change to a replacement Pod", func(t *testing.T) {
		t.Parallel()
		fixture := newAdmissionFixture(t, true)
		fixture.reconcile(t)
		fixture.update(t, func(workspace *workspacesv1alpha1.Workspace) {
			workspace.Spec.Image = testUpgradedImage
		})
		fixture.reconcile(t)
		require.Equal(t, testRuntimeImage, fixture.runtimeContainerImage(t))

		// A Pod that is gone for another reason, such as an eviction, is
		// replaced on the desired image.
		pod := &corev1.Pod{Name: fixture.workspace.Name, Namespace: fixture.workspace.Namespace}
		require.NoError(t, fixture.client.Delete(fixture.ctx, pod))
		fixture.reconcile(t)
		assert.Equal(t, testUpgradedImage, fixture.runtimeContainerImage(t))
		assert.Equal(t, testUpgradedImage, fixture.workspace.Status.RuntimeImage)
	})

	t.Run("keeps the captured image of an Environment clone", func(t *testing.T) {
		t.Parallel()
		requirements := require.New(t)
		scheme := runtime.NewScheme()
		requirements.NoError(corev1.AddToScheme(scheme))
		requirements.NoError(workspacesv1alpha1.AddToScheme(scheme))

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name: "prepared", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image: testUpgradedImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass,
					Size:             resource.MustParse("1Gi"),
				},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				CurrentRevision:        2,
				CurrentImage:           testUpgradedImage,
				CurrentVolumeClaimName: "prepared-2",
				Conditions: []metav1.Condition{
					{
						Type:   workspacesv1alpha1.WorkspaceEnvironmentConditionReady,
						Status: metav1.ConditionTrue,
						Reason: testWorkspaceReadyReason,
					},
				},
			},
		}
		workspace := &workspacesv1alpha1.Workspace{
			Name: "cloned", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Environments: []workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: environment.Name}},
				Image:        testUpgradedImage,
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				RuntimeImage: testRuntimeImage,
				Environments: []workspacesv1alpha1.PinnedEnvironment{{
					Name:     environment.Name,
					Revision: 1,
				}},
			},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(environment, workspace).Build()
		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.Runtime.RunnerImage = testUpgradedRunnerImage
			}),
		}

		resolved, err := resolveWorkspaceBase(context.Background(), reconciler, workspace)
		requirements.NoError(err)
		assert.Equal(t, testRuntimeImage, resolved.Image, "an Environment clone keeps the image captured at creation")
		assert.Empty(t, resolved.DesiredImage, "spec.image and the base image do not apply to an Environment clone")
		assert.False(t, resolved.ImageChangePending())
		assert.True(t, resolved.Outdated, "the newer Environment image is reported as Outdated")
	})
}

func TestWorkspaceImagePullOptions(t *testing.T) {
	t.Parallel()

	workspace := &workspacesv1alpha1.Workspace{
		Name:      "pull-options-ws",
		Namespace: testNamespace,
		UID:       types.UID("uid-pull-options"),
		Spec: workspacesv1alpha1.WorkspaceSpec{
			Image:           "registry.example.com/workspace:v1",
			ImagePullPolicy: corev1.PullIfNotPresent,
			ImagePullSecrets: []corev1.LocalObjectReference{
				{Name: "regcred"},
			},
		},
	}
	resolved := &workspaceobj.ResolvedWorkspace{
		Image:         workspace.Spec.Image,
		HomeClaimName: "workspace-pull-options-ws-home",
		RCKubeImage:   "registry.example.com/rc-kube:v1",
	}

	pod, err := workspaceobj.BuildRuntimePod(workspace, resolved)
	require.NoError(t, err)
	require.Len(t, pod.Spec.Containers, 1)
	assert.Equal(t, corev1.PullIfNotPresent, pod.Spec.Containers[0].ImagePullPolicy)
	assert.Equal(t, []corev1.LocalObjectReference{{Name: "regcred"}}, pod.Spec.ImagePullSecrets)

	hashWithPullOpts := pod.Annotations[workspaceobj.WorkspaceTopologyAnnotation]
	require.NotEmpty(t, hashWithPullOpts)

	workspaceDefault := workspace.DeepCopy()
	workspaceDefault.Spec.ImagePullPolicy = ""
	workspaceDefault.Spec.ImagePullSecrets = nil

	defaultPod, err := workspaceobj.BuildRuntimePod(workspaceDefault, resolved)
	require.NoError(t, err)
	assert.Empty(t, defaultPod.Spec.Containers[0].ImagePullPolicy)
	assert.Empty(t, defaultPod.Spec.ImagePullSecrets)
	assert.NotEqual(t, hashWithPullOpts, defaultPod.Annotations[workspaceobj.WorkspaceTopologyAnnotation], "topology hash should reflect pull policy/secret changes")
}
