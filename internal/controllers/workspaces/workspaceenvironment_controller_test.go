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
	"encoding/json"
	stderrors "errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/report"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/environmentclaims"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

func TestReconcileWorkspaceEnvironment(t *testing.T) {
	t.Parallel()

	t.Run("creates the current volume", func(t *testing.T) {
		t.Parallel()
		assertions := assert.New(t)
		requirements := require.New(t)

		scheme := runtime.NewScheme()
		requirements.NoError(corev1.AddToScheme(scheme), "register core API types")
		requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name: "node-rust", Namespace: testNamespace, UID: types.UID("environment-uid"),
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
		reconciler := &WorkspaceEnvironmentReconciler{Client: kubeClient, Scheme: scheme, Config: newTestManagerConfigStore(t)}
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
	})

	t.Run("gives the editor passwordless sudo", func(t *testing.T) {
		t.Parallel()
		assertions := assert.New(t)
		requirements := require.New(t)
		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name: "sudo", Namespace: testNamespace,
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
		assertions.Equal(rcplatform.RCKubeDirectory, pod.Spec.Containers[0].VolumeMounts[2].MountPath, "mount the injected rc-kube")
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
		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme))
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name: "editor-update", Namespace: testNamespace, UID: types.UID("environment-uid"), Generation: 2,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{Image: "workspace:v2"},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				ObservedGeneration: 1, EditorPodName: "editor-update-editor",
			},
		}
		previous := environment.DeepCopy()
		previous.Spec.Image = "workspace:v1"
		editor, err := environmentEditorPod(previous, "editor-update-draft-1")
		require.NoError(t, err)
		require.NoError(t, controllerutil.SetControllerReference(environment, editor, scheme))
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, environmentReferenceIndex, environmentReferenceNames).
			WithStatusSubresource(environment, editor).
			WithObjects(environment, editor).
			Build()
		reconciler := &WorkspaceEnvironmentReconciler{Client: kubeClient, Scheme: scheme, Config: newTestManagerConfigStore(t)}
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
	})

	t.Run("commits an idle draft", func(t *testing.T) {
		t.Parallel()
		assertions := assert.New(t)
		requirements := require.New(t)
		ctx := context.Background()

		scheme := runtime.NewScheme()
		requirements.NoError(corev1.AddToScheme(scheme), "register core API types")
		requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name: "python", Namespace: testNamespace, UID: types.UID("environment-uid"),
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
		editor, err := environmentEditorPod(environment, draft.Name)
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
		reconciler := &WorkspaceEnvironmentReconciler{Client: kubeClient, Scheme: scheme, Config: newTestManagerConfigStore(t)}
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
	})

	t.Run("advances the image only on commit", func(t *testing.T) {
		t.Parallel()
		requirements := require.New(t)
		scheme := runtime.NewScheme()
		requirements.NoError(corev1.AddToScheme(scheme), "register core API types")
		requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name: "image-snapshot", Namespace: testNamespace, UID: types.UID("environment-uid"),
			Spec:   workspacesv1alpha1.WorkspaceEnvironmentSpec{Image: "workspace:new", Storage: workspacesv1alpha1.PersistentStorageSpec{StorageClassName: testStorageClass, Size: resource.MustParse("10Gi")}},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{CurrentRevision: 1, CurrentImage: "workspace:committed", CurrentVolumeClaimName: "image-snapshot-current-1"},
		}
		claim := environmentVolumeClaim(environment, environment.Status.CurrentVolumeClaimName, "")
		requirements.NoError(controllerutil.SetControllerReference(environment, claim, scheme), "own current PVC")
		claim.Status.Phase = corev1.ClaimBound
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(environment, claim).WithObjects(environment, claim).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).Build()
		reconciler := &WorkspaceEnvironmentReconciler{Client: kubeClient, Scheme: scheme, Config: newTestManagerConfigStore(t)}
		key := types.NamespacedName{Name: environment.Name, Namespace: environment.Namespace}

		_, err := reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: key})
		requirements.NoError(err, "reconcile edited image without commit")

		persisted := new(workspacesv1alpha1.WorkspaceEnvironment)
		requirements.NoError(kubeClient.Get(context.Background(), key, persisted), "get reconciled Environment")
		requirements.Equal("workspace:committed", persisted.Status.CurrentImage, "retain committed image until commit")
	})

	t.Run("rejects a foreign draft before mount or commit", func(t *testing.T) {
		t.Parallel()

		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme))
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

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
				Kind:       "WorkspaceEnvironment",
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
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, environmentReferenceIndex, environmentReferenceNames).
			Build()

		// Matching clone metadata used to be enough to mount another owner's draft.
		// WorkspaceEnvironmentReconciler must reject the foreign draft when an active
		// exec requests an editor, and WorkspaceExecReconciler stays read-only.
		envReconciler := &WorkspaceEnvironmentReconciler{
			Client:    kube,
			APIReader: kube,
			Scheme:    scheme,
			Config:    newTestManagerConfigStore(t),
		}
		_, err := envReconciler.Reconcile(t.Context(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(environment)})
		require.NoError(t, err)
		require.NoError(t, kube.Get(t.Context(), client.ObjectKeyFromObject(environment), environment))

		condition := meta.FindStatusCondition(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady)
		require.NotNil(t, condition)
		require.Equal(t, metav1.ConditionFalse, condition.Status)
		require.Equal(t, workspacesv1alpha1.ReasonVolumeClaimConflict, condition.Reason)
		require.Contains(t, condition.Message, "previous-incarnation")

		_, reason, message, err := (&WorkspaceExecReconciler{
			Client:    kube,
			APIReader: kube,
			Scheme:    scheme,
		}).resolveEnvironmentProcessTarget(t.Context(), process)
		require.NoError(t, err)
		require.Equal(t, reasonTargetNotReady, reason)
		require.Contains(t, message, "previous-incarnation")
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
		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme))
		require.NoError(t, rbacv1.AddToScheme(scheme))
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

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
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, environmentReferenceIndex, environmentReferenceNames).
			Build()
		reconciler := &WorkspaceEnvironmentReconciler{
			Client:    kube,
			APIReader: kube,
			Scheme:    scheme,
			Config:    newTestManagerConfigStore(t),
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
		assert.Equal(t, "Provisioning", draftReady.Reason)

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
		assert.Equal(t, "Starting", draftReady.Reason)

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

		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme))
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name: "imageless", Namespace: testNamespace, UID: types.UID("environment-uid"),
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				OS:      corev1.Windows,
				Storage: workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
			},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, environmentReferenceIndex, environmentReferenceNames).
			WithStatusSubresource(environment).
			WithObjects(environment).
			Build()
		reconciler := &WorkspaceEnvironmentReconciler{Client: kubeClient, Scheme: scheme, Config: newTestManagerConfigStore(t)}
		key := client.ObjectKeyFromObject(environment)

		_, err := reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		persisted := new(workspacesv1alpha1.WorkspaceEnvironment)
		require.NoError(t, kubeClient.Get(context.Background(), key, persisted))
		ready := meta.FindStatusCondition(persisted.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, workspaceobj.ReasonImageRequired, ready.Reason)
		assert.Error(t, kubeClient.Get(context.Background(), types.NamespacedName{Name: "environment-imageless-current-1", Namespace: testNamespace}, new(corev1.PersistentVolumeClaim)), "nothing is created without an image")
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
			scheme := newArchiveTestScheme(t)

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
						Kind:       auditTestEnvironmentKind,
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
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
				Build()

			reconciler := &WorkspaceEnvironmentReconciler{
				Client:    kubeClient,
				APIReader: kubeClient,
				Scheme:    scheme,
				Config:    newTestManagerConfigStore(t),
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

// ROOT CAUSE:
//
// WorkspaceExecReconciler.resolveEnvironmentProcessTarget created the draft
// PVC with environmentVolumeClaim, which passed an empty EnvDefaults and did
// not inspect the source PVC's Spec.VolumeMode. When managerConfig defaulted
// env storage to Block while environment.Spec.Storage.VolumeMode was nil,
// current-1 was created with volumeMode: Block, but draft-2 was created with
// volumeMode: Filesystem, causing CSI volume cloning to fail. Similarly,
// Workspace home and prefix clones from an Environment PVC did not inherit the
// source PVC's actual VolumeMode when spec.storage.volumeMode was nil.
//
// Preserve the source PVC's VolumeMode on cloned PVCs and apply resolved
// managerConfig EnvDefaults as fallback.
func TestEnvironmentCloneVolumeMode(t *testing.T) {
	t.Parallel()

	newFixture := func(t *testing.T, env *workspacesv1alpha1.WorkspaceEnvironment) *environmentsFixture {
		t.Helper()

		ws := environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: env.Name})
		f := newEnvironmentsFixture(t, ws, env)
		source := f.claim(env.Status.Revisions[0].VolumeClaimName)
		source.Spec.VolumeMode = new(corev1.PersistentVolumeBlock)
		require.NoError(t, f.client.Update(t.Context(), source))
		source.Status.Phase = corev1.ClaimBound
		require.NoError(t, f.client.Status().Update(t.Context(), source))

		return f
	}

	checkClone := func(t *testing.T, claim *corev1.PersistentVolumeClaim, source string) {
		t.Helper()
		require.NotNil(t, claim.Spec.DataSource)
		assert.Equal(t, source, claim.Spec.DataSource.Name)
		assert.Equal(t, new(corev1.PersistentVolumeBlock), claim.Spec.VolumeMode)
	}

	revision := workspacesv1alpha1.EnvironmentRevision{
		Revision:        1,
		VolumeClaimName: testHomeRevision,
	}

	t.Run("draft inherits the current volume mode", func(t *testing.T) {
		t.Parallel()

		env := testHomeEnvironmentWith(revision)
		env.Status.CurrentVolumeClaimName = testHomeRevision
		f := newFixture(t, env)
		exec := &workspacesv1alpha1.WorkspaceExec{
			Name:      "edit-block-draft",
			Namespace: env.Namespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
					Name: env.Name,
				},
			},
		}
		require.NoError(t, f.client.Create(t.Context(), exec))

		envReconciler := &WorkspaceEnvironmentReconciler{
			Client:    f.client,
			APIReader: f.client,
			Scheme:    f.client.Scheme(),
			Config:    newTestManagerConfigStore(t),
		}
		_, err := envReconciler.Reconcile(t.Context(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(env)})
		require.NoError(t, err)

		execReconciler := &WorkspaceExecReconciler{
			Client:    f.client,
			APIReader: f.client,
			Scheme:    f.client.Scheme(),
		}
		_, reason, _, err := execReconciler.resolveEnvironmentProcessTarget(t.Context(), exec)
		require.NoError(t, err)
		assert.Equal(t, reasonTargetNotReady, reason)
		checkClone(t, f.claim(volumeclaim.Name(volumeclaim.EnvironmentDraft, env.Name, 2)), testHomeRevision)
	})

	t.Run("home inherits the selected revision mode", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t, testHomeEnvironmentWith(revision))
		f.reconcile()
		checkClone(t, f.claim(f.workspace().Status.HomeVolumeClaimName), testHomeRevision)
	})

	t.Run("prefix inherits the selected revision mode", func(t *testing.T) {
		t.Parallel()

		env := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
			Revision:        3,
			VolumeClaimName: testPrefixRevision,
		})
		f := newFixture(t, env)
		f.start()
		checkClone(t, f.claim(volumeclaim.WorkspaceEnvironmentName(testWorkspaceName, env.Name)), testPrefixRevision)
	})
}

