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
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	clocktesting "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/environmentrevision"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// budgetDraftName is the draft PVC of the budget Environment.
const budgetDraftName = "environment-budget-draft-2"

// budgetFixture is a converged Environment behind a fake cluster, with
// separate counters on the cached client and the live reader.
type budgetFixture struct {
	kube       client.WithWatch
	env        *workspacesv1alpha1.WorkspaceEnvironment
	reconciler *WorkspaceEnvironmentReconciler
	cached     *k8stest.CallCounter
	live       *k8stest.CallCounter
}

func newBudgetFixture(t *testing.T, mutate func(*workspacesv1alpha1.WorkspaceEnvironment), objs ...func(*workspacesv1alpha1.WorkspaceEnvironment) client.Object) *budgetFixture {
	t.Helper()

	scheme := workspacetest.NewScheme(t)
	env := &workspacesv1alpha1.WorkspaceEnvironment{
		Name:       "budget",
		Namespace:  testNamespace,
		UID:        types.UID("budget-uid"),
		Generation: 1,
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			Image:   testRuntimeImage,
			Storage: workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
		},
	}
	if mutate != nil {
		mutate(env)
	}

	current := environmentVolumeClaim(env, "environment-budget-current-1", "")
	require.NoError(t, controllerutil.SetControllerReference(env, current, scheme))
	current.Status.Phase = corev1.ClaimBound
	current.Status.Capacity = corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")}

	initial := make([]client.Object, 0, 2+len(objs))
	initial = append(initial, env, current)

	for _, build := range objs {
		obj := build(env)
		require.NoError(t, controllerutil.SetControllerReference(env, obj, scheme))
		initial = append(initial, obj)
	}

	kube := fake.NewClientBuilder().
		WithScheme(scheme).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
		WithIndex(&workspacesv1alpha1.Workspace{}, ReferenceIndexField, extractWorkspaceRefs).
		WithIndex(&workspacesv1alpha1.WorkspaceEnvironment{}, envSpecSourceIndexField, func(obj client.Object) []string {
			return extractEnvSpecSources(obj.(*workspacesv1alpha1.WorkspaceEnvironment))
		}).
		WithStatusSubresource(&workspacesv1alpha1.WorkspaceEnvironment{}, &corev1.PersistentVolumeClaim{}, &corev1.Pod{}).
		WithObjects(initial...).
		Build()

	fixture := &budgetFixture{
		kube:   kube,
		env:    env,
		cached: k8stest.NewCallCounter(),
		live:   k8stest.NewCallCounter(),
	}
	fixture.reconciler = &WorkspaceEnvironmentReconciler{
		Client:    fixture.cached.Wrap(kube),
		APIReader: fixture.live.Wrap(kube),
		Scheme:    scheme,
		Config:    workspacetest.NewManagerConfigStore(t),
	}

	return fixture
}

func (f *budgetFixture) reconcile(t *testing.T) reconcile.Result {
	t.Helper()

	res, err := f.reconciler.Reconcile(t.Context(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.env)})
	require.NoError(t, err)

	return res
}

// converge runs passes until one makes no writes, then resets the counters.
func (f *budgetFixture) converge(t *testing.T) {
	t.Helper()

	for range 10 {
		f.cached.Reset()
		f.live.Reset()
		f.reconcile(t)

		if f.cached.Snapshot().ObjectWrites()+f.cached.Snapshot().StatusWrites()+f.live.Snapshot().StatusWrites() == 0 {
			f.cached.Reset()
			f.live.Reset()

			return
		}
	}

	t.Fatal("Environment did not converge in 10 passes")
}

func (f *budgetFixture) get(t *testing.T) *workspacesv1alpha1.WorkspaceEnvironment {
	t.Helper()

	env := new(workspacesv1alpha1.WorkspaceEnvironment)
	require.NoError(t, f.kube.Get(t.Context(), client.ObjectKeyFromObject(f.env), env))

	return env
}

func readyEditor(env *workspacesv1alpha1.WorkspaceEnvironment) client.Object {
	pod, err := environmentEditorPod(env, budgetDraftName)
	if err != nil {
		panic(err)
	}

	pod.Status.Phase = corev1.PodRunning
	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}

	return pod
}

func boundDraft(env *workspacesv1alpha1.WorkspaceEnvironment) client.Object {
	claim := environmentVolumeClaim(env, budgetDraftName, "environment-budget-current-1")
	claim.Status.Phase = corev1.ClaimBound

	return claim
}

