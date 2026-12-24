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

package workspacectrl

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"
	clocktesting "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	environmentctrl "github.com/nekomeowww/rc/internal/controllers/workspaces/environment"
	"github.com/nekomeowww/rc/internal/lifecycle"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

func TestReconcileWorkspace(t *testing.T) {
	t.Parallel()

	t.Run("creates the home while a Worktree is provisioning", func(t *testing.T) {
		t.Parallel()
		requirements := require.New(t)
		scheme := newTestScheme(t)

		worktree := &repositoriesv1alpha1.Worktree{
			Name: "pending-worktree", Namespace: testNamespace,
			Spec: repositoriesv1alpha1.WorktreeSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: lifecycleRepositoryTestName}},
		}
		ws := &workspacesv1alpha1.Workspace{
			Name: "parallel-home", Namespace: testNamespace, UID: types.UID("parallel-home-uid"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image: testRuntimeImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass, Size: resource.MustParse("20Gi"),
				},
				Mounts: []workspacesv1alpha1.WorkspaceMount{{
					Name: lifecycleRepositoryTestName, Path: lifecycleRepositoryTestName, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name},
				}},
			},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).
			WithStatusSubresource(ws, worktree, &corev1.PersistentVolumeClaim{}).
			WithObjects(ws, worktree).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).Build()
		reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, Config: newTestManagerConfigStore(t)}
		key := client.ObjectKeyFromObject(ws)

		_, err := reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: key})
		requirements.NoError(err)

		home := new(corev1.PersistentVolumeClaim)
		requirements.NoError(kubeClient.Get(context.Background(), client.ObjectKey{Namespace: ws.Namespace, Name: "workspace-" + ws.Name + "-home"}, home), "home PVC starts provisioning without waiting for the Worktree")
	})

	t.Run("runs deferred Worktree and lifecycle actions", func(t *testing.T) {
		t.Parallel()
		assertions := assert.New(t)
		requirements := require.New(t)
		ctx := context.Background()
		scheme := newTestScheme(t)

		worktree := &repositoriesv1alpha1.Worktree{
			Name: "deferred-worktree", Namespace: testNamespace, UID: types.UID("deferred-worktree-uid"),
			Labels: map[string]string{"workspaces.rc.ayaka.io/generated-for": "lifecycle-workspace"},
			Spec: repositoriesv1alpha1.WorktreeSpec{
				RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: lifecycleRepositoryTestName}, Branch: "rc/lifecycle-workspace/repository",
			},
			Status: repositoriesv1alpha1.WorktreeStatus{
				VolumeClaimName: "deferred-worktree", WorktreePath: repositoryRootMountPath,
				Conditions: []metav1.Condition{{
					Type: repositoriesv1alpha1.WorktreeConditionVolumeReady, Status: metav1.ConditionTrue, Reason: "VolumeReady",
				}},
			},
		}
		ws := &workspacesv1alpha1.Workspace{
			Name: "lifecycle-workspace", Namespace: testNamespace, UID: types.UID("lifecycle-workspace-uid"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image: testRuntimeImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass, Size: resource.MustParse("20Gi"),
				},
				Mounts: []workspacesv1alpha1.WorkspaceMount{{
					Name: lifecycleRepositoryTestName, Path: lifecycleRepositoryTestName, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name},
				}},
				Lifecycle: &workspacesv1alpha1.WorkspaceLifecycle{
					Initialize: []workspacesv1alpha1.WorkspaceLifecycleAction{
						{Command: []string{lifecycleToolTestName, "prepare"}, WorkingDirectory: "/workspace/repository"},
						{Script: "printf initialized"},
					},
					BeforeStop: []workspacesv1alpha1.WorkspaceLifecycleAction{{Command: []string{lifecycleToolTestName, "cleanup"}}},
				},
			},
		}
		home := &corev1.PersistentVolumeClaim{
			Name: ws.Name, Namespace: ws.Namespace,
			OwnerReferences: []metav1.OwnerReference{{UID: ws.UID, Controller: new(true)}},
			Status:          corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).
			WithStatusSubresource(ws, worktree, home, &corev1.Pod{}).
			WithObjects(ws, worktree, home).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).Build()
		reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, Config: newTestManagerConfigStore(t)}
		key := client.ObjectKeyFromObject(ws)

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		requirements.NoError(err)

		pod := new(corev1.Pod)
		requirements.NoError(kubeClient.Get(ctx, key, pod))
		requirements.Len(pod.Spec.InitContainers, 3, "run deferred Git bootstrap before user initializers")
		assertions.Equal(worktrees.ContainerName(worktree.Namespace, worktree.Name, worktree.UID), pod.Spec.InitContainers[0].Name)
		assertions.Equal(testRunnerImage, pod.Spec.InitContainers[0].Image, "use the controller runner for internal Git initialization")
		bootstrapActions, err := lifecycle.Decode(pod.Spec.InitContainers[0].Command[3])
		requirements.NoError(err)
		requirements.Len(bootstrapActions, 1)
		assertions.Equal("/workspace/repository", bootstrapActions[0].WorkingDirectory)
		assertions.Contains(bootstrapActions[0].Command, worktree.Spec.Branch)
		initializeCommand, err := lifecycle.Decode(pod.Spec.InitContainers[1].Command[3])
		requirements.NoError(err)
		assertions.Equal(testRuntimeImage, pod.Spec.InitContainers[1].Image, "use the Workspace image for user lifecycle actions")
		assertions.Equal([]string{lifecycleToolTestName, "prepare"}, initializeCommand[0].Command)
		initializeScript, err := lifecycle.Decode(pod.Spec.InitContainers[2].Command[3])
		requirements.NoError(err)
		assertions.Equal("printf initialized", initializeScript[0].Script)
		requirements.NotNil(pod.Spec.Containers[0].Lifecycle)
		requirements.NotNil(pod.Spec.Containers[0].Lifecycle.PreStop)
		beforeStop, err := lifecycle.Decode(pod.Spec.Containers[0].Lifecycle.PreStop.Exec.Command[3])
		requirements.NoError(err)
		assertions.Equal([]string{lifecycleToolTestName, "cleanup"}, beforeStop[0].Command)

		// Mount admission updates Worktree metadata; status writers must re-fetch its resourceVersion.
		requirements.NoError(kubeClient.Get(ctx, client.ObjectKeyFromObject(worktree), worktree))
		worktree.Status.Conditions = append(worktree.Status.Conditions, metav1.Condition{
			Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue, Reason: "Initialized",
		})
		requirements.NoError(kubeClient.Status().Update(ctx, worktree))
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		requirements.NoError(err)
		requirements.NoError(kubeClient.Get(ctx, key, pod), "keep the generated Worktree mount after initialization")
	})

	t.Run("mounts Worktree metadata at a stable volume root", func(t *testing.T) {
		t.Parallel()

		const mountName = "source"

		assertions := assert.New(t)
		requirements := require.New(t)
		ctx := context.Background()
		scheme := newTestScheme(t)

		worktree := &repositoriesv1alpha1.Worktree{
			Name: "explicit", Namespace: testNamespace,
			Status: repositoriesv1alpha1.WorktreeStatus{
				VolumeClaimName: "explicit",
				WorktreePath:    "/repository/worktree/explicit",
				Conditions: []metav1.Condition{{
					Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue, Reason: "WorktreeReady",
				}},
			},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(worktree).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).Build()
		reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, Config: newTestManagerConfigStore(t)}
		ws := &workspacesv1alpha1.Workspace{
			Name: "explicit-worktree", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{Mounts: []workspacesv1alpha1.WorkspaceMount{{
				Name: mountName, Path: mountName, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name},
			}}},
		}

		resolved := &workspaceobj.ResolvedWorkspace{
			ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, ctx, ws),
		}
		err := (&workspace.Workspace{Raw: ws, Plan: resolved}).ResolveDependencies(ctx, reconciler.kube().Client())
		requirements.NoError(err)
		requirements.Len(resolved.VolumeMounts, 2)
		assertions.Equal(corev1.VolumeMount{Name: mountName, MountPath: "/workspace/source", SubPath: "worktree/explicit"}, resolved.VolumeMounts[0])
		assertions.Equal(corev1.VolumeMount{Name: mountName, MountPath: "/mnt/rc/worktrees/explicit"}, resolved.VolumeMounts[1])
	})

	t.Run("pins the revision recorded on the home", func(t *testing.T) {
		t.Parallel()
		requirements := require.New(t)
		ctx := context.Background()

		scheme := newTestScheme(t)

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name: "prepared", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image: "ghcr.io/example/workspace:latest",
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass,
					Size:             resource.MustParse("20Gi"),
				},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				CurrentRevision:        4,
				CurrentImage:           "ghcr.io/example/workspace:latest",
				CurrentVolumeClaimName: "prepared-current-4",
				Conditions: []metav1.Condition{{
					Type:   workspacesv1alpha1.WorkspaceEnvironmentConditionReady,
					Status: metav1.ConditionTrue,
					Reason: testEnvironmentReadyReason,
				}},
			},
		}
		ws := &workspacesv1alpha1.Workspace{
			Name: testWorkspaceName, Namespace: testNamespace, UID: types.UID("workspace-uid"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
				Environments: []workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: environment.Name}},
			},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			WithStatusSubresource(ws, environment, &workspacesv1alpha1.WorkspaceExec{}, &corev1.PersistentVolumeClaim{}, &corev1.Pod{}).
			WithObjects(environment, ws, revisionPVC(t, scheme, environment, environment.Status.CurrentVolumeClaimName)).
			Build()
		reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, Config: newTestManagerConfigStore(t)}
		key := types.NamespacedName{Name: ws.Name, Namespace: ws.Namespace}
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		requirements.NoError(err, "create Workspace home clone")

		// A home cloned before status.environments existed has no pin, and the
		// Environment has moved on since.
		persisted := new(workspacesv1alpha1.Workspace)
		requirements.NoError(kubeClient.Get(ctx, key, persisted))
		persisted.Status.Environments = nil
		requirements.NoError(kubeClient.Status().Update(ctx, persisted), "drop the pin")
		requirements.NoError(kubeClient.Get(ctx, client.ObjectKeyFromObject(environment), environment))
		environment.Status.CurrentRevision = 5
		environment.Status.CurrentVolumeClaimName = "prepared-current-5"
		requirements.NoError(kubeClient.Status().Update(ctx, environment), "advance the Environment")
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		requirements.NoError(err, "reconcile the unpinned Workspace")

		requirements.NoError(kubeClient.Get(ctx, key, persisted))
		requirements.Len(persisted.Status.Environments, 1, "pin the Home environment again")
		assert.Equal(t, int64(4), persisted.Status.Environments[0].Revision, "pin the revision recorded on the home, not the current one")
		outdated := meta.FindStatusCondition(persisted.Status.Conditions, workspacesv1alpha1.WorkspaceConditionOutdated)
		requirements.NotNil(outdated)
		assert.Equal(t, metav1.ConditionTrue, outdated.Status, "report the advanced Environment")
	})

	// This case switches the Home
	// environment of a Workspace whose home was cloned from another one: the
	// home holds the first environment's revision, so the Workspace must not pin
	// the second one to it.
	t.Run("refuses a home of another environment", func(t *testing.T) {
		t.Parallel()
		requirements := require.New(t)
		ctx := context.Background()

		scheme := newTestScheme(t)

		const image = "ghcr.io/example/workspace:home"

		environment := func(name string) *workspacesv1alpha1.WorkspaceEnvironment {
			return &workspacesv1alpha1.WorkspaceEnvironment{
				Name: name, Namespace: testNamespace,
				Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
					Image: image,
					Storage: workspacesv1alpha1.PersistentStorageSpec{
						StorageClassName: testStorageClass,
						Size:             resource.MustParse("20Gi"),
					},
				},
				Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
					CurrentRevision:        4,
					CurrentImage:           image,
					CurrentVolumeClaimName: name + "-current-4",
					Conditions: []metav1.Condition{{
						Type:   workspacesv1alpha1.WorkspaceEnvironmentConditionReady,
						Status: metav1.ConditionTrue,
						Reason: testEnvironmentReadyReason,
					}},
				},
			}
		}
		first, second := environment("home-a"), environment("home-b")
		ws := &workspacesv1alpha1.Workspace{
			Name: testWorkspaceName, Namespace: testNamespace, UID: types.UID("workspace-uid"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
				Environments: []workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: first.Name}},
			},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			WithStatusSubresource(ws, first, second, &workspacesv1alpha1.WorkspaceExec{}, &corev1.PersistentVolumeClaim{}, &corev1.Pod{}).
			WithObjects(first, second, ws, revisionPVC(t, scheme, first, first.Status.CurrentVolumeClaimName)).
			Build()
		reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, Config: newTestManagerConfigStore(t)}
		key := types.NamespacedName{Name: ws.Name, Namespace: ws.Namespace}
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		requirements.NoError(err, "create the home from the first environment")

		persisted := new(workspacesv1alpha1.Workspace)
		requirements.NoError(kubeClient.Get(ctx, key, persisted))
		persisted.Spec.Environments = []workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: second.Name}}
		requirements.NoError(kubeClient.Update(ctx, persisted), "switch the Home environment")
		requirements.NoError(kubeClient.Get(ctx, key, persisted))
		persisted.Status.Environments = nil
		requirements.NoError(kubeClient.Status().Update(ctx, persisted))
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		requirements.NoError(err)

		requirements.NoError(kubeClient.Get(ctx, key, persisted))
		assert.Empty(t, persisted.Status.Environments, "the second environment is not pinned to the first one's home")
		ready := meta.FindStatusCondition(persisted.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		requirements.NotNil(ready)
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, workspaceobj.ReasonHomeEnvironmentChanged, ready.Reason)
		assert.Contains(t, ready.Message, first.Name)
	})

	t.Run("clones the environment and creates the runtime", func(t *testing.T) {
		t.Parallel()
		assertions := assert.New(t)
		requirements := require.New(t)
		ctx := context.Background()

		scheme := newTestScheme(t)

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name: testHomeEnvironment, Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image: testLinuxImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass,
					Size:             resource.MustParse("20Gi"),
				},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				CurrentRevision:        4,
				CurrentImage:           testLinuxImage,
				CurrentVolumeClaimName: "prepared-current-4",
				Conditions: []metav1.Condition{{
					Type: workspacesv1alpha1.WorkspaceEnvironmentConditionReady, Status: metav1.ConditionTrue, Reason: testEnvironmentReadyReason,
				}},
			},
		}
		// The Prefix entry comes first: the Home environment is the entry that
		// is not a Prefix environment.
		prefix := &workspacesv1alpha1.WorkspaceEnvironment{
			Name: "py", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Scope:   workspacesv1alpha1.EnvironmentScopePrefix,
				Image:   testLinuxImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				CurrentRevision: 2,
				Revisions: []workspacesv1alpha1.EnvironmentRevision{{
					Revision:        2,
					VolumeClaimName: testPrefixEarlier,
				}},
			},
		}
		worktree := &repositoriesv1alpha1.Worktree{
			Name: "rc-main", Namespace: testNamespace,
			Spec: repositoriesv1alpha1.WorktreeSpec{
				RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: "rc"},
			},
			Status: repositoriesv1alpha1.WorktreeStatus{
				VolumeClaimName: "rc-main",
				WorktreePath:    repositoryRootMountPath,
				Conditions: []metav1.Condition{{
					Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue, Reason: "WorktreeReady",
				}},
			},
		}
		ws := &workspacesv1alpha1.Workspace{
			Name: testWorkspaceName, Namespace: testNamespace, UID: types.UID("workspace-uid"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
				Environments: []workspacesv1alpha1.WorkspaceEnvironmentReference{
					{Name: prefix.Name, Default: true},
					{Name: environment.Name},
				},
				Mounts: []workspacesv1alpha1.WorkspaceMount{{
					Name: "rc", Path: "rc", WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name},
				}},
			},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			WithStatusSubresource(ws, environment, worktree, &workspacesv1alpha1.WorkspaceExec{}, &corev1.PersistentVolumeClaim{}, &corev1.Pod{}).
			WithObjects(environment, prefix, worktree, ws, revisionPVC(t, scheme, environment, environment.Status.CurrentVolumeClaimName), revisionPVC(t, scheme, prefix, testPrefixEarlier)).
			Build()
		reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, Config: newTestManagerConfigStore(t)}
		key := types.NamespacedName{Name: ws.Name, Namespace: ws.Namespace}

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		requirements.NoError(err, "create Workspace home clone")

		home := new(corev1.PersistentVolumeClaim)
		requirements.NoError(kubeClient.Get(ctx, client.ObjectKey{Namespace: ws.Namespace, Name: "workspace-" + ws.Name + "-home"}, home), "get Workspace home PVC")
		requirements.NotNil(home.Spec.DataSource, "Environment Workspace clones current PVC")
		assertions.Equal(environment.Status.CurrentVolumeClaimName, home.Spec.DataSource.Name, "clone the committed revision")

		home.Status.Phase = corev1.ClaimBound
		requirements.NoError(kubeClient.Status().Update(ctx, home), "mark Workspace home bound")

		wrongRole := &rbacv1.Role{Name: workspaceobj.DefaultWorkspaceServiceAccount, Namespace: ws.Namespace, Rules: []rbacv1.PolicyRule{{Resources: []string{"wrong"}, Verbs: []string{"get"}}}}
		requirements.NoError(kubeClient.Create(ctx, wrongRole), "seed drifted shared Role")
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		requirements.NoError(err, "create Workspace runtime")

		pod := new(corev1.Pod)
		requirements.NoError(kubeClient.Get(ctx, key, pod), "get Workspace runtime Pod")
		requirements.Len(pod.Spec.Containers, 1, "runtime Pod has one supervisor container")
		requirements.NotNil(pod.Spec.SecurityContext, "runtime Pod has a security context")
		requirements.NotNil(pod.Spec.SecurityContext.FSGroupChangePolicy, "runtime skips recursive ownership changes when volume roots already match")
		assertions.Equal(corev1.FSGroupChangeOnRootMismatch, *pod.Spec.SecurityContext.FSGroupChangePolicy)
		requirements.NotNil(pod.Spec.Containers[0].SecurityContext, "runtime container has a SecurityContext")
		requirements.NotNil(pod.Spec.Containers[0].SecurityContext.AllowPrivilegeEscalation, "runtime container declares privilege escalation policy")
		assertions.Equal(environment.Status.CurrentImage, pod.Spec.Containers[0].Image, "use captured Environment image")
		assertions.Equal([]string{rcplatform.RCKubeExecutable, "serve"}, pod.Spec.Containers[0].Command, "run the injected supervisor")
		assertions.Equal("rc-workspace", pod.Spec.ServiceAccountName, "inject default namespaced ServiceAccount")
		assertions.NotEmpty(pod.Annotations[workspaceobj.WorkspacePlanFingerprintAnnotation], "record the plan fingerprint")
		assertions.False(*pod.Spec.Containers[0].SecurityContext.AllowPrivilegeEscalation, "prevent processes from gaining root")
		requirements.NotNil(pod.Spec.Containers[0].SecurityContext.Capabilities, "runtime container declares capabilities")
		assertions.Equal([]corev1.Capability{"ALL"}, pod.Spec.Containers[0].SecurityContext.Capabilities.Drop, "drop every runtime capability")
		assertions.Empty(pod.Spec.InitContainers, "normal Workspace does not inject sudoers or init containers")

		for _, volume := range pod.Spec.Volumes {
			assertions.NotEqual("sudoers", volume.Name, "normal Workspace has no sudoers volume")
		}

		assertions.Equal("/home/agent", pod.Spec.Containers[0].VolumeMounts[0].MountPath, "mount persistent home")
		assertions.Equal("/workspace", pod.Spec.Containers[0].VolumeMounts[1].MountPath, "reserve the hot Worktree mount root")
		assertions.Equal(corev1.MountPropagationHostToContainer, *pod.Spec.Containers[0].VolumeMounts[1].MountPropagation)
		assertions.True(metav1.IsControlledBy(pod, ws), "Workspace owns runtime Pod")
		assertions.Contains(pod.Spec.Containers[0].VolumeMounts, corev1.VolumeMount{
			Name:      testEnvironmentVolume,
			MountPath: "/opt/rc/envs/py",
			ReadOnly:  true,
		}, "mount the Prefix environment read-only under its own directory")

		prefixClaim := new(corev1.PersistentVolumeClaim)
		requirements.NoError(kubeClient.Get(ctx, client.ObjectKey{Namespace: ws.Namespace, Name: volumeclaim.WorkspaceEnvironmentName(ws.Name, "py")}, prefixClaim), "clone the Prefix revision")
		assertions.Equal([]corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, prefixClaim.Spec.AccessModes, "a clone belongs to one Workspace, which mounts it read-only")
		requirements.NotNil(prefixClaim.Spec.DataSource)
		assertions.Equal(testPrefixEarlier, prefixClaim.Spec.DataSource.Name)
		assertions.Contains(pod.Spec.Containers[0].Args, "--activation-file")

		serviceAccount := new(corev1.ServiceAccount)
		requirements.NoError(kubeClient.Get(ctx, types.NamespacedName{Name: "rc-workspace", Namespace: ws.Namespace}, serviceAccount), "get shared ServiceAccount")

		role := new(rbacv1.Role)
		requirements.NoError(kubeClient.Get(ctx, types.NamespacedName{Name: "rc-workspace", Namespace: ws.Namespace}, role), "get shared Role")
		assertions.Contains(role.Rules, rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{"persistentvolumeclaims"}, Verbs: []string{"get"}}, "nested rcctl can preflight storage with read-only access")
		assertions.Contains(role.Rules[1].Resources, "workspaceexecs", "nested rcctl can manage process resources")

		holders := worktreeHoldersOf(t, kubeClient, worktree)
		requirements.Len(holders, 1, "claim each writable Worktree atomically")
		assertions.Equal(ws.UID, holders[0].UID, "Workspace UID holds the Worktree writer")
		assertions.Equal(worktrees.Write, holders[0].Mode)

		leases := new(coordinationv1.LeaseList)
		requirements.NoError(kubeClient.List(ctx, leases, client.InNamespace(ws.Namespace)))
		assertions.Empty(leases.Items, "Worktree writers no longer use Leases")

		persisted := new(workspacesv1alpha1.Workspace)
		requirements.NoError(kubeClient.Get(ctx, key, persisted), "get reconciled Workspace")
		assertions.Equal([]workspacesv1alpha1.PinnedEnvironment{
			{
				Name:            environment.Name,
				Revision:        4,
				Image:           environment.Status.CurrentImage,
				VolumeClaimName: home.Name,
				Materialization: workspacesv1alpha1.EnvironmentMaterializationClone,
			},
			{
				Name:            prefix.Name,
				Revision:        2,
				VolumeClaimName: volumeclaim.WorkspaceEnvironmentName(ws.Name, "py"),
				Materialization: workspacesv1alpha1.EnvironmentMaterializationClone,
			},
		}, persisted.Status.Environments, "pin the cloned Home and Prefix revisions")
		assertions.Equal(environment.Status.CurrentImage, persisted.Status.RuntimeImage, "snapshot exact image string")
		assertions.Equal(home.Name, persisted.Status.HomeVolumeClaimName, "publish home PVC")
		ready := meta.FindStatusCondition(persisted.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		requirements.NotNil(ready, "publish Ready condition")
		assertions.Equal(metav1.ConditionFalse, ready.Status, "pending Pod is not ready")
		activeProcess := &workspacesv1alpha1.WorkspaceExec{
			Name: "active", Namespace: ws.Namespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: ws.Name},
				Command:   []string{"sleep", "60"},
			},
			Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning},
		}
		requirements.NoError(kubeClient.Create(ctx, activeProcess), "create active process")
		requirements.NoError(kubeClient.Status().Update(ctx, activeProcess), "mark process running")

		secondWorktree := worktree.DeepCopy()
		secondWorktree.Name = "rc-other"
		secondWorktree.UID = types.UID("second-worktree-uid")
		secondWorktree.ResourceVersion = ""
		requirements.NoError(kubeClient.Create(ctx, secondWorktree), "create second Worktree")
		requirements.NoError(kubeClient.Status().Update(ctx, secondWorktree), "publish second Worktree status")

		currentWorkspace := new(workspacesv1alpha1.Workspace)
		requirements.NoError(kubeClient.Get(ctx, key, currentWorkspace), "get Workspace before topology edit")
		originalMounts := append([]workspacesv1alpha1.WorkspaceMount(nil), currentWorkspace.Spec.Mounts...)
		currentWorkspace.Spec.Mounts = append(currentWorkspace.Spec.Mounts, workspacesv1alpha1.WorkspaceMount{Name: "other", Path: "other", WorktreeRef: &workspacesv1alpha1.LocalReference{Name: secondWorktree.Name}})
		requirements.NoError(kubeClient.Update(ctx, currentWorkspace), "request topology edit")
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		requirements.NoError(err, "accept hot Worktree mount while process is active")
		requirements.NoError(kubeClient.Get(ctx, key, pod), "retain runtime Pod for hot Worktree mount")
		assertions.Len(worktreeHoldersOf(t, kubeClient, secondWorktree), 1, "reserve the added Worktree without replacing the runtime")
		requirements.NoError(kubeClient.Get(ctx, key, currentWorkspace), "get Workspace to revert topology")
		currentWorkspace.Spec.Mounts = originalMounts
		requirements.NoError(kubeClient.Update(ctx, currentWorkspace), "revert blocked topology edit")
		requirements.NoError(kubeClient.Delete(ctx, activeProcess), "remove active process")

		foreign := holdset.Holder{Kind: worktrees.KindWorkspace, Name: "another", UID: "another-workspace-uid", Mode: worktrees.Write}

		requirements.NoError(kubeClient.Get(ctx, client.ObjectKeyFromObject(worktree), worktree))
		requirements.NoError(holdset.Encode(worktree, worktrees.HoldersAnnotation, holdset.State{Holders: []holdset.Holder{foreign}}))
		requirements.NoError(kubeClient.Update(ctx, worktree), "simulate Worktree writer loss")
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		requirements.NoError(err, "reconcile Worktree writer conflict")
		requirements.NoError(kubeClient.Get(ctx, key, pod), "a writer conflict on a Worktree not yet mounted keeps the runtime")
		requirements.NoError(kubeClient.Get(ctx, key, persisted))
		ready = meta.FindStatusCondition(persisted.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		requirements.NotNil(ready)
		assertions.Equal(workspaceobj.ReasonWorktreeInUse, ready.Reason, "surface the conflict as a condition")
		assertions.Contains(ready.Message, "Workspace/another")
		// Once a helper writes the Worktree, losing its writer unmounts it at once.
		requirements.NoError(kubeClient.Get(ctx, client.ObjectKeyFromObject(worktree), worktree))
		helper := &corev1.Pod{
			Name: "lost-writer-helper", Namespace: ws.Namespace,
			Labels: map[string]string{workspaceobj.WorkspaceManagedByLabel: ws.Name, workspaceobj.HotMountHelperLabel: workspaceobj.HotMountLabelValue}, Spec: corev1.PodSpec{Volumes: []corev1.Volume{{Name: "lost-source", PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: worktree.Status.VolumeClaimName}}}}}
		requirements.NoError(controllerutil.SetControllerReference(ws, helper, scheme))
		requirements.NoError(kubeClient.Create(ctx, helper))

		for range 3 {
			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			requirements.NoError(err, "reconcile lost Worktree writer")
		}

		assertions.True(apierrors.IsNotFound(kubeClient.Get(ctx, client.ObjectKeyFromObject(helper), new(corev1.Pod))), "stop writing a Worktree whose writer was lost")
	})

	// ROOT CAUSE: hasProcesses excluded never-used Workspaces from idle suspension.
	t.Run("suspends after the idle timeout", func(t *testing.T) {
		t.Parallel()

		for _, withExecution := range []bool{true, false} {
			ctx := context.Background()
			now := time.Now()
			ws, pod := runningWorkspace("idle", now.Add(-time.Minute))
			ws.Spec.IdleTimeout = &metav1.Duration{Duration: time.Second}
			objects := []client.Object{ws, pod}
			if withExecution {
				completed := metav1.NewTime(now.Add(-time.Minute))
				objects = append(objects, &workspacesv1alpha1.WorkspaceExec{
					Name: "codex-finished", Namespace: ws.Namespace,
					Spec:   workspacesv1alpha1.WorkspaceExecSpec{TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: ws.Name}, Command: []string{testTrueValue}},
					Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseSucceeded, CompletedAt: &completed},
				})
			}

			kubeClient := newRetentionTestClient(t, objects...)
			reconciler := withRetentionDefaults(t, &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient})
			key := client.ObjectKeyFromObject(ws)

			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err, "reconcile idle Workspace")

			persisted := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kubeClient.Get(ctx, key, persisted))
			require.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateSuspended, persisted.Spec.DesiredState, "release runtime compute after the idle timeout (with execution: %t)", withExecution)

			for range 3 {
				_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)
			}

			require.NoError(t, kubeClient.Get(ctx, key, persisted))
			assert.NotNil(t, persisted.Status.SuspendedAt, "record the confirmed suspension once the runtime Pod is gone (with execution: %t)", withExecution)
		}
	})

	t.Run("never mutates an unowned runtime Pod", func(t *testing.T) {
		t.Parallel()

		for _, desiredState := range []workspacesv1alpha1.WorkspaceDesiredState{
			workspacesv1alpha1.WorkspaceDesiredStateRunning,
			workspacesv1alpha1.WorkspaceDesiredStateSuspended,
		} {
			t.Run(string(desiredState), func(t *testing.T) {
				t.Parallel()
				requirements := require.New(t)
				ctx := context.Background()
				scheme := newTestScheme(t)

				automount := false
				ws := &workspacesv1alpha1.Workspace{
					Name: "pod-conflict-" + string(desiredState), Namespace: testNamespace,
					UID: types.UID("workspace-uid"), Finalizers: []string{workspaceFinalizer},
					Spec: workspacesv1alpha1.WorkspaceSpec{
						DesiredState: desiredState, Image: testRuntimeImage,
						Storage: &workspacesv1alpha1.PersistentStorageSpec{
							StorageClassName: testStorageClass, Size: resource.MustParse("20Gi"),
						},
						AutomountServiceAccountToken: &automount,
					},
					Status: workspacesv1alpha1.WorkspaceStatus{RuntimeImage: testRuntimeImage},
				}
				home := &corev1.PersistentVolumeClaim{
					Name: ws.Name, Namespace: ws.Namespace,
					OwnerReferences: []metav1.OwnerReference{{UID: ws.UID, Controller: new(true)}},
					Status:          corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
				}
				foreignPod := &corev1.Pod{
					Name: ws.Name, Namespace: ws.Namespace, UID: types.UID("foreign-pod-uid")}
				kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
					WithStatusSubresource(ws, home, foreignPod, &workspacesv1alpha1.WorkspaceExec{}).
					WithObjects(ws, home, foreignPod).
					Build()
				reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, Config: newTestManagerConfigStore(t)}
				key := client.ObjectKeyFromObject(ws)

				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				requirements.NoError(err, "report runtime Pod ownership conflict")

				persistedPod := new(corev1.Pod)
				requirements.NoError(kubeClient.Get(ctx, key, persistedPod), "retain unowned same-name Pod")
				requirements.Equal(foreignPod.UID, persistedPod.UID, "never replace the unowned Pod")

				persistedWorkspace := new(workspacesv1alpha1.Workspace)
				requirements.NoError(kubeClient.Get(ctx, key, persistedWorkspace), "get conflicted Workspace")
				condition := meta.FindStatusCondition(persistedWorkspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
				requirements.NotNil(condition, "publish conflict condition")
				requirements.Equal("RuntimePodConflict", condition.Reason, "identify ownership conflict")
			})
		}
	})

	t.Run("leaves an unowned Pod of the same name on deletion", func(t *testing.T) {
		t.Parallel()
		requirements := require.New(t)
		ctx := context.Background()
		scheme := newTestScheme(t)

		ws := &workspacesv1alpha1.Workspace{
			Name: "delete-pod-conflict", Namespace: testNamespace, UID: types.UID("workspace-uid"),
			Finalizers: []string{workspaceFinalizer}}
		foreignPod := &corev1.Pod{
			Name: ws.Name, Namespace: ws.Namespace, UID: types.UID("foreign-pod-uid")}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			WithStatusSubresource(ws, foreignPod, &workspacesv1alpha1.WorkspaceExec{}).
			WithObjects(ws, foreignPod).
			Build()
		reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, Config: newTestManagerConfigStore(t)}
		key := client.ObjectKeyFromObject(ws)

		requirements.NoError(kubeClient.Delete(ctx, ws), "request Workspace deletion")
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		requirements.NoError(err, "finalize Workspace without mutating unowned Pod")
		requirements.NoError(kubeClient.Get(ctx, key, new(corev1.Pod)), "retain unowned same-name Pod")
		err = kubeClient.Get(ctx, key, new(workspacesv1alpha1.Workspace))
		requirements.Error(err, "delete Workspace after cleaning only its owned resources")
	})
}

