package workspaces

import (
	"context"
	"errors"
	"testing"

	"github.com/nekomeowww/rc/internal/workspacemodel"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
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

func TestWorkspaceImageChangeWaitsForTheNextStart(t *testing.T) {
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
}

func TestWorkspaceWithoutImageFollowsTheBaseRunnerImage(t *testing.T) {
	t.Parallel()
	fixture := newAdmissionFixture(t, true)
	fixture.update(t, func(workspace *workspacesv1alpha1.Workspace) {
		workspace.Spec.Image = ""
	})
	fixture.reconcile(t)
	require.Equal(t, testRunnerImage, fixture.runtimeContainerImage(t))
	require.Equal(t, testRunnerImage, fixture.workspace.Status.RuntimeImage)

	// A controller upgrade changes --runner-image.
	fixture.reconciler.RunnerImage = testUpgradedRunnerImage
	fixture.reconcile(t)
	assert.Equal(t, testRunnerImage, fixture.runtimeContainerImage(t), "a new base image does not replace the running Pod")
	assert.Equal(t, workspacesv1alpha1.WorkspaceReasonImageChangePending, fixture.outdated(t).Reason)

	fixture.suspend(t)
	fixture.start(t)
	assert.Equal(t, testUpgradedRunnerImage, fixture.runtimeContainerImage(t))
	assert.Equal(t, testUpgradedRunnerImage, fixture.workspace.Status.RuntimeImage)
	assert.Equal(t, metav1.ConditionFalse, fixture.outdated(t).Status)
}

func TestWorkspaceImageChangeAppliesToAReplacementPod(t *testing.T) {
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
}

func TestEnvironmentWorkspaceKeepsItsCapturedImage(t *testing.T) {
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
	reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, RunnerImage: testUpgradedRunnerImage}

	resolved, err := (workspacemodel.EnvironmentQuery{Reader: reconciler.Client, LiveReader: reconciler.APIReader}).ResolveRuntimeInputs(context.Background(), workspace, reconciler.resolveManagerConfig(context.Background(), workspace))
	requirements.NoError(err)
	assert.Equal(t, testRuntimeImage, resolved.Image, "an Environment clone keeps the image captured at creation")
	assert.Empty(t, resolved.DesiredImage, "spec.image and the base image do not apply to an Environment clone")
	assert.False(t, resolved.ImageChangePending())
	assert.True(t, resolved.Outdated, "the newer Environment image is reported as Outdated")
}

func TestRuntimeImageCheckpoint(t *testing.T) {
	t.Parallel()
	// ROOT CAUSE:
	// The image checkpoint re-read by name and copied the earlier plan to a new
	// generation. A delayed reconcile could pin a superseded image and start it.
	// Compare the live Workspace with the one that selected the image first.
	t.Run("rejects a superseded image before starting a replacement", func(t *testing.T) {
		t.Parallel()
		f := newAdmissionFixture(t, true)
		f.reconcile(t)
		f.suspend(t)
		f.update(t, func(ws *workspacesv1alpha1.Workspace) {
			ws.Generation = 2
			ws.Spec.Image = testUpgradedRunnerImage
			ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
		})
		key := client.ObjectKeyFromObject(f.workspace)
		stale := true
		f.reconciler.Client = interceptor.NewClient(f.client, interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				err := c.Get(ctx, key, obj, opts...)
				ws, ok := obj.(*workspacesv1alpha1.Workspace)
				if ok && err == nil && stale {
					stale = false
					ws.Spec.Image = testUpgradedImage
					ws.Generation--
				}

				return err
			},
		})
		_, err := f.reconciler.Reconcile(f.ctx, reconcile.Request{NamespacedName: key})
		require.ErrorContains(t, err, "changed before image selection")
		require.NoError(t, f.client.Get(f.ctx, key, f.workspace))
		require.Equal(t, testRuntimeImage, f.workspace.Status.RuntimeImage)
		require.True(t, apierrors.IsNotFound(f.client.Get(f.ctx, key, new(corev1.Pod))))
		f.reconcile(t)
		require.Equal(t, testUpgradedRunnerImage, f.runtimeContainerImage(t))
	})

	t.Run("retries a failed switch and resumes after a lost status response", func(t *testing.T) {
		t.Parallel()

		f := newAdmissionFixture(t, true)
		f.reconcile(t)
		f.suspend(t)
		f.update(t, func(ws *workspacesv1alpha1.Workspace) {
			ws.Spec.Image = testUpgradedImage
			ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
		})
		key := client.ObjectKeyFromObject(f.workspace)
		interrupted := errors.New("status request interrupted")
		attempts := 0
		creates := 0

		f.reconciler.Client = interceptor.NewClient(f.client, interceptor.Funcs{
			SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
				ws, ok := obj.(*workspacesv1alpha1.Workspace)
				if ok && sub == statusSubresource && ws.Status.RuntimeImage == testUpgradedImage && attempts < 2 {
					attempts++
					if attempts == 2 {
						require.NoError(t, c.Status().Update(ctx, obj, opts...))
					}

					return interrupted
				}

				return c.SubResource(sub).Update(ctx, obj, opts...)
			},
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if _, ok := obj.(*corev1.Pod); ok {
					creates++
				}

				return c.Create(ctx, obj, opts...)
			},
		})
		for _, want := range []string{testRuntimeImage, testUpgradedImage} {
			_, err := f.reconciler.Reconcile(f.ctx, reconcile.Request{NamespacedName: key})
			require.ErrorIs(t, err, interrupted)
			require.NoError(t, f.client.Get(f.ctx, key, f.workspace))
			require.Equal(t, want, f.workspace.Status.RuntimeImage)
			require.Zero(t, creates)
			require.True(t, apierrors.IsNotFound(f.client.Get(f.ctx, key, new(corev1.Pod))))
		}

		for range 2 {
			f.reconcile(t)
			require.Equal(t, 1, creates)
			require.Equal(t, testUpgradedImage, f.runtimeContainerImage(t))
			require.Equal(t, testUpgradedImage, f.workspace.Status.RuntimeImage)
			require.Equal(t, "Current", f.outdated(t).Reason)
		}
	})
}