// TestEnvironmentCallBudget pins what a converged Environment costs the API
// server on one more pass: no writes, no uncached reads, and no requeue
// other than a declared deadline.
func TestEnvironmentCallBudget(t *testing.T) {
	t.Parallel()

	t.Run("a Ready Environment without an EnvSpec makes no writes and no uncached reads", func(t *testing.T) {
		t.Parallel()

		fixture := newBudgetFixture(t, nil)
		fixture.converge(t)

		res := fixture.reconcile(t)
		assert.Zero(t, res.RequeueAfter)

		cached, live := fixture.cached.Snapshot(), fixture.live.Snapshot()
		t.Logf("cached: %+v live: %+v", cached, live)
		assert.Zero(t, cached.ObjectWrites())
		assert.Zero(t, cached.StatusWrites())
		assert.Zero(t, live.Reads(), "a steady pass reads only from the cache")

		ready := meta.FindStatusCondition(fixture.get(t).Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionTrue, ready.Status)
	})

	t.Run("an Environment with a running editor for an active process makes no writes and no uncached reads", func(t *testing.T) {
		t.Parallel()

		process := func(env *workspacesv1alpha1.WorkspaceEnvironment) client.Object {
			return &workspacesv1alpha1.WorkspaceExec{
				Name:      "edit",
				Namespace: env.Namespace,
				Spec: workspacesv1alpha1.WorkspaceExecSpec{
					TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
						Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
						Name: env.Name,
					},
				},
			}
		}
		fixture := newBudgetFixture(t, func(env *workspacesv1alpha1.WorkspaceEnvironment) {
			env.Status.DraftVolumeClaimName = budgetDraftName
		}, boundDraft, readyEditor, process)
		fixture.converge(t)

		res := fixture.reconcile(t)
		assert.Zero(t, res.RequeueAfter)

		cached, live := fixture.cached.Snapshot(), fixture.live.Snapshot()
		t.Logf("cached: %+v live: %+v", cached, live)
		assert.Zero(t, cached.ObjectWrites())
		assert.Zero(t, cached.StatusWrites())
		assert.Zero(t, live.Reads(), "a steady pass reads only from the cache")

		draftReady := meta.FindStatusCondition(fixture.get(t).Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady)
		require.NotNil(t, draftReady)
		assert.Equal(t, metav1.ConditionTrue, draftReady.Status)
	})

	t.Run("an idle editor requeues only at its idle deadline", func(t *testing.T) {
		t.Parallel()

		completed := metav1.NewTime(time.Now().Add(-time.Minute).Truncate(time.Second))
		fixture := newBudgetFixture(t, func(env *workspacesv1alpha1.WorkspaceEnvironment) {
			env.Spec.EditorIdleTimeout = &metav1.Duration{Duration: time.Hour}
			env.Status.DraftVolumeClaimName = budgetDraftName
			env.Status.EditorPodName = env.Name + "-editor"
			env.Status.LastExecutionCompletedAt = &completed
		}, boundDraft, readyEditor)
		fixture.converge(t)

		res := fixture.reconcile(t)
		assert.InDelta(t, (59 * time.Minute).Seconds(), res.RequeueAfter.Seconds(), 5, "the only requeue is the idle deadline")

		cached, live := fixture.cached.Snapshot(), fixture.live.Snapshot()
		t.Logf("cached: %+v live: %+v", cached, live)
		assert.Zero(t, cached.ObjectWrites())
		assert.Zero(t, cached.StatusWrites())
		assert.Zero(t, live.Reads(), "a steady pass reads only from the cache")
	})
	t.Run("a running editor requeues only at its next history prune", func(t *testing.T) {
		t.Parallel()

		fixture := newBudgetFixture(t, func(env *workspacesv1alpha1.WorkspaceEnvironment) {
			env.Status.DraftVolumeClaimName = budgetDraftName
			env.Status.EditorPodName = env.Name + "-editor"
		}, boundDraft, readyEditor)

		now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		pruner := &fakeHistoryPruner{}
		fixture.reconciler.History = pruner
		fixture.reconciler.Clock = clocktesting.NewFakeClock(now)
		fixture.converge(t)

		res := fixture.reconcile(t)
		assert.Equal(t, workspaceobj.HistoryPruneInterval, res.RequeueAfter, "the only requeue is the next prune")
		assert.Equal(t, 1, pruner.calls, "the steady pass does not prune again inside the interval")

		cached, live := fixture.cached.Snapshot(), fixture.live.Snapshot()
		t.Logf("cached: %+v live: %+v", cached, live)
		assert.Zero(t, cached.ObjectWrites())
		assert.Zero(t, cached.StatusWrites())
		assert.Zero(t, live.Reads(), "a steady pass reads only from the cache")
	})
}

// ROOT CAUSE:
//
// readRevisionContent decoded the revision ConfigMap it found by name
// without checking its owner. After the immutable revision ConfigMap was
// deleted and an unrelated ConfigMap created under its name, an
// activation-only revision or an inherited commit recorded the unrelated
// ConfigMap's EnvSpec as revision content.
//
// readRevisionContent now refuses a revision ConfigMap this Environment
// does not control.
func TestReadRevisionContent(t *testing.T) {
	t.Parallel()

	t.Run("does not record content of a foreign ConfigMap with a revision's name", func(t *testing.T) {
		t.Parallel()

		env := newRegressionEnvironment("revision-foreign-content")
		content, err := workspaceobj.DecodeEnvironmentRevisionContent(pendingCommit(t, env, testValidEnvSpec))
		require.NoError(t, err)

		entry, record, err := environmentrevision.Render(env, 1, env.Status.CurrentVolumeClaimName, content)
		require.NoError(t, err)

		env.Status.Revisions = []workspacesv1alpha1.EnvironmentRevision{entry}
		env.Status.Activation = entry.Activation.DeepCopy()
		env.Spec.PathPrepend = []string{"/opt/tools/bin"}

		// The revision ConfigMap was replaced by one this Environment does
		// not control.
		foreign := record.DeepCopy()
		foreign.Data[workspacesv1alpha1.EnvironmentEnvSpecKey] = regressionSystemSpecA
		fixture := newRegressionFixture(t, env, boundClaim(t, env, env.Status.CurrentVolumeClaimName), foreign)

		_ = fixture.reconcile(fixture.reconciler(fixture.server))

		foreignContent, err := workspaceobj.DecodeEnvironmentRevisionContent(foreign)
		require.NoError(t, err)

		for _, rev := range fixture.environment().Status.Revisions {
			assert.NotEqual(t, foreignContent.Digest(), rev.EnvSpecDigest, "revision %d does not hold the foreign EnvSpec", rev.Revision)
		}
	})
}