func worktreeHoldersOf(t *testing.T, reader client.Reader, worktree *repositoriesv1alpha1.Worktree) []holdset.Holder {
	t.Helper()

	current := new(repositoriesv1alpha1.Worktree)
	require.NoError(t, reader.Get(context.Background(), client.ObjectKeyFromObject(worktree), current))
	state, err := worktrees.Decode(current)
	require.NoError(t, err)

	return state.Holders
}

var testPods = corev1.Resource(string(corev1.ResourcePods))

const testQuotaMessage = "exceeded quota: compute, requested: limits.cpu=4, used: limits.cpu=6, limited: limits.cpu=8"

func rejectKind[T client.Object](groupResource schema.GroupResource, cause error) func(client.Object) error {
	return func(obj client.Object) error {
		if _, matches := obj.(T); !matches {
			return nil
		}

		return apierrors.NewForbidden(groupResource, obj.GetName(), cause)
	}
}

func TestAdmissionRejection(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	// A quota or admission policy refusing the runtime Pod used to surface only as
	// a reconcile error, so the Workspace looked like it was still starting and a
	// caller waiting for Ready waited without any explanation.
	t.Run("publishes and retries a rejected runtime Pod", func(t *testing.T) {
		t.Parallel()
		fixture := newAdmissionFixture(t, true)
		fixture.reject = rejectKind[*corev1.Pod](testPods, errors.New(testQuotaMessage))

		result := fixture.reconcile(t)

		ready := fixture.ready(t)
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, ready.Reason)
		assert.Contains(t, ready.Message, "Workspace runtime Pod was rejected by the API server")
		assert.Contains(t, ready.Message, testQuotaMessage, "the message names the quota and the exceeded resource")
		assert.Equal(t, fixture.workspace.Generation, ready.ObservedGeneration)
		assert.Equal(t, fixture.workspace.Generation, fixture.workspace.Status.ObservedGeneration)
		assert.Equal(t, admissionRetryInitial, result.RequeueAfter)
		assert.Equal(t, 1, fixture.creates)
		assert.Empty(t, fixture.workspace.Status.PodName, "no runtime Pod was created")

		// An unrelated event inside the backoff does not repeat the create.
		fixture.clock.Step(2 * time.Second)
		result = fixture.reconcile(t)
		assert.Equal(t, 1, fixture.creates)
		assert.Equal(t, admissionRetryInitial-2*time.Second, result.RequeueAfter)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, fixture.ready(t).Reason)

		// A still-exhausted quota doubles the wait, up to the bound.
		fixture.clock.Step(admissionRetryInitial)
		result = fixture.reconcile(t)
		assert.Equal(t, 2, fixture.creates)
		assert.Equal(t, 2*admissionRetryInitial, result.RequeueAfter)

		for range 6 {
			fixture.clock.Step(result.RequeueAfter)
			result = fixture.reconcile(t)
		}

		assert.Equal(t, admissionRetryMax, result.RequeueAfter)

		// Once the quota frees up, the next retry creates the Pod without user action.
		fixture.reject = nil
		fixture.clock.Step(result.RequeueAfter)
		fixture.reconcile(t)

		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), new(corev1.Pod)))
		ready = fixture.ready(t)
		assert.Equal(t, workspaceobj.ReasonStarting, ready.Reason, "a successful create clears AdmissionRejected")

		_, pending := fixture.reconciler.admissionRetries.Pending(reconcilex.FormatAdmissionRetryKey(fixture.workspace.UID, fixture.workspace.Generation, admissionSubjectRuntime))
		assert.False(t, pending)
	})

	t.Run("retries a rejected runtime Pod at once after a spec change", func(t *testing.T) {
		t.Parallel()
		fixture := newAdmissionFixture(t, true)
		fixture.reject = rejectKind[*corev1.Pod](testPods, errors.New(`violates PodSecurity "restricted:latest"`))
		fixture.reconcile(t)
		require.Equal(t, 1, fixture.creates)

		fixture.workspace.Spec.DefaultWorkingDirectory = "/workspace/code"
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))

		fixture.workspace.Generation++ // The fake client does not advance generation.
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))
		fixture.reject = nil
		fixture.reconcile(t)

		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), new(corev1.Pod)), "a new generation is not held back by the old backoff")
	})

	t.Run("keeps a server error as a reconcile error", func(t *testing.T) {
		t.Parallel()
		fixture := newAdmissionFixture(t, true)
		fixture.reject = func(obj client.Object) error {
			if _, isPod := obj.(*corev1.Pod); !isPod {
				return nil
			}

			return apierrors.NewInternalError(errors.New("failed calling webhook: connection refused"))
		}

		_, err := fixture.reconciler.Reconcile(fixture.ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(fixture.workspace)})

		require.Error(t, err, "a server fault retries through the controller rate limiter")
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), fixture.workspace))

		if ready := meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady); ready != nil {
			assert.NotEqual(t, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, ready.Reason)
		}
	})

	t.Run("publishes a rejected home PersistentVolumeClaim", func(t *testing.T) {
		t.Parallel()
		fixture := newAdmissionFixture(t, false)

		const storageQuota = "exceeded quota: storage, requested: requests.storage=1Gi, used: requests.storage=10Gi, limited: requests.storage=10Gi"

		fixture.reject = rejectKind[*corev1.PersistentVolumeClaim](corev1.Resource(string(corev1.ResourcePersistentVolumeClaims)), errors.New(storageQuota))

		result := fixture.reconcile(t)

		ready := fixture.ready(t)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, ready.Reason)
		assert.Contains(t, ready.Message, storageQuota)

		storage := meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionStorageReady)
		require.NotNil(t, storage)
		assert.Equal(t, metav1.ConditionFalse, storage.Status)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, storage.Reason)
		assert.Equal(t, admissionRetryInitial, result.RequeueAfter)
		assert.Empty(t, fixture.workspace.Status.HomeVolumeClaimName, "a rejected home is not recorded, so it is not reported as lost later")

		fixture.reject = nil
		fixture.clock.Step(result.RequeueAfter)
		fixture.reconcile(t)

		assert.Equal(t, "Provisioning", fixture.ready(t).Reason)
		require.NotEmpty(t, fixture.workspace.Status.HomeVolumeClaimName)
		home := client.ObjectKey{Name: fixture.workspace.Status.HomeVolumeClaimName, Namespace: fixture.workspace.Namespace}
		require.NoError(t, fixture.client.Get(fixture.ctx, home, new(corev1.PersistentVolumeClaim)))
	})

	t.Run("reports a rejected hot-mount helper Pod", func(t *testing.T) {
		t.Parallel()
		fixture := newAdmissionFixture(t, true)
		runtimePod := &corev1.Pod{
			Name: fixture.workspace.Name, Namespace: fixture.workspace.Namespace, UID: types.UID("runtime-uid"),
			Spec: corev1.PodSpec{NodeName: "admission-node"},
			Status: corev1.PodStatus{
				Phase:      corev1.PodRunning,
				Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			},
		}
		fixture.reject = rejectKind[*corev1.Pod](testPods, errors.New(`violates PodSecurity "baseline:latest": privileged`))

		const mountName = "rejected"

		mount := workspaceobj.HotWorktreeMount{Name: mountName, Worktree: mountName, Path: mountName, ClaimName: mountName}

		err := fixture.reconciler.hotMounter.Sync(fixture.ctx, fixture.reconciler.kube().Client(), fixture.reconciler.kube().LiveReader(), fixture.workspace, runtimePod, []workspaceobj.HotWorktreeMount{mount}, false, testRunnerImage)

		rej, ok := asRejection(err)
		require.True(t, ok)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, rej.Reason)
		assert.Contains(t, rej.Message, "Hot Worktree mount rejected Pod was rejected by the API server")
		assert.Contains(t, rej.Message, "privileged")
	})

	t.Run("classifies create errors", func(t *testing.T) {
		t.Parallel()

		pods := testPods
		terminating := apierrors.NewForbidden(pods, "runtime", errors.New("namespace is being terminated"))

		terminating.ErrStatus.Details.Causes = []metav1.StatusCause{{Type: corev1.NamespaceTerminatingCause}}

		for _, testCase := range []struct {
			name     string
			err      error
			rejected bool
		}{
			{name: "quota", err: apierrors.NewForbidden(pods, "runtime", errors.New(testQuotaMessage)), rejected: true},
			{name: "policy reported as invalid", err: apierrors.NewInvalid(schema.GroupKind{Kind: "Pod"}, "runtime", field.ErrorList{field.Forbidden(field.NewPath("spec"), "denied by policy")}), rejected: true},
			{name: "namespace terminating", err: terminating, rejected: false},
			{name: "webhook unreachable", err: apierrors.NewInternalError(errors.New("failed calling webhook")), rejected: false},
			{name: "server timeout", err: apierrors.NewServerTimeout(pods, "create", 1), rejected: false},
			{name: "throttled", err: apierrors.NewTooManyRequests("slow down", 1), rejected: false},
			{name: "already exists", err: apierrors.NewAlreadyExists(pods, "runtime"), rejected: false},
		} {
			assert.Equal(t, testCase.rejected, reconcilex.IsAdmissionRejected(testCase.err), testCase.name)
		}
	})

	t.Run("bounds the published message", func(t *testing.T) {
		t.Parallel()

		err := apierrors.NewForbidden(testPods, "runtime", errors.New(strings.Repeat("é", 4*reconcilex.AdmissionMessageLimit)))

		message := reconcilex.FormatAdmissionRejection("Workspace runtime Pod", err)

		assert.Len(t, []rune(message), reconcilex.AdmissionMessageLimit)
		assert.True(t, strings.HasSuffix(message, "..."))
	})
}