// ROOT CAUSE:
//
// WorkspaceEnvironmentReconciler.environmentImage read only the static
// RunnerImage and WindowsRunnerImage struct fields (populated from CLI flag
// defaults, e.g. runner:latest) and ignored r.Config (managerConfig). When a
// WorkspaceEnvironment was created without spec.image (such as via `rcctl env
// create` without `--image`), status.currentImage was set to runner:latest
// instead of managerConfig.config.runtime.runnerImage.
//
// Read runtime images from r.Config when available, falling back to the static
// struct fields only when r.Config is nil.
func TestEnvironmentImageDefaults(t *testing.T) {
	t.Parallel()

	const (
		linuxImage   = "example.com/runner:linux"
		windowsImage = "example.com/runner:windows"
		customImage  = "example.com/runner:custom"
	)

	store, err := managerconfig.NewStore(managerconfig.ManagerConfig{
		Runtime: managerconfig.RuntimeConfig{
			RunnerImage:        linuxImage,
			WindowsRunnerImage: windowsImage,
		},
	}, nil, "")
	require.NoError(t, err)

	for _, tc := range []struct {
		name  string
		os    corev1.OSName
		image string
		want  string
	}{
		{name: "uses the configured Linux runner", want: linuxImage},
		{name: "uses the configured Windows runner", os: corev1.Windows, want: windowsImage},
		{name: "preserves an explicit image", image: customImage, want: customImage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := &workspacesv1alpha1.WorkspaceEnvironment{
				Name:      "default-image-env",
				Namespace: testNamespace,
				UID:       "default-image-env-uid",
				Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
					OS:      tc.os,
					Image:   tc.image,
					Storage: workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("5Gi")},
				},
			}
			kube := k8stest.NewFakeClientBuilder(t, env).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
				WithIndex(&workspacesv1alpha1.Workspace{}, environmentReferenceIndex, environmentReferenceNames).
				WithStatusSubresource(env, &corev1.PersistentVolumeClaim{}).
				Build()
			r := &WorkspaceEnvironmentReconciler{
				Client: kube,
				Scheme: kube.Scheme(),
				Config: store,
			}
			key := client.ObjectKeyFromObject(env)
			_, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.NoError(t, kube.Get(t.Context(), key, env))
			assert.Equal(t, tc.want, env.Status.CurrentImage)
		})
	}
}

