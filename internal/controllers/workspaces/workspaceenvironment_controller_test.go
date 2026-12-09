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
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

func TestWorkspaceEnvironmentReconcileCreatesCurrentVolume(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)

	scheme := runtime.NewScheme()
	requirements.NoError(corev1.AddToScheme(scheme), "register core API types")
	requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")

	environment := &workspacesv1alpha1.WorkspaceEnvironment{
		ObjectMeta: metav1.ObjectMeta{Name: "node-rust", Namespace: testNamespace, UID: types.UID("environment-uid")},
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			Image: "ghcr.io/example/workspace:node-rust",
			Storage: workspacesv1alpha1.PersistentStorageSpec{
				StorageClassName: testStorageClass,
				Size:             resource.MustParse("20Gi"),
			},
		},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
		WithIndex(&workspacesv1alpha1.Workspace{}, environmentReferenceIndex, environmentReferenceNames).
		WithStatusSubresource(environment, &corev1.PersistentVolumeClaim{}).
		WithObjects(environment).
		Build()
	reconciler := &WorkspaceEnvironmentReconciler{Client: kubeClient, Scheme: scheme}
	key := types.NamespacedName{Name: environment.Name, Namespace: environment.Namespace}

	_, err := reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: key})
	requirements.NoError(err, "reconcile a new WorkspaceEnvironment")

	claim := new(corev1.PersistentVolumeClaim)
	requirements.NoError(kubeClient.Get(context.Background(), types.NamespacedName{Name: "environment-node-rust-current-1", Namespace: environment.Namespace}, claim), "get current PVC")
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
}

func TestEnvironmentEditorPodSupportsPasswordlessSudo(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	environment := &workspacesv1alpha1.WorkspaceEnvironment{
		ObjectMeta: metav1.ObjectMeta{Name: "sudo", Namespace: testNamespace},
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			Image: "ghcr.io/example/workspace:sudo",
		},
	}

	pod, err := environmentEditorPod(environment, "sudo-draft-1", testRCKubeImage)
	requirements.NoError(err)
	requirements.NotNil(pod.Spec.SecurityContext, "editor Pod has a security context")
	requirements.NotNil(pod.Spec.SecurityContext.FSGroupChangePolicy, "editor skips recursive ownership changes when the volume root already matches")
	assertions.Equal(corev1.FSGroupChangeOnRootMismatch, *pod.Spec.SecurityContext.FSGroupChangePolicy)
	requirements.Len(pod.Spec.InitContainers, 2, "editor Pod installs rc-kube and has one sudoers setup container")
	assertions.Equal(rcplatform.RCKubeInstallContainerName, pod.Spec.InitContainers[0].Name)
	setup := pod.Spec.InitContainers[1]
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
	assertions.Equal(rcplatform.RCKubeDirectory, pod.Spec.Containers[0].VolumeMounts[2].MountPath, "mount the injected rc-kube")
	assertions.True(pod.Spec.Containers[0].VolumeMounts[2].ReadOnly, "keep the injected rc-kube immutable in the editor")
	assertions.Equal("sudoers", pod.Spec.Containers[0].VolumeMounts[3].Name, "inject sudoers only into the editor")
	assertions.True(pod.Spec.Containers[0].VolumeMounts[3].ReadOnly, "keep injected sudoers immutable in the editor")
	requirements.Len(pod.Spec.Volumes, 4, "editor Pod has an isolated sudoers volume")
	assertions.Equal("sudoers", pod.Spec.Volumes[3].Name, "name the editor-only sudoers volume")
	requirements.NotNil(pod.Spec.Volumes[3].EmptyDir, "discard injected sudoers with the editor Pod")
}

func TestWorkspaceEnvironmentReplacesEditorAfterSpecChange(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	environment := &workspacesv1alpha1.WorkspaceEnvironment{
		ObjectMeta: metav1.ObjectMeta{Name: "editor-update", Namespace: testNamespace, UID: types.UID("environment-uid"), Generation: 2},
		Spec:       workspacesv1alpha1.WorkspaceEnvironmentSpec{Image: "workspace:v2"},
		Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
			ObservedGeneration: 1, EditorPodName: "editor-update-editor",
		},
	}
	previous := environment.DeepCopy()
	previous.Spec.Image = "workspace:v1"
	editor, err := environmentEditorPod(previous, "editor-update-draft-1", testRCKubeImage)
	require.NoError(t, err)
	require.NoError(t, controllerutil.SetControllerReference(environment, editor, scheme))
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
		WithIndex(&workspacesv1alpha1.Workspace{}, environmentReferenceIndex, environmentReferenceNames).
		WithStatusSubresource(environment, editor).
		WithObjects(environment, editor).
		Build()
	reconciler := &WorkspaceEnvironmentReconciler{Client: kubeClient, Scheme: scheme}
	key := types.NamespacedName{Name: environment.Name, Namespace: environment.Namespace}

	_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
	require.NoError(t, err)
	require.Error(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(editor), new(corev1.Pod)), "remove the editor rendered for the previous generation")
	persisted := new(workspacesv1alpha1.WorkspaceEnvironment)
	require.NoError(t, kubeClient.Get(ctx, key, persisted))
	draftReady := meta.FindStatusCondition(persisted.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady)
	require.NotNil(t, draftReady)
	assert.Equal(t, metav1.ConditionFalse, draftReady.Status)
	assert.Equal(t, "ReplacingEditor", draftReady.Reason)
}