const testRepositoryMount = "repository-mount"

func TestWorkspaceConditions(t *testing.T) {
	t.Parallel()

	assertCondition := func(t *testing.T, ws *workspacesv1alpha1.Workspace, condType string, status metav1.ConditionStatus, reason string) {
		t.Helper()

		cond := meta.FindStatusCondition(ws.Status.Conditions, condType)
		require.NotNil(t, cond, condType)
		assert.Equal(t, status, cond.Status, "%s: %s", condType, cond.Message)
		if reason != "" {
			assert.Equal(t, reason, cond.Reason, "%s: %s", condType, cond.Message)
		}
	}

	t.Run("reports each condition of a running Workspace", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		ws := fixture.workspace
		assertCondition(t, ws, workspacesv1alpha1.WorkspaceConditionRuntimeReady, metav1.ConditionFalse, workspaceobj.ReasonStarting)
		assertCondition(t, ws, workspacesv1alpha1.WorkspaceConditionReady, metav1.ConditionFalse, "")

		fixture.setPodReady(t, "conditions-runtime")
		result := fixture.reconcile(t)
		assert.Zero(t, result.RequeueAfter)

		for _, condType := range []string{
			workspacesv1alpha1.WorkspaceConditionRuntimeResolved,
			workspacesv1alpha1.WorkspaceConditionDependenciesReady,
			workspacesv1alpha1.WorkspaceConditionStorageReady,
			workspacesv1alpha1.WorkspaceConditionRuntimeReady,
			workspacesv1alpha1.WorkspaceConditionMountsReady,
			workspacesv1alpha1.WorkspaceConditionReady,
		} {
			assertCondition(t, ws, condType, metav1.ConditionTrue, "")
		}

		for _, condType := range []string{
			workspacesv1alpha1.WorkspaceConditionSuspended,
			workspacesv1alpha1.WorkspaceConditionOutdated,
			workspacesv1alpha1.WorkspaceConditionResourcesResizing,
			workspacesv1alpha1.WorkspaceConditionStorageResizing,
		} {
			assertCondition(t, ws, condType, metav1.ConditionFalse, "")
		}

		assert.Nil(t, meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDeletionBlocked),
			"DeletionBlocked is reported only while the Workspace is deleted")
		assert.Equal(t, ws.Generation, ws.Status.ObservedGeneration)
	})

	t.Run("reports DependenciesReady until a mounted Repository is ready", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.pod))
		fixture.workspace.Spec.Mounts = []workspacesv1alpha1.WorkspaceMount{
			{
				Name:          testRepositoryMount,
				Path:          testRepositoryMount,
				RepositoryRef: &workspacesv1alpha1.LocalReference{Name: testRepositoryMount},
			},
		}
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))

		noPod := func(t *testing.T) {
			t.Helper()

			err := fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), new(corev1.Pod))
			assert.True(t, apierrors.IsNotFound(err), "no runtime Pod starts without its dependencies")
		}

		result := fixture.reconcile(t)
		assert.Zero(t, result.RequeueAfter, "the Repository watch wakes the Workspace")
		assertCondition(t, fixture.workspace, workspacesv1alpha1.WorkspaceConditionDependenciesReady, metav1.ConditionFalse, workspaceobj.ReasonRepositoryNotFound)
		assertCondition(t, fixture.workspace, workspacesv1alpha1.WorkspaceConditionReady, metav1.ConditionFalse, "")
		noPod(t)

		repository := &repositoriesv1alpha1.Repository{Name: testRepositoryMount, Namespace: fixture.workspace.Namespace}
		require.NoError(t, fixture.client.Create(fixture.ctx, repository))

		result = fixture.reconcile(t)
		assert.Zero(t, result.RequeueAfter)
		assertCondition(t, fixture.workspace, workspacesv1alpha1.WorkspaceConditionDependenciesReady, metav1.ConditionFalse, workspaceobj.ReasonRepositoryNotReady)
		noPod(t)

		repository.Status.VolumeClaimName = "source-volume"
		meta.SetStatusCondition(&repository.Status.Conditions, metav1.Condition{
			Type:   repositoriesv1alpha1.RepositoryConditionStorageReady,
			Status: metav1.ConditionTrue,
			Reason: "Bound",
		})
		// The fixture registers no status subresource for Repositories.
		require.NoError(t, fixture.client.Update(fixture.ctx, repository))

		for range 2 {
			fixture.reconcile(t)
		}

		assertCondition(t, fixture.workspace, workspacesv1alpha1.WorkspaceConditionDependenciesReady, metav1.ConditionTrue, reasonDependenciesResolved)

		pod := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), pod), "the runtime Pod starts once the Repository is ready")
		assert.True(t, lo.ContainsBy(pod.Spec.Volumes, func(volume corev1.Volume) bool {
			return volume.PersistentVolumeClaim != nil && volume.PersistentVolumeClaim.ClaimName == "source-volume"
		}), "the Pod mounts the Repository volume")
	})

	t.Run("reports Suspended through a suspend, a wake, and a deletion", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		fixture.setPodReady(t, "lifecycle-runtime")
		fixture.reconcile(t)
		key := client.ObjectKeyFromObject(fixture.workspace)

		fixture.workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))

		for range 3 {
			result := fixture.reconcile(t)
			assert.Zero(t, result.RequeueAfter)
		}

		assertCondition(t, fixture.workspace, workspacesv1alpha1.WorkspaceConditionSuspended, metav1.ConditionTrue, "")
		assertCondition(t, fixture.workspace, workspacesv1alpha1.WorkspaceConditionReady, metav1.ConditionFalse, "")
		assert.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, key, new(corev1.Pod))), "suspension deletes the runtime Pod")
		assert.Empty(t, fixture.workspace.Status.PodName)
		require.NoError(t, fixture.client.Get(fixture.ctx, key, new(corev1.PersistentVolumeClaim)), "suspension keeps the Home PVC")

		fixture.workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))

		for range 2 {
			fixture.reconcile(t)
		}

		assertCondition(t, fixture.workspace, workspacesv1alpha1.WorkspaceConditionSuspended, metav1.ConditionFalse, "")
		require.NoError(t, fixture.client.Get(fixture.ctx, key, new(corev1.Pod)), "a wake starts a runtime Pod")
		fixture.setPodReady(t, "woken-runtime")
		fixture.reconcile(t)
		assertCondition(t, fixture.workspace, workspacesv1alpha1.WorkspaceConditionReady, metav1.ConditionTrue, "")

		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.workspace))

		for range 3 {
			_, err := fixture.reconciler.Reconcile(fixture.ctx, requestFor(fixture.workspace))
			require.NoError(t, err)
		}

		assert.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, key, new(workspacesv1alpha1.Workspace))), "the finalizer is removed")
		assert.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, key, new(corev1.Pod))), "deletion removes the runtime Pod")
	})
}