func TestReconcileWorkspaceEnvironment(t *testing.T) {
	t.Parallel()

	t.Run("creates the current volume", func(t *testing.T) {
		t.Parallel()
		assertions := assert.New(t)
		requirements := require.New(t)

		scheme := workspacetest.NewScheme(t)

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:      "node-rust",
			Namespace: testNamespace,
			UID:       types.UID("environment-uid"),
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image: "ghcr.io/example/workspace:node-rust",
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass,
					Size:             resource.MustParse("20Gi"),
				},
			},
		}
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, ReferenceIndexField, extractWorkspaceRefs).
			WithStatusSubresource(environment, &corev1.PersistentVolumeClaim{}).
			WithObjects(environment).
			Build()
		reconciler := &WorkspaceEnvironmentReconciler{
			Client: kubeClient,
			Scheme: scheme,
			Config: workspacetest.NewManagerConfigStore(t),
		}
		key := types.NamespacedName{
			Name:      environment.Name,
			Namespace: environment.Namespace,
		}

		_, err := reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: key})
		requirements.NoError(err, "reconcile a new WorkspaceEnvironment")

		claim := new(corev1.PersistentVolumeClaim)
		requirements.NoError(kubeClient.Get(context.Background(), types.NamespacedName{
			Name:      "environment-node-rust-current-1",
			Namespace: environment.Namespace,
		}, claim), "get current PVC")
		assertions.Nil(claim.Spec.DataSource, "initial current volume is blank")
		assertions.Equal(testStorageClass, *claim.Spec.StorageClassName, "preserve requested StorageClass")
		assertions.Equal(corev1.PersistentVolumeFilesystem, *claim.Spec.VolumeMode, "home is a filesystem")
		assertions.Equal([]corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, claim.Spec.AccessModes, "default to a single-writer home")
		assertions.True(metav1.IsControlledBy(claim, environment), "Environment owns current PVC")

		persisted := new(workspacesv1alpha1.WorkspaceEnvironment)
		requirements.NoError(kubeClient.Get(context.Background(), key, persisted), "get reconciled Environment")
		assertions.Equal(int64(1), persisted.Status.CurrentRevision, "establish the first revision")
		assertions.Equal(environment.Spec.Image, persisted.Status.CurrentImage, "capture exact image string")
		assertions.Equal(claim.Name, persisted.Status.CurrentVolumeClaimName, "publish clone source")
		ready := meta.FindStatusCondition(persisted.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady)
		requirements.NotNil(ready, "publish Ready condition")
		assertions.Equal(metav1.ConditionFalse, ready.Status, "unbound PVC is not ready")
	})

	t.Run("gives the editor passwordless sudo", func(t *testing.T) {
		t.Parallel()
		assertions := assert.New(t)
		requirements := require.New(t)
		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:      "sudo",
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image: "ghcr.io/example/workspace:sudo",
			},
		}

		pod, err := environmentEditorPod(environment, "sudo-draft-1")
		requirements.NoError(err)
		requirements.NotNil(pod.Spec.SecurityContext, "editor Pod has a security context")
		requirements.NotNil(pod.Spec.SecurityContext.FSGroupChangePolicy, "editor skips recursive ownership changes when the volume root already matches")
		assertions.Equal(corev1.FSGroupChangeOnRootMismatch, *pod.Spec.SecurityContext.FSGroupChangePolicy)
		requirements.Len(pod.Spec.InitContainers, 1, "editor Pod has one sudoers setup container")
		setup := pod.Spec.InitContainers[0]
		assertions.Equal("configure-sudo", setup.Name, "use a dedicated sudoers setup container")
		assertions.Equal(environment.Spec.Image, setup.Image, "configure sudoers with the Environment image")
		assertions.Equal([]string{"/bin/sh", "-ec"}, setup.Command, "run the fixed sudoers setup script")
		requirements.Len(setup.Args, 1, "sudoers setup has one fixed script")
		assertions.Contains(setup.Args[0], "agent ALL=(ALL:ALL) NOPASSWD:ALL", "install the agent passwordless sudo rule")
		requirements.NotNil(setup.SecurityContext, "sudoers setup has a SecurityContext")
		requirements.NotNil(setup.SecurityContext.RunAsUser, "sudoers setup declares its user")
		requirements.NotNil(setup.SecurityContext.RunAsNonRoot, "sudoers setup overrides the Pod non-root policy")
		requirements.NotNil(setup.SecurityContext.AllowPrivilegeEscalation, "sudoers setup declares its escalation policy")
		assertions.Zero(*setup.SecurityContext.RunAsUser, "sudoers setup writes the root-owned file as root")
		assertions.False(*setup.SecurityContext.RunAsNonRoot, "allow the bounded setup container to run as root")
		assertions.False(*setup.SecurityContext.AllowPrivilegeEscalation, "setup does not need to gain more privileges")
		requirements.NotNil(setup.SecurityContext.Capabilities, "sudoers setup declares capabilities")
		assertions.Equal([]corev1.Capability{"ALL"}, setup.SecurityContext.Capabilities.Drop, "drop all setup capabilities")
		requirements.Len(setup.VolumeMounts, 1, "sudoers setup mounts only its output volume")
		assertions.Equal("sudoers", setup.VolumeMounts[0].Name, "write into the editor-only sudoers volume")

		requirements.Len(pod.Spec.Containers, 1, "editor Pod has one supervisor container")
		requirements.NotNil(pod.Spec.Containers[0].SecurityContext, "editor container has a SecurityContext")
		requirements.NotNil(pod.Spec.Containers[0].SecurityContext.AllowPrivilegeEscalation, "editor container declares privilege escalation policy")
		assertions.True(*pod.Spec.Containers[0].SecurityContext.AllowPrivilegeEscalation, "allow passwordless sudo to execute its setuid helper")
		assertions.Nil(pod.Spec.Containers[0].SecurityContext.Capabilities, "retain the runtime default capability set for useful container root")
		requirements.Len(pod.Spec.Containers[0].VolumeMounts, 4, "editor mounts home, runtime state, rc-kube, and sudoers")
		assertions.Equal(podspec.RCKubeDirectory, pod.Spec.Containers[0].VolumeMounts[2].MountPath, "mount the injected rc-kube")
		assertions.True(pod.Spec.Containers[0].VolumeMounts[2].ReadOnly, "keep the injected rc-kube immutable in the editor")
		assertions.Equal("sudoers", pod.Spec.Containers[0].VolumeMounts[3].Name, "inject sudoers only into the editor")
		assertions.True(pod.Spec.Containers[0].VolumeMounts[3].ReadOnly, "keep injected sudoers immutable in the editor")
		requirements.Len(pod.Spec.Volumes, 4, "editor Pod has an isolated sudoers volume")
		assertions.Equal("sudoers", pod.Spec.Volumes[3].Name, "name the editor-only sudoers volume")
		requirements.NotNil(pod.Spec.Volumes[3].EmptyDir, "discard injected sudoers with the editor Pod")
	})

	t.Run("replaces the editor after a spec change", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := workspacetest.NewScheme(t)

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:       "editor-update",
			Namespace:  testNamespace,
			UID:        types.UID("environment-uid"),
			Generation: 2,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image: "workspace:v2",
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("10Gi"),
				},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				ObservedGeneration:     1,
				CurrentRevision:        1,
				CurrentVolumeClaimName: "editor-update-current-1",
				DraftVolumeClaimName:   "editor-update-draft-2",
				EditorPodName:          "editor-update-editor",
			},
		}
		// The editor is replaced once the Environment's storage is ready,
		// so the fixture has a bound current and draft PVC.
		current := environmentVolumeClaim(environment, environment.Status.CurrentVolumeClaimName, "")
		require.NoError(t, controllerutil.SetControllerReference(environment, current, scheme))
		current.Status.Phase = corev1.ClaimBound
		draft := environmentVolumeClaim(environment, environment.Status.DraftVolumeClaimName, current.Name)
		require.NoError(t, controllerutil.SetControllerReference(environment, draft, scheme))
		draft.Status.Phase = corev1.ClaimBound
		previous := environment.DeepCopy()
		previous.Spec.Image = "workspace:v1"
		editor, err := environmentEditorPod(previous, draft.Name)
		require.NoError(t, err)
		require.NoError(t, controllerutil.SetControllerReference(environment, editor, scheme))
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, ReferenceIndexField, extractWorkspaceRefs).
			WithStatusSubresource(environment, editor, current, draft).
			WithObjects(environment, editor, current, draft).
			Build()
		reconciler := &WorkspaceEnvironmentReconciler{
			Client: kubeClient,
			Scheme: scheme,
			Config: workspacetest.NewManagerConfigStore(t),
		}
		key := types.NamespacedName{
			Name:      environment.Name,
			Namespace: environment.Namespace,
		}

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.Error(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(editor), new(corev1.Pod)), "remove the editor rendered for the previous generation")
		persisted := new(workspacesv1alpha1.WorkspaceEnvironment)
		require.NoError(t, kubeClient.Get(ctx, key, persisted))
		draftReady := meta.FindStatusCondition(persisted.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady)
		require.NotNil(t, draftReady)
		assert.Equal(t, metav1.ConditionFalse, draftReady.Status)
		assert.Equal(t, "ReplacingEditor", draftReady.Reason)
	})

	t.Run("commits an idle draft", func(t *testing.T) {
		t.Parallel()
		assertions := assert.New(t)
		requirements := require.New(t)
		ctx := context.Background()

		scheme := workspacetest.NewScheme(t)

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:      "python",
			Namespace: testNamespace,
			UID:       types.UID("environment-uid"),
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image:  "ghcr.io/example/workspace:python-v2",
				Commit: 1,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass,
					Size:             resource.MustParse("10Gi"),
				},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				CurrentRevision:        1,
				CurrentImage:           "ghcr.io/example/workspace:python-v1",
				CurrentVolumeClaimName: "python-current-1",
				DraftVolumeClaimName:   "python-draft-2",
				EditorPodName:          "python-editor",
			},
		}
		current := environmentVolumeClaim(environment, "python-current-1", "")
		draft := environmentVolumeClaim(environment, "python-draft-2", current.Name)
		editor, err := environmentEditorPod(environment, draft.Name)
		requirements.NoError(err)
		requirements.NoError(controllerutil.SetControllerReference(environment, current, scheme), "own current PVC")
		requirements.NoError(controllerutil.SetControllerReference(environment, draft, scheme), "own draft PVC")
		requirements.NoError(controllerutil.SetControllerReference(environment, editor, scheme), "own editor Pod")

		current.Status.Phase = corev1.ClaimBound
		draft.Status.Phase = corev1.ClaimBound
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, ReferenceIndexField, extractWorkspaceRefs).
			WithStatusSubresource(environment, current, draft, editor).
			WithObjects(environment, current, draft, editor).
			Build()
		reconciler := &WorkspaceEnvironmentReconciler{
			Client: kubeClient,
			Scheme: scheme,
			Config: workspacetest.NewManagerConfigStore(t),
		}
		key := types.NamespacedName{
			Name:      environment.Name,
			Namespace: environment.Namespace,
		}

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		requirements.NoError(err, "stop editor before commit")

		deletedEditor := new(corev1.Pod)
		require.Error(t, kubeClient.Get(ctx, types.NamespacedName{
			Name:      editor.Name,
			Namespace: editor.Namespace,
		}, deletedEditor), "editor Pod is removed before promotion")

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		requirements.NoError(err, "promote idle draft")

		persisted := new(workspacesv1alpha1.WorkspaceEnvironment)
		requirements.NoError(kubeClient.Get(ctx, key, persisted), "get committed Environment")
		assertions.Equal(int64(2), persisted.Status.CurrentRevision, "advance content revision")
		assertions.Equal(draft.Name, persisted.Status.CurrentVolumeClaimName, "promote draft PVC")
		assertions.Equal(environment.Spec.Image, persisted.Status.CurrentImage, "commit exact image string")
		assertions.Equal(int64(1), persisted.Status.CommittedRequest, "acknowledge commit request")
		assertions.Empty(persisted.Status.DraftVolumeClaimName, "clear promoted draft")
		assertions.Empty(persisted.Status.EditorPodName, "clear stopped editor")

		// The watch event of the promotion's status write starts the pass
		// that collects the revision it replaced.
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		requirements.NoError(err, "collect the replaced revision")
		requirements.NoError(kubeClient.Get(ctx, key, persisted), "get collected Environment")
		requirements.Len(persisted.Status.Revisions, 1, "the blank revision it was drafted from holds nothing, and nothing pins it")
		assertions.Equal(int64(2), persisted.Status.Revisions[0].Revision)
		assertions.Equal(draft.Name, persisted.Status.Revisions[0].VolumeClaimName)

		oldCurrent := new(corev1.PersistentVolumeClaim)
		assertions.True(apierrors.IsNotFound(kubeClient.Get(ctx, types.NamespacedName{
			Name:      current.Name,
			Namespace: current.Namespace,
		}, oldCurrent)), "collect the blank revision's PVC")
	})

	t.Run("writes back pending commit EnvSpec and rejects foreign ConfigMap conflict", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := workspacetest.NewScheme(t)

		env := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:       "writeback-env",
			Namespace:  testNamespace,
			UID:        types.UID("writeback-env-uid"),
			Generation: 1,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image:  testRuntimeImage,
				Commit: 1,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass,
					Size:             resource.MustParse("10Gi"),
				},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				CurrentRevision:        1,
				CurrentImage:           testRuntimeImage,
				CurrentVolumeClaimName: "writeback-current-1",
				DraftVolumeClaimName:   "writeback-draft-2",
			},
		}
		draft := environmentVolumeClaim(env, env.Status.DraftVolumeClaimName, env.Status.CurrentVolumeClaimName)
		require.NoError(t, controllerutil.SetControllerReference(env, draft, scheme))
		draft.Status.Phase = corev1.ClaimBound

		pending := &corev1.ConfigMap{
			Name:      workspacesv1alpha1.EnvironmentPendingCommitName(env.Name),
			Namespace: testNamespace,
			Data: map[string]string{
				workspacesv1alpha1.EnvironmentEnvSpecKey: testValidEnvSpec,
			},
		}
		// rcctl sets a non-controller owner reference.
		require.NoError(t, controllerutil.SetOwnerReference(env, pending, scheme))
		foreignCM := &corev1.ConfigMap{
			Name:      workspacesv1alpha1.EnvironmentEnvSpecName(env.Name),
			Namespace: testNamespace,
			Data: map[string]string{
				"unrelated": "data",
			},
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, ReferenceIndexField, extractWorkspaceRefs).
			WithStatusSubresource(env, draft).
			WithObjects(env, draft, pending, foreignCM).
			Build()
		reconciler := &WorkspaceEnvironmentReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Config:    workspacetest.NewManagerConfigStore(t),
		}
		key := client.ObjectKeyFromObject(env)

		// Foreign ConfigMap blocks commit with EnvSpecConflict.
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.NoError(t, kubeClient.Get(ctx, key, env))
		committed := meta.FindStatusCondition(env.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionCommitted)
		require.NotNil(t, committed)
		assert.Equal(t, workspacesv1alpha1.EnvironmentReasonEnvSpecConflict, committed.Reason)

		// Removing the foreign ConfigMap allows write-back and promotion.
		require.NoError(t, kubeClient.Delete(ctx, foreignCM))

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.NoError(t, kubeClient.Get(ctx, key, env))
		require.NotNil(t, env.Spec.EnvSpec)
		assert.Equal(t, workspacesv1alpha1.EnvironmentEnvSpecName(env.Name), env.Spec.EnvSpec.ConfigMapRef.Name)
		assert.Equal(t, int64(2), env.Status.CurrentRevision)
		assert.Equal(t, int64(1), env.Status.CommittedRequest)

		written := new(corev1.ConfigMap)
		require.NoError(t, kubeClient.Get(ctx, types.NamespacedName{
			Name:      workspacesv1alpha1.EnvironmentEnvSpecName(env.Name),
			Namespace: testNamespace,
		}, written))
		assert.Equal(t, testValidEnvSpec, written.Data[workspacesv1alpha1.EnvironmentEnvSpecKey])
		assert.True(t, metav1.IsControlledBy(written, env))
		assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, client.ObjectKeyFromObject(pending), new(corev1.ConfigMap))))
	})

	t.Run("advances the image only on commit", func(t *testing.T) {
		t.Parallel()
		requirements := require.New(t)
		scheme := workspacetest.NewScheme(t)

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:      "image-snapshot",
			Namespace: testNamespace,
			UID:       types.UID("environment-uid"),
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image: "workspace:new",
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass,
					Size:             resource.MustParse("10Gi"),
				},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				CurrentRevision:        1,
				CurrentImage:           "workspace:committed",
				CurrentVolumeClaimName: "image-snapshot-current-1",
			},
		}
		claim := environmentVolumeClaim(environment, environment.Status.CurrentVolumeClaimName, "")
		requirements.NoError(controllerutil.SetControllerReference(environment, claim, scheme), "own current PVC")
		claim.Status.Phase = corev1.ClaimBound
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(environment, claim).
			WithObjects(environment, claim).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			Build()
		reconciler := &WorkspaceEnvironmentReconciler{
			Client: kubeClient,
			Scheme: scheme,
			Config: workspacetest.NewManagerConfigStore(t),
		}
		key := types.NamespacedName{
			Name:      environment.Name,
			Namespace: environment.Namespace,
		}

		_, err := reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: key})
		requirements.NoError(err, "reconcile edited image without commit")

		persisted := new(workspacesv1alpha1.WorkspaceEnvironment)
		requirements.NoError(kubeClient.Get(context.Background(), key, persisted), "get reconciled Environment")
		requirements.Equal("workspace:committed", persisted.Status.CurrentImage, "retain committed image until commit")
	})

	t.Run("rejects a foreign draft before mount or commit", func(t *testing.T) {
		t.Parallel()

		scheme := workspacetest.NewScheme(t)

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:       "owner-check",
			Namespace:  testNamespace,
			UID:        "environment",
			Generation: 1,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image: testRuntimeImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass,
					Size:             resource.MustParse("1Gi"),
				},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				ObservedGeneration:     1,
				CurrentRevision:        1,
				CurrentImage:           testRuntimeImage,
				CurrentVolumeClaimName: "current",
				DraftVolumeClaimName:   "foreign",
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceEnvironmentConditionReady,
						Status:             metav1.ConditionTrue,
						ObservedGeneration: 1,
					},
				},
			},
		}
		current := environmentVolumeClaim(environment, "current", "")
		require.NoError(t, controllerutil.SetControllerReference(environment, current, scheme))
		current.Status.Phase = corev1.ClaimBound
		draft := environmentVolumeClaim(environment, "foreign", "current")
		draft.OwnerReferences = []metav1.OwnerReference{
			{
				Kind:       testEnvKind,
				Name:       environment.Name,
				UID:        "previous-incarnation",
				Controller: new(true),
			},
		}
		draft.Status.Phase = corev1.ClaimBound
		process := &workspacesv1alpha1.WorkspaceExec{
			Name:      "edit-foreign",
			Namespace: environment.Namespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
					Name: environment.Name,
				},
			},
		}
		kube := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(environment, current, draft, process).
			WithObjects(environment, current, draft, process).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, ReferenceIndexField, extractWorkspaceRefs).
			Build()

		// Matching clone metadata used to be enough to mount another owner's draft.
		// WorkspaceEnvironmentReconciler must reject the foreign draft when an active
		// exec requests an editor.
		envReconciler := &WorkspaceEnvironmentReconciler{
			Client:    kube,
			APIReader: kube,
			Scheme:    scheme,
			Config:    workspacetest.NewManagerConfigStore(t),
		}
		_, err := envReconciler.Reconcile(t.Context(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(environment)})
		require.NoError(t, err)
		require.NoError(t, kube.Get(t.Context(), client.ObjectKeyFromObject(environment), environment))

		condition := meta.FindStatusCondition(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady)
		require.NotNil(t, condition)
		require.Equal(t, metav1.ConditionFalse, condition.Status)
		require.Equal(t, workspacesv1alpha1.ReasonVolumeClaimConflict, condition.Reason)
		require.Contains(t, condition.Message, "previous-incarnation")

		// Committing after executions finish must also reject the foreign draft.
		require.NoError(t, kube.Delete(t.Context(), process))

		environment.Spec.Commit = 1
		require.NoError(t, kube.Update(t.Context(), environment))

		_, err = envReconciler.Reconcile(t.Context(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(environment)})
		require.NoError(t, err)
		require.NoError(t, kube.Get(t.Context(), client.ObjectKeyFromObject(environment), environment))
		require.Equal(t, "current", environment.Status.CurrentVolumeClaimName, "foreign draft must not be promoted")
		require.Equal(t, "foreign", environment.Status.DraftVolumeClaimName, "retain diagnostic reference")
		condition = meta.FindStatusCondition(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady)
		require.NotNil(t, condition)
		require.Equal(t, workspacesv1alpha1.ReasonVolumeClaimConflict, condition.Reason)
		require.NoError(t, kube.Get(t.Context(), client.ObjectKeyFromObject(draft), draft), "do not delete foreign data")

		pods := new(corev1.PodList)
		require.NoError(t, kube.List(t.Context(), pods))
		require.Empty(t, pods.Items, "do not mount foreign data")
	})

	t.Run("provisions draft PVC, workspace access, and editor Pod for an active WorkspaceExec", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := workspacetest.NewScheme(t)

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:       "draft-owner",
			Namespace:  testNamespace,
			UID:        "draft-owner-uid",
			Generation: 1,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image: testRuntimeImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass,
					Size:             resource.MustParse("10Gi"),
				},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				CurrentRevision:        1,
				CurrentImage:           testRuntimeImage,
				CurrentVolumeClaimName: "environment-draft-owner-current-1",
			},
		}
		current := environmentVolumeClaim(environment, environment.Status.CurrentVolumeClaimName, "")
		require.NoError(t, controllerutil.SetControllerReference(environment, current, scheme))
		current.Status.Phase = corev1.ClaimBound

		kube := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(environment, current, &corev1.PersistentVolumeClaim{}, &corev1.Pod{}, &workspacesv1alpha1.WorkspaceExec{}).
			WithObjects(environment, current).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, ReferenceIndexField, extractWorkspaceRefs).
			Build()
		reconciler := &WorkspaceEnvironmentReconciler{
			Client:    kube,
			APIReader: kube,
			Scheme:    scheme,
			Config:    workspacetest.NewManagerConfigStore(t),
		}
		key := client.ObjectKeyFromObject(environment)

		// Without active executions, no draft PVC or editor Pod is created.
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.NoError(t, kube.Get(ctx, key, environment))
		assert.Empty(t, environment.Status.DraftVolumeClaimName)
		assert.Empty(t, environment.Status.EditorPodName)

		// Creating an active WorkspaceExec triggers draft PVC provisioning.
		exec := &workspacesv1alpha1.WorkspaceExec{
			Name:      "edit-1",
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
					Name: environment.Name,
				},
				Command: []string{testTrueValue},
			},
		}
		require.NoError(t, kube.Create(ctx, exec))

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.NoError(t, kube.Get(ctx, key, environment))
		expectedDraftName := volumeclaim.Name(volumeclaim.EnvironmentDraft, environment.Name, 2)
		assert.Equal(t, expectedDraftName, environment.Status.DraftVolumeClaimName)
		assert.Empty(t, environment.Status.EditorPodName)
		draftReady := meta.FindStatusCondition(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady)
		require.NotNil(t, draftReady)
		assert.Equal(t, metav1.ConditionFalse, draftReady.Status)
		assert.Equal(t, workspaceobj.ReasonProvisioning, draftReady.Reason)

		draft := new(corev1.PersistentVolumeClaim)
		require.NoError(t, kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: expectedDraftName}, draft))
		assert.True(t, metav1.IsControlledBy(draft, environment))

		// Once the draft PVC binds, the Environment controller creates RBAC and the editor Pod.
		draft.Status.Phase = corev1.ClaimBound
		require.NoError(t, kube.Status().Update(ctx, draft))

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.NoError(t, kube.Get(ctx, key, environment))
		assert.Equal(t, environment.Name+"-editor", environment.Status.EditorPodName)
		draftReady = meta.FindStatusCondition(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady)
		require.NotNil(t, draftReady)
		assert.Equal(t, metav1.ConditionFalse, draftReady.Status)
		assert.Equal(t, workspaceobj.ReasonStarting, draftReady.Reason)

		sa := new(corev1.ServiceAccount)
		require.NoError(t, kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.DefaultWorkspaceServiceAccount}, sa))

		editor := new(corev1.Pod)
		require.NoError(t, kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: environment.Status.EditorPodName}, editor))
		assert.True(t, metav1.IsControlledBy(editor, environment))

		// Once the editor Pod is Ready, DraftReady flips to True.
		editor.Status.Phase = corev1.PodRunning
		editor.Status.Conditions = []corev1.PodCondition{
			{
				Type:   corev1.PodReady,
				Status: corev1.ConditionTrue,
			},
		}
		require.NoError(t, kube.Status().Update(ctx, editor))

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.NoError(t, kube.Get(ctx, key, environment))
		draftReady = meta.FindStatusCondition(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady)
		require.NotNil(t, draftReady)
		assert.Equal(t, metav1.ConditionTrue, draftReady.Status)
		assert.Equal(t, "DraftReady", draftReady.Reason)
	})

	t.Run("needs a runner image without spec.image", func(t *testing.T) {
		t.Parallel()

		scheme := workspacetest.NewScheme(t)

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:      "imageless",
			Namespace: testNamespace,
			UID:       types.UID("environment-uid"),
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				OS: corev1.Windows,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("1Gi"),
				},
			},
		}
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, ReferenceIndexField, extractWorkspaceRefs).
			WithStatusSubresource(environment).
			WithObjects(environment).
			Build()
		reconciler := &WorkspaceEnvironmentReconciler{
			Client: kubeClient,
			Scheme: scheme,
			Config: workspacetest.NewManagerConfigStore(t),
		}
		key := client.ObjectKeyFromObject(environment)

		_, err := reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		persisted := new(workspacesv1alpha1.WorkspaceEnvironment)
		require.NoError(t, kubeClient.Get(context.Background(), key, persisted))
		ready := meta.FindStatusCondition(persisted.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, workspaceobj.ReasonImageRequired, ready.Reason)
		assert.Error(t, kubeClient.Get(context.Background(), types.NamespacedName{
			Name:      "environment-imageless-current-1",
			Namespace: testNamespace,
		}, new(corev1.PersistentVolumeClaim)), "nothing is created without an image")
	})

	// ROOT CAUSE:
	//
	// reconcileEditorLifecycle returned handled=true when waiting for
	// EditorIdleTimeout to expire. Because WorkspaceEnvironmentReconciler.Reconcile
	// returned immediately on handled=true, EnvSpec builds, storage expansion,
	// current PVC reconciliation, and revision GC were starved for the entire idle
	// timeout window.
	//
	// Return handled=false with RequeueAfter when waiting on EditorIdleTimeout, and
	// merge the returned RequeueAfter into Reconcile's final ctrl.Result.
	t.Run("manages the editor lifecycle", func(t *testing.T) {
		t.Parallel()

		t.Run("does not starve current volume reconciliation while waiting on EditorIdleTimeout", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := workspacetest.NewScheme(t)

			const editorName = "idle-starve-env-editor"

			env := &workspacesv1alpha1.WorkspaceEnvironment{
				Name:       "idle-starve-env",
				Namespace:  testNamespace,
				UID:        "idle-starve-env-uid",
				Generation: 1,
				Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
					Image: testRuntimeImage,
					Storage: workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("10Gi"),
					},
					EditorIdleTimeout: &metav1.Duration{
						Duration: 10 * time.Minute,
					},
				},
				Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
					ObservedGeneration: 1,
					EditorPodName:      editorName,
				},
			}

			editorPod := &corev1.Pod{
				Name:      editorName,
				Namespace: testNamespace,
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       testEnvKind,
						Name:       env.Name,
						UID:        env.UID,
						Controller: new(true),
					},
				},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Name:  workspaceobj.RuntimeContainerName,
							Image: testRuntimeImage,
						},
					},
				},
				Status: corev1.PodStatus{
					Phase: corev1.PodRunning,
				},
			}

			completedAt := metav1.NewTime(time.Now().Add(-1 * time.Minute))
			execObj := &workspacesv1alpha1.WorkspaceExec{
				Name:      "idle-exec-1",
				Namespace: testNamespace,
				Spec: workspacesv1alpha1.WorkspaceExecSpec{
					TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
						Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
						Name: env.Name,
					},
					Command: []string{testTrueValue},
				},
				Status: workspacesv1alpha1.WorkspaceExecStatus{
					Phase:       workspacesv1alpha1.WorkspaceExecPhaseSucceeded,
					CompletedAt: &completedAt,
				},
			}

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(env, editorPod, execObj, &corev1.PersistentVolumeClaim{}).
				WithObjects(env, editorPod, execObj).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
				Build()

			reconciler := &WorkspaceEnvironmentReconciler{
				Client:    kubeClient,
				APIReader: kubeClient,
				Scheme:    scheme,
				Config:    workspacetest.NewManagerConfigStore(t),
			}

			res, err := reconciler.Reconcile(ctx, reconcile.Request{
				NamespacedName: client.ObjectKeyFromObject(env),
			})
			require.NoError(t, err)
			assert.Positive(t, res.RequeueAfter, "must preserve EditorIdleTimeout RequeueAfter")

			pvcs := new(corev1.PersistentVolumeClaimList)
			require.NoError(t, kubeClient.List(ctx, pvcs, client.InNamespace(testNamespace)))
			assert.NotEmpty(t, pvcs.Items, "current PVC reconciliation must not be starved while waiting on EditorIdleTimeout")
		})
	})
}