func TestWorkspaceEnvironmentReconcileCommitsIdleDraft(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	ctx := context.Background()

	scheme := runtime.NewScheme()
	requirements.NoError(corev1.AddToScheme(scheme), "register core API types")
	requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")

	environment := &workspacesv1alpha1.WorkspaceEnvironment{
		ObjectMeta: metav1.ObjectMeta{Name: "python", Namespace: testNamespace, UID: types.UID("environment-uid")},
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			Image: "ghcr.io/example/workspace:python-v2", Commit: 1,
			Storage: workspacesv1alpha1.PersistentStorageSpec{StorageClassName: testStorageClass, Size: resource.MustParse("10Gi")},
		},
		Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
			CurrentRevision: 1, CurrentImage: "ghcr.io/example/workspace:python-v1",
			CurrentVolumeClaimName: "python-current-1", DraftVolumeClaimName: "python-draft-2",
			EditorPodName: "python-editor",
		},
	}
	current := environmentVolumeClaim(environment, "python-current-1", "")
	draft := environmentVolumeClaim(environment, "python-draft-2", current.Name)
	editor, err := environmentEditorPod(environment, draft.Name, testRCKubeImage)
	requirements.NoError(err)
	requirements.NoError(controllerutil.SetControllerReference(environment, current, scheme), "own current PVC")
	requirements.NoError(controllerutil.SetControllerReference(environment, draft, scheme), "own draft PVC")
	requirements.NoError(controllerutil.SetControllerReference(environment, editor, scheme), "own editor Pod")

	current.Status.Phase = corev1.ClaimBound
	draft.Status.Phase = corev1.ClaimBound
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
		WithIndex(&workspacesv1alpha1.Workspace{}, environmentReferenceIndex, environmentReferenceNames).
		WithStatusSubresource(environment, current, draft, editor).
		WithObjects(environment, current, draft, editor).
		Build()
	reconciler := &WorkspaceEnvironmentReconciler{Client: kubeClient, Scheme: scheme}
	key := types.NamespacedName{Name: environment.Name, Namespace: environment.Namespace}

	_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
	requirements.NoError(err, "stop editor before commit")

	deletedEditor := new(corev1.Pod)
	require.Error(t, kubeClient.Get(ctx, types.NamespacedName{Name: editor.Name, Namespace: editor.Namespace}, deletedEditor), "editor Pod is removed before promotion")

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
	requirements.Len(persisted.Status.Revisions, 1, "the blank revision it was drafted from holds nothing, and nothing pins it")
	assertions.Equal(int64(2), persisted.Status.Revisions[0].Revision)
	assertions.Equal(draft.Name, persisted.Status.Revisions[0].VolumeClaimName)

	oldCurrent := new(corev1.PersistentVolumeClaim)
	assertions.True(apierrors.IsNotFound(kubeClient.Get(ctx, types.NamespacedName{Name: current.Name, Namespace: current.Namespace}, oldCurrent)), "collect the blank revision's PVC")
}

func TestWorkspaceEnvironmentImageOnlyAdvancesOnCommit(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	scheme := runtime.NewScheme()
	requirements.NoError(corev1.AddToScheme(scheme), "register core API types")
	requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")

	environment := &workspacesv1alpha1.WorkspaceEnvironment{
		ObjectMeta: metav1.ObjectMeta{Name: "image-snapshot", Namespace: testNamespace, UID: types.UID("environment-uid")},
		Spec:       workspacesv1alpha1.WorkspaceEnvironmentSpec{Image: "workspace:new", Storage: workspacesv1alpha1.PersistentStorageSpec{StorageClassName: testStorageClass, Size: resource.MustParse("10Gi")}},
		Status:     workspacesv1alpha1.WorkspaceEnvironmentStatus{CurrentRevision: 1, CurrentImage: "workspace:committed", CurrentVolumeClaimName: "image-snapshot-current-1"},
	}
	claim := environmentVolumeClaim(environment, environment.Status.CurrentVolumeClaimName, "")
	requirements.NoError(controllerutil.SetControllerReference(environment, claim, scheme), "own current PVC")
	claim.Status.Phase = corev1.ClaimBound
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(environment, claim).WithObjects(environment, claim).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).Build()
	reconciler := &WorkspaceEnvironmentReconciler{Client: kubeClient, Scheme: scheme}
	key := types.NamespacedName{Name: environment.Name, Namespace: environment.Namespace}

	_, err := reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: key})
	requirements.NoError(err, "reconcile edited image without commit")

	persisted := new(workspacesv1alpha1.WorkspaceEnvironment)
	requirements.NoError(kubeClient.Get(context.Background(), key, persisted), "get reconciled Environment")
	requirements.Equal("workspace:committed", persisted.Status.CurrentImage, "retain committed image until commit")
}