func TestWorkspaceStatus(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// A Pod watch could requeue a Workspace before the informer observed the
	// previous Ready patch. Using that cached resourceVersion made the next
	// status patch conflict with the controller's own successful write.
	// Fetch the Workspace live so the second pass sees Ready already published.
	t.Run("handles a Pod event before the Workspace cache catches up", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)

		var lagging *workspacesv1alpha1.Workspace

		fixture.reconciler = withClients(fixture.reconciler, interceptor.NewClient(fixture.client, interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if ws, ok := obj.(*workspacesv1alpha1.Workspace); ok && lagging != nil && key == client.ObjectKeyFromObject(lagging) {
					lagging.DeepCopyInto(ws)

					return nil
				}

				return c.Get(ctx, key, obj, opts...)
			},
		}), fixture.client)
		stale := fixture.workspace.DeepCopy()
		fixture.setPodReady(t, "ready-runtime")
		fixture.reconcile(t)
		require.NotEqual(t, stale.ResourceVersion, fixture.workspace.ResourceVersion)
		require.True(t, meta.IsStatusConditionTrue(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady))

		lagging = stale
		version := fixture.workspace.ResourceVersion
		fixture.reconcile(t)
		assert.Equal(t, version, fixture.workspace.ResourceVersion, "Ready must remain unchanged")
	})

	t.Run("reports StorageReady as bound, lost, or conflicting", func(t *testing.T) {
		t.Parallel()
		fixture := newRuntimeRecoveryFixture(t)
		storage := meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionStorageReady)
		require.NotNil(t, storage)
		assert.Equal(t, metav1.ConditionTrue, storage.Status)
		assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimBound, storage.Reason)

		home := new(corev1.PersistentVolumeClaim)
		homeKey := client.ObjectKey{Namespace: fixture.workspace.Namespace, Name: fixture.workspace.Status.HomeVolumeClaimName}
		require.NoError(t, fixture.client.Get(fixture.ctx, homeKey, home))
		home.OwnerReferences[0].UID = "previous-workspace"
		require.NoError(t, fixture.client.Update(fixture.ctx, home))
		fixture.reconcile(t)
		storage = meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionStorageReady)
		assert.Equal(t, metav1.ConditionFalse, storage.Status)
		assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimConflict, storage.Reason)

		require.NoError(t, fixture.client.Delete(fixture.ctx, home))
		fixture.reconcile(t)
		storage = meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionStorageReady)
		assert.Equal(t, metav1.ConditionFalse, storage.Status)
		assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimLost, storage.Reason)
		assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimLost, meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady).Reason)
		assert.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, homeKey, new(corev1.PersistentVolumeClaim))), "never recreate a lost home")
	})

	t.Run("reports a missing runtime before replacement", func(t *testing.T) {
		t.Parallel()
		fixture := newRuntimeRecoveryFixture(t)
		fixture.setPodReady(t, "ready-runtime")
		fixture.reconcile(t)
		require.True(t, meta.IsStatusConditionTrue(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady))
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.pod))
		fixture.reconcile(t)
		ready := meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonRuntimeMissing, ready.Reason)
		assert.Contains(t, ready.Message, fixture.pod.Name)
		fixture.reconcile(t)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), new(corev1.Pod)), "replace the missing runtime")
		assert.Equal(t, workspaceobj.ReasonStarting, meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady).Reason)
	})

	t.Run("names the blockers of a blocked deletion", func(t *testing.T) {
		t.Parallel()

		const foreignFinalizer = "example.com/keep"

		fixture := newRuntimeRecoveryFixture(t)
		execution := &workspacesv1alpha1.WorkspaceExec{
			Name: "still-running", Namespace: fixture.workspace.Namespace,
			Spec:   workspacesv1alpha1.WorkspaceExecSpec{TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: fixture.workspace.Name}, Command: []string{testTrueValue}},
			Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning},
		}
		require.NoError(t, fixture.client.Create(fixture.ctx, execution))
		fixture.workspace.Finalizers = append(fixture.workspace.Finalizers, foreignFinalizer)
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.workspace))

		fixture.reconcile(t)
		blocked := meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDeletionBlocked)
		require.NotNil(t, blocked)
		assert.Equal(t, metav1.ConditionTrue, blocked.Status)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonWaitingForExecutions, blocked.Reason)
		assert.Contains(t, blocked.Message, execution.Name)

		writes := 0
		fixture.reconciler = withClients(fixture.reconciler, countStatusWrites(fixture.client, &writes), fixture.client)
		fixture.reconcile(t)
		assert.Zero(t, writes, "no patch while the blocker is unchanged")

		require.NoError(t, fixture.client.Delete(fixture.ctx, execution))
		fixture.reconcile(t)
		blocked = meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDeletionBlocked)
		require.NotNil(t, blocked)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonWaitingForPods, blocked.Reason)
		assert.Equal(t, 1, writes, "a changed blocker is one status patch")
		assert.Contains(t, blocked.Message, fixture.pod.Name)

		// One pass clears the blocker; the pass its status write starts
		// removes the finalizer.
		fixture.reconcile(t)
		assert.Nil(t, meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDeletionBlocked), "clear the blocker when the finalizer is done")
		fixture.reconcile(t)
		assert.Equal(t, []string{foreignFinalizer}, fixture.workspace.Finalizers)
	})

	// This case changes the spec while
	// a reconcile runs, as `rcctl workspace mount` does, and expects the status
	// to describe the generation the reconcile read: a client waiting for the new
	// generation must not take a status computed from the old spec as its own.
	t.Run("observes the generation it reconciled", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
		ws := lifecycleWorkspace(now)
		ws.Generation = 7
		ws.Spec.Environments = []workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: "missing"}}
		scheme := newTestScheme(t)
		base := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&workspacesv1alpha1.Workspace{}).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			WithObjects(ws).Build()
		reads := 0
		kubeClient := interceptor.NewClient(base, interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			err := c.Get(ctx, key, obj, opts...)
			if err != nil {
				return err
			}

			if read, ok := obj.(*workspacesv1alpha1.Workspace); ok {
				reads++
				if reads == 1 {
					// The reconcile reads the spec before the mount was added.
					read.Generation = 6
				}
			}

			return nil
		}})
		reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Config: newTestManagerConfigStore(t)}

		_, err := reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
		require.NoError(t, err)

		persisted := new(workspacesv1alpha1.Workspace)
		require.NoError(t, base.Get(context.Background(), client.ObjectKeyFromObject(ws), persisted))
		assert.Equal(t, int64(6), persisted.Status.ObservedGeneration, "the status describes the spec the reconcile read")
		ready := meta.FindStatusCondition(persisted.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, int64(6), ready.ObservedGeneration)
		assert.False(t, conditions.ReadyAtGeneration(persisted.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady, 7, persisted.Status.ObservedGeneration),
			"a client waiting for generation 7 keeps waiting")
	})
}