func TestChildNameDeletes(t *testing.T) {
	t.Parallel()

	controlled := func(kind string) *corev1.PersistentVolumeClaim {
		isController := true

		return &corev1.PersistentVolumeClaim{
			Name:      "shared-name",
			Namespace: "default",
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: workspacesv1alpha1.GroupVersion.String(),
				Kind:       kind,
				Name:       "other",
				UID:        "other-uid",
				Controller: &isController,
			}}}
	}

	// ROOT CAUSE:
	//
	// The child-name watch passed only deletions of objects no
	// WorkspaceEnvironment controls. When an object that another
	// Environment controls held a child name, the blocked Environment
	// reported a conflict, and the deletion of that object woke only its
	// owner, so the blocked Environment never retried.
	//
	// The watch now passes every deletion to the child-name index.
	t.Run("passes the deletion of an object another Environment controls", func(t *testing.T) {
		t.Parallel()

		assert.True(t, childNameDeletes().Delete(event.DeleteEvent{Object: controlled(environmentKind)}))
	})

	t.Run("passes the deletion of an object no Environment controls", func(t *testing.T) {
		t.Parallel()

		assert.True(t, childNameDeletes().Delete(event.DeleteEvent{Object: new(corev1.Pod)}))
	})

	t.Run("drops creates and updates", func(t *testing.T) {
		t.Parallel()

		obj := controlled(environmentKind)
		assert.False(t, childNameDeletes().Create(event.CreateEvent{Object: obj}))
		assert.False(t, childNameDeletes().Update(event.UpdateEvent{ObjectOld: obj, ObjectNew: obj}))
	})
}