func TestEnvironmentRejectsForeignDraftBeforeMountOrCommit(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	environment := &workspacesv1alpha1.WorkspaceEnvironment{
		ObjectMeta: metav1.ObjectMeta{Name: "owner-check", Namespace: testNamespace, UID: "environment", Generation: 1},
		Spec:       workspacesv1alpha1.WorkspaceEnvironmentSpec{Image: testRuntimeImage, Commit: 1, Storage: workspacesv1alpha1.PersistentStorageSpec{StorageClassName: testStorageClass, Size: resource.MustParse("1Gi")}},
		Status:     workspacesv1alpha1.WorkspaceEnvironmentStatus{ObservedGeneration: 1, CurrentRevision: 1, CurrentImage: testRuntimeImage, CurrentVolumeClaimName: "current", DraftVolumeClaimName: "foreign", Conditions: []metav1.Condition{{Type: workspacesv1alpha1.WorkspaceEnvironmentConditionReady, Status: metav1.ConditionTrue, ObservedGeneration: 1}}},
	}
	draft := environmentVolumeClaim(environment, "foreign", "current")
	draft.OwnerReferences = []metav1.OwnerReference{{Kind: "WorkspaceEnvironment", Name: environment.Name, UID: "previous-incarnation", Controller: boolPointer(true)}}
	draft.Status.Phase = corev1.ClaimBound
	kube := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(environment).WithObjects(environment, draft).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).Build()
	// Matching clone metadata used to be enough to mount another owner's draft.
	_, reason, message, err := (&WorkspaceExecReconciler{Client: kube, APIReader: kube, Scheme: scheme}).resolveEnvironmentProcessTarget(t.Context(), &workspacesv1alpha1.WorkspaceExec{
		ObjectMeta: metav1.ObjectMeta{Namespace: environment.Namespace}, Spec: workspacesv1alpha1.WorkspaceExecSpec{TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Name: environment.Name}},
	})
	require.NoError(t, err)
	require.Equal(t, "VolumeClaimConflict", reason)
	require.Contains(t, message, "previous-incarnation")
	_, err = (&WorkspaceEnvironmentReconciler{Client: kube, Scheme: scheme}).Reconcile(t.Context(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(environment)})
	require.NoError(t, err)
	require.NoError(t, kube.Get(t.Context(), client.ObjectKeyFromObject(environment), environment))
	require.Equal(t, "current", environment.Status.CurrentVolumeClaimName, "foreign draft must not be promoted")
	require.Equal(t, "foreign", environment.Status.DraftVolumeClaimName, "retain diagnostic reference")
	condition := meta.FindStatusCondition(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady)
	require.NotNil(t, condition)
	require.Equal(t, "VolumeClaimConflict", condition.Reason)
	require.NoError(t, kube.Get(t.Context(), client.ObjectKeyFromObject(draft), draft), "do not delete foreign data")

	pods := new(corev1.PodList)
	require.NoError(t, kube.List(t.Context(), pods))
	require.Empty(t, pods.Items, "do not mount foreign data")
}

func TestWorkspaceEnvironmentWithoutAnImageNeedsARunnerImage(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	environment := &workspacesv1alpha1.WorkspaceEnvironment{
		ObjectMeta: metav1.ObjectMeta{Name: "imageless", Namespace: testNamespace, UID: types.UID("environment-uid")},
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			Storage: workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
		},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
		WithIndex(&workspacesv1alpha1.Workspace{}, environmentReferenceIndex, environmentReferenceNames).
		WithStatusSubresource(environment).
		WithObjects(environment).
		Build()
	reconciler := &WorkspaceEnvironmentReconciler{Client: kubeClient, Scheme: scheme}
	key := client.ObjectKeyFromObject(environment)

	_, err := reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: key})
	require.NoError(t, err)

	persisted := new(workspacesv1alpha1.WorkspaceEnvironment)
	require.NoError(t, kubeClient.Get(context.Background(), key, persisted))
	ready := meta.FindStatusCondition(persisted.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady)
	require.NotNil(t, ready)
	assert.Equal(t, reasonImageRequired, ready.Reason)
	assert.Error(t, kubeClient.Get(context.Background(), types.NamespacedName{Name: "environment-imageless-current-1", Namespace: testNamespace}, new(corev1.PersistentVolumeClaim)), "nothing is created without an image")
}