func TestEnvironmentStatus(t *testing.T) {
	t.Parallel()

	t.Run("reports StorageReady as bound or lost", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name: "storage-env", Namespace: testNamespace, UID: "storage-env-uid",
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{Image: testRuntimeImage, Storage: workspacesv1alpha1.PersistentStorageSpec{StorageClassName: testStorageClass, Size: resource.MustParse("1Gi")}},
		}
		kube := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(environment, &corev1.PersistentVolumeClaim{}).WithObjects(environment).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).Build()
		reconciler := &environmentctrl.WorkspaceEnvironmentReconciler{Client: kube, Scheme: scheme, Config: newTestManagerConfigStore(t)}
		key := client.ObjectKeyFromObject(environment)
		reconcileEnvironment := func() *metav1.Condition {
			t.Helper()
			_, err := reconciler.Reconcile(t.Context(), reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.NoError(t, kube.Get(t.Context(), key, environment))

			return meta.FindStatusCondition(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionStorageReady)
		}
		storage := reconcileEnvironment()
		assert.Equal(t, "Provisioning", storage.Reason)

		claim := new(corev1.PersistentVolumeClaim)
		claimKey := client.ObjectKey{Namespace: testNamespace, Name: environment.Status.CurrentVolumeClaimName}
		require.NoError(t, kube.Get(t.Context(), claimKey, claim))
		claim.Status.Phase = corev1.ClaimBound
		require.NoError(t, kube.Status().Update(t.Context(), claim))

		storage = reconcileEnvironment()
		assert.Equal(t, metav1.ConditionTrue, storage.Status)
		assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimBound, storage.Reason)

		require.NoError(t, kube.Delete(t.Context(), claim))

		storage = reconcileEnvironment()
		assert.Equal(t, metav1.ConditionFalse, storage.Status)
		assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimLost, storage.Reason)
		assert.True(t, apierrors.IsNotFound(kube.Get(t.Context(), claimKey, new(corev1.PersistentVolumeClaim))), "never recreate committed content")
	})
}