func environmentEditorPod(environment *workspacesv1alpha1.WorkspaceEnvironment, draftClaimName string) (*corev1.Pod, error) {
	return workspaceobj.NewEditorPod(environment, draftClaimName, environment.EditorImage(), testRCKubeImage)
}

func environmentVolumeClaim(environment *workspacesv1alpha1.WorkspaceEnvironment, name string, source string) *corev1.PersistentVolumeClaim {
	return environmentclaims.New(environment, environmentclaims.Inputs{
		Name:             name,
		SourceClaimName:  source,
		VolumeMode:       environment.Spec.Storage.VolumeModeOrDefault(),
		StorageClassName: environment.Spec.Storage.StorageClassName,
	})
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

// testFailedBuildStep is a step that failed a build.
const testFailedBuildStep = "tools"

func TestEnvironmentBuildResultTransient(t *testing.T) {
	t.Parallel()

	failed := func(log string) workspaceobj.EnvironmentBuildResult {
		return workspaceobj.EnvironmentBuildResult{Apply: &report.ApplyResult{FailedStep: &report.FailedStep{Name: testFailedBuildStep, LogTail: log}}}
	}

	assert.True(t, failed("curl: (56) GnuTLS recv error (-110): The TLS connection was non-properly terminated.").Transient())
	assert.True(t, failed("Failed to download primary link https://example.com/sdk.tar.gz").Transient())
	assert.True(t, failed("dial tcp: lookup example.com: Temporary failure in name resolution").Transient())
	assert.True(t, workspaceobj.EnvironmentBuildResult{Unreadable: "the apply container exited with code 1: read: connection reset by peer"}.Transient())
	assert.False(t, failed("mise ERROR xcodegen is not available on linux").Transient())
	assert.False(t, failed("error: no matching package found for jq").Transient())
	assert.False(t, workspaceobj.EnvironmentBuildResult{}.Transient())
}

// ROOT CAUSE:
//
// In WorkspaceEnvironmentReconciler.reconcileEnvironmentCommit, the controller
// created the immutable revision ConfigMap without recording capturedImage,
// deleted the pending commit ConfigMap, and then called Status().Update. If
// Status().Update failed or the process crashed between deleting pending and
// persisting Status, the next reconcile entered resolveCommitContent, found
// existingRev, and returned capturedImage="" — permanently losing the captured
// image for that revision.
//
// Persist capturedImage in an annotation on the revision ConfigMap when
// creating the revision, and recover it from existingRev in
// resolveCommitContent.
func TestResolveCommitContent(t *testing.T) {
	t.Parallel()

	t.Run("preserves capturedImage across crash recovery when status update fails after revision creation", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme))
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

		const captured = "registry.example.com/captured:rev1"

		rev1CM := &corev1.ConfigMap{
			Name:      workspaceobj.EnvironmentRevisionConfigMapName("capture-env", 1),
			Namespace: testNamespace,
			Data: map[string]string{
				workspacesv1alpha1.EnvironmentEnvSpecKey: "schemaVersion: envspec/v1\nplatform:\n  arch: amd64\nbase:\n  image: ubuntu:24.04\n",
			},
		}

		env := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:       "capture-env",
			Namespace:  testNamespace,
			UID:        "capture-env-uid",
			Generation: 2,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image:  testRuntimeImage,
				Commit: 1,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("10Gi"),
				},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				CurrentRevision:        1,
				CurrentVolumeClaimName: "capture-env-rev-1",
				DraftVolumeClaimName:   "capture-env-draft",
				Revisions: []workspacesv1alpha1.EnvironmentRevision{
					{
						Revision:        1,
						VolumeClaimName: "capture-env-rev-1",
						Image:           captured,
						EnvSpecRef: &workspacesv1alpha1.LocalReference{
							Name: rev1CM.Name,
						},
					},
				},
			},
		}

		draftPVC := &corev1.PersistentVolumeClaim{
			Name:      "capture-env-draft",
			Namespace: testNamespace,
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       auditTestEnvironmentKind,
					Name:       env.Name,
					UID:        env.UID,
					Controller: new(true),
				},
			},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{
					corev1.ReadWriteOnce,
				},
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceStorage: resource.MustParse("10Gi"),
					},
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{
				Phase: corev1.ClaimBound,
			},
		}

		baseClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(env, draftPVC).
			WithObjects(env, rev1CM, draftPVC).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		statusPatchCalls := 0
		wrappedClient := interceptor.NewClient(baseClient, interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				if sub == auditTestStatusSub {
					statusPatchCalls++
					if statusPatchCalls == 1 {
						return stderrors.New("simulated crash before status update")
					}
				}

				return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
			},
		})

		reconciler := &WorkspaceEnvironmentReconciler{
			Client:    wrappedClient,
			APIReader: wrappedClient,
			Scheme:    scheme,
			Config:    newTestManagerConfigStore(t),
		}

		req := reconcile.Request{
			NamespacedName: client.ObjectKeyFromObject(env),
		}

		// First attempt creates rev-2 ConfigMap, then fails status patch.
		_, err := reconciler.Reconcile(ctx, req)
		require.Error(t, err)

		// Second attempt recovers from existing rev-2 ConfigMap and succeeds.
		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		updated := new(workspacesv1alpha1.WorkspaceEnvironment)
		require.NoError(t, baseClient.Get(ctx, client.ObjectKeyFromObject(env), updated))
		rev2 := workspaceobj.FindEnvironmentRevision(updated.Status, 2)
		require.NotNil(t, rev2)
		assert.Equal(t, captured, rev2.Image, "capturedImage must survive crash recovery from existing revision ConfigMap")
		assert.Equal(t, captured, updated.Status.CurrentImage, "Status.CurrentImage must reflect the captured image of the promoted revision")
	})

	// ROOT CAUSE:
	//
	// Both commit promotion (workspaceenvironment_controller.go) and EnvSpec
	// build promotion (environment_build.go) unconditionally assigned
	// current.Status.CurrentImage = r.environmentConfig(...).RunnerImage().ToValue()
	// even when the promoted revision recorded a captured image on entry.Image.
	// As a result, Status.CurrentImage contradicted the API doc ("the exact image
	// string associated with currentRevision") and rcctl env inspect showed the
	// base runner image instead of the captured image.
	//
	// Prefer entry.Image when non-empty, falling back to RunnerImage().
	t.Run("records captured image in Status.CurrentImage on build promotion", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme))
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

		const (
			baseRunner = "registry.example.com/rc/runner:base"
			captured   = "registry.example.com/envs/built@sha256:def456"
		)

		env := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:       "built-captured",
			Namespace:  testNamespace,
			UID:        "built-captured-uid",
			Generation: 2,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image: baseRunner,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass,
					Size:             resource.MustParse("10Gi"),
				},
				Distribution: &workspacesv1alpha1.EnvironmentDistribution{
					Image: &workspacesv1alpha1.EnvironmentImageDistribution{
						Repository: "registry.example.com/envs/built",
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				CurrentRevision:        1,
				CurrentImage:           baseRunner,
				CurrentVolumeClaimName: "built-captured-current-1",
			},
		}

		published, err := json.Marshal(report.BuildResult{
			Outcome:     report.OutcomeSucceeded,
			ResolvedEnv: &envspec.ResolvedEnv{Image: captured},
		})
		require.NoError(t, err)
		applied, err := json.Marshal(builder.ApplyResult{})
		require.NoError(t, err)

		buildPod := &corev1.Pod{
			Name:      workspaceobj.EnvironmentBuildName(env.Name),
			Namespace: env.Namespace,
			Annotations: map[string]string{
				environmentBuildClaimAnnotation: "built-captured-current-2",
			},
			Spec: corev1.PodSpec{
				InitContainers: []corev1.Container{
					{Name: rcplatform.BuildPublishContainerName},
				},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodSucceeded,
				InitContainerStatuses: []corev1.ContainerStatus{
					{
						Name: rcplatform.BuildPublishContainerName,
						State: corev1.ContainerState{
							Terminated: &corev1.ContainerStateTerminated{Message: string(published)},
						},
					},
				},
				ContainerStatuses: []corev1.ContainerStatus{
					{
						Name: rcplatform.BuildApplyContainerName,
						State: corev1.ContainerState{
							Terminated: &corev1.ContainerStateTerminated{Message: string(applied)},
						},
					},
				},
			},
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithIndex(&workspacesv1alpha1.Workspace{}, environmentReferenceIndex, environmentReferenceNames).
			WithStatusSubresource(env, buildPod).
			WithObjects(env, buildPod).
			Build()

		reconciler := &WorkspaceEnvironmentReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Config:    newTestManagerConfigStore(t),
		}

		scope, scopeErr := reconcilex.NewScope(env, reconciler.kube())
		require.NoError(t, scopeErr)

		envCtx := &environmentContext{
			Context: ctx,
			Scope:   scope,
		}

		err = reconciler.promoteEnvironmentBuild(
			envCtx,
			env,
			buildPod,
			workspaceobj.EnvironmentRevisionContent{},
			&workspacesv1alpha1.EnvironmentBuildStatus{
				Phase: workspacesv1alpha1.EnvironmentBuildPhaseSucceeded,
			},
		)
		require.NoError(t, err)
		require.NoError(t, envCtx.Flush(ctx))

		updated := new(workspacesv1alpha1.WorkspaceEnvironment)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(env), updated))
		assert.Equal(t, int64(2), updated.Status.CurrentRevision)
		assert.Equal(t, captured, updated.Status.CurrentImage, "Status.CurrentImage must reflect the captured image of the built revision")
	})
}