// ROOT CAUSE:
//
// In WorkspaceReconciler.setWorkspaceStatus, the `reason == reasonStarting`
// branch unconditionally overwrote `current.Status.RuntimePodName = current.Name`.
// When a Workspace had adopted a WarmPool Pod (whose name differs from the
// Workspace name) and was still starting (for example waiting for readiness),
// setWorkspaceStatus clobbered Status.RuntimePodName, causing the next
// reconcile to miss the adopted Pod and create a second runtime Pod on the same
// Home PVC. In addition, pre-pod-creation wake paths (stopping a warm-suspend
// hold Pod or cancelling archive Jobs) passed reasonStarting and stamped
// Status.RuntimePodName before any runtime Pod existed.
//
// Guard reasonStarting with `if current.Status.RuntimePodName == ""` and use
// reasonProvisioning when waiting for hold Pods or archive Jobs to clear before
// creating the runtime Pod.
func TestSetWorkspaceStatus(t *testing.T) {
	t.Parallel()

	t.Run("does not stamp runtime pod name while waiting for warm-suspend hold pod to stop", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.pod))

		fixture.workspace.Status.PodName = ""
		require.NoError(t, fixture.client.Status().Update(fixture.ctx, fixture.workspace))

		holdPod := &corev1.Pod{
			Name:       storagearchive.HoldPodName(fixture.workspace),
			Namespace:  fixture.workspace.Namespace,
			Finalizers: []string{"example.com/hold-test"},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       testArchiveKind,
					Name:       fixture.workspace.Name,
					UID:        fixture.workspace.UID,
					Controller: new(true),
				},
			},
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{
					{
						Name:  "hold",
						Image: testRuntimeImage,
					},
				},
			},
		}
		require.NoError(t, fixture.client.Create(fixture.ctx, holdPod))

		_, err := fixture.reconciler.Reconcile(fixture.ctx, reconcile.Request{
			Namespace: fixture.workspace.Namespace,
			Name:      fixture.workspace.Name,
		})
		require.NoError(t, err)

		updated := new(workspacesv1alpha1.Workspace)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), updated))
		assert.Empty(t, updated.Status.PodName, "RuntimePodName must stay empty until a runtime Pod exists")
	})

	// ROOT CAUSE:
	//
	// In WorkspaceReconciler.setWorkspaceStatusAtGeneration, reason == "Replacing"
	// unconditionally cleared current.Status.RuntimePodName to "". When the
	// replaced runtime Pod was an adopted WarmPool Pod whose name differs from
	// workspace.Name and it remained Terminating (holding a finalizer / RWO PVC),
	// the next reconcile looked up workspace.Name instead of the adopted Pod name,
	// got NotFound, and created a second runtime Pod concurrently on the same PVC.
	//
	// Preserve Status.RuntimePodName while Replacing (like Stopping), and update
	// or clear it only after the old Pod is actually absent in
	// reconcileRuntimePodCreate.
	t.Run("keeps adopted warm pool runtime pod name while replacing until pod is gone", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.pod))

		adoptedPodName := "warm-pool-pod-replace"
		adoptedPod := &corev1.Pod{
			Name:       adoptedPodName,
			Namespace:  fixture.workspace.Namespace,
			UID:        "adopted-replace-uid",
			Finalizers: []string{"example.com/hold-terminating"},
			Annotations: map[string]string{
				workspaceobj.WorkspacePlanFingerprintAnnotation: "stale-topology",
			},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       testArchiveKind,
					Name:       fixture.workspace.Name,
					UID:        fixture.workspace.UID,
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
				Conditions: []corev1.PodCondition{
					{
						Type:   corev1.PodReady,
						Status: corev1.ConditionTrue,
					},
				},
			},
		}
		require.NoError(t, fixture.client.Create(fixture.ctx, adoptedPod))

		fixture.workspace.Status.PodName = adoptedPodName
		require.NoError(t, fixture.client.Status().Update(fixture.ctx, fixture.workspace))

		req := reconcile.Request{
			NamespacedName: client.ObjectKeyFromObject(fixture.workspace),
		}

		// First reconcile detects topology drift, deletes the adopted Pod, and publishes Replacing.
		_, err := fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)

		ws := new(workspacesv1alpha1.Workspace)
		require.NoError(t, fixture.client.Get(fixture.ctx, req.NamespacedName, ws))
		ready := meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, "Replacing", ready.Reason)
		assert.Equal(t, adoptedPodName, ws.Status.PodName, "must keep tracking the adopted Pod while it is terminating")

		// Second reconcile while the adopted Pod is still Terminating must report Stopping
		// and must NOT create a second Pod named workspace.Name.
		_, err = fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)

		require.NoError(t, fixture.client.Get(fixture.ctx, req.NamespacedName, ws))
		ready = meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, "Stopping", ready.Reason)
		assert.Equal(t, adoptedPodName, ws.Status.PodName)

		err = fixture.client.Get(fixture.ctx, client.ObjectKey{Namespace: fixture.workspace.Namespace, Name: fixture.workspace.Name}, new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "must not create a replacement Pod while the adopted Pod is still terminating")

		// Once the adopted Pod finishes terminating, the next reconcile creates the
		// replacement Pod named workspace.Name and updates Status.RuntimePodName.
		terminating := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKey{Namespace: fixture.workspace.Namespace, Name: adoptedPodName}, terminating))
		terminating.Finalizers = nil
		require.NoError(t, fixture.client.Update(fixture.ctx, terminating))

		_, err = fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)

		require.NoError(t, fixture.client.Get(fixture.ctx, req.NamespacedName, ws))
		assert.Equal(t, fixture.workspace.Name, ws.Status.PodName, "must stamp the new replacement Pod name once created")
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKey{Namespace: fixture.workspace.Namespace, Name: fixture.workspace.Name}, new(corev1.Pod)))
	})
}

// ROOT CAUSE:
//
// Retention can update the idle deadline after the runtime Pod is deleted
// but before the runtime controller publishes Stopping. The stale patch
// surfaced as a reconcile error. The conflict now ends the pass without an
// error or a requeue: the competing write's event starts a pass from a new
// read, which neither repeats the deletion nor creates a replacement Pod.
func TestWorkspaceSuspendStatusConflict(t *testing.T) {
	t.Parallel()

	for _, interleave := range []bool{false, true} {
		name := "serialized"
		if interleave {
			name = "retention runs between Pod deletion and status patch"
		}

		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRuntimeRecoveryFixture(t)
			f.setPodReady(t, "ready-runtime")
			f.reconcile(t)
			ws := f.workspace
			ready := meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
			require.NotNil(t, ready)
			require.Equal(t, metav1.ConditionTrue, ready.Status)

			ws.Spec.IdleTimeout = &metav1.Duration{Duration: 15 * time.Minute}
			require.NoError(t, f.client.Update(f.ctx, ws))
			req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)}
			retention := withRetentionDefaults(t, &WorkspaceReconciler{
				Client: f.client, APIReader: f.client,
				Clock: clocktesting.NewFakeClock(ready.LastTransitionTime.Add(16 * time.Minute)),
			})
			_, err := retention.Reconcile(f.ctx, req)
			require.NoError(t, err)
			require.NoError(t, f.client.Get(f.ctx, req.NamespacedName, ws))
			require.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateSuspended, ws.Spec.DesiredState)
			require.NotNil(t, ws.Status.Lifecycle)
			require.NotNil(t, ws.Status.Lifecycle.IdleSuspendAt)

			f.restart()

			var creates, deletes int

			f.reconciler.Client = interceptor.NewClient(f.client, interceptor.Funcs{
				Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
					if _, ok := obj.(*corev1.Pod); ok {
						creates++
					}

					return c.Create(ctx, obj, opts...)
				},
				Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					if _, ok := obj.(*corev1.Pod); !ok {
						return c.Delete(ctx, obj, opts...)
					}

					deletes++
					deleteErr := c.Delete(ctx, obj, opts...)
					if deleteErr != nil {
						return deleteErr
					}
					if interleave {
						_, err := retention.Reconcile(f.ctx, req)
						require.NoError(t, err)
					}

					return nil
				},
			})
			result, err := f.reconciler.Reconcile(f.ctx, req)
			require.NoError(t, err)
			if interleave {
				require.Zero(t, result.RequeueAfter, "the competing write's event starts the next pass")

				current := new(workspacesv1alpha1.Workspace)
				require.NoError(t, f.client.Get(f.ctx, req.NamespacedName, current))
				require.NotEqual(t, ws.ResourceVersion, current.ResourceVersion)
				require.NotNil(t, current.Status.Lifecycle)
				assert.Nil(t, current.Status.Lifecycle.IdleSuspendAt, "retention cleared the idle deadline while the Pod was being removed")
			}

			f.reconcile(t)
			_, err = retention.Reconcile(f.ctx, req)
			require.NoError(t, err)
			f.reconcile(t)
			assert.Equal(t, 1, deletes)
			assert.Zero(t, creates)
			assert.True(t, apierrors.IsNotFound(f.client.Get(f.ctx, req.NamespacedName, new(corev1.Pod))))
			require.NotNil(t, ws.Status.Lifecycle)
			assert.Equal(t, workspacesv1alpha1.WorkspaceAutomaticSuspendIdle, ws.Status.Lifecycle.LastAutomaticSuspendReason)
			assert.NotNil(t, ws.Status.SuspendedAt)
			ready = meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
			require.NotNil(t, ready)
			assert.Equal(t, workspaceobj.ReasonSuspended, ready.Reason)
		})
	}
}
