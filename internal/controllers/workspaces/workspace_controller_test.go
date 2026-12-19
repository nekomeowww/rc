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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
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

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/lifecycle"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/workspacemodel"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	statusSubresource           = "status"
	repositoryRootMountPath     = workspacemodel.RepositoryRootMountPath
	lifecycleRepositoryTestName = "repository"
	lifecycleToolTestName       = "tool"
	testRunnerImage             = "ghcr.io/example/rc/runner:test"
	testRCKubeImage             = "ghcr.io/example/rc/rc-kube:test"
)

func TestWorkspaceCreatesHomeWhileWorktreeIsProvisioning(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	scheme := runtime.NewScheme()
	requirements.NoError(corev1.AddToScheme(scheme))
	requirements.NoError(coordinationv1.AddToScheme(scheme))
	requirements.NoError(rbacv1.AddToScheme(scheme))
	requirements.NoError(repositoriesv1alpha1.AddToScheme(scheme))
	requirements.NoError(workspacesv1alpha1.AddToScheme(scheme))

	worktree := &repositoriesv1alpha1.Worktree{
		Name: "pending-worktree", Namespace: testNamespace,
		Spec: repositoriesv1alpha1.WorktreeSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: lifecycleRepositoryTestName}},
	}
	workspace := &workspacesv1alpha1.Workspace{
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
		WithStatusSubresource(workspace, worktree, &corev1.PersistentVolumeClaim{}).
		WithObjects(workspace, worktree).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).Build()
	reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, RunnerImage: testRunnerImage}
	key := client.ObjectKeyFromObject(workspace)

	_, err := reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: key})
	requirements.NoError(err)

	home := new(corev1.PersistentVolumeClaim)
	requirements.NoError(kubeClient.Get(context.Background(), client.ObjectKey{Namespace: workspace.Namespace, Name: "workspace-" + workspace.Name + "-home"}, home), "home PVC starts provisioning without waiting for the Worktree")
}

func TestWorkspaceRuntimeUsesDeferredWorktreeAndLifecycleActions(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	ctx := context.Background()
	scheme := runtime.NewScheme()
	requirements.NoError(corev1.AddToScheme(scheme))
	requirements.NoError(coordinationv1.AddToScheme(scheme))
	requirements.NoError(rbacv1.AddToScheme(scheme))
	requirements.NoError(repositoriesv1alpha1.AddToScheme(scheme))
	requirements.NoError(workspacesv1alpha1.AddToScheme(scheme))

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
	workspace := &workspacesv1alpha1.Workspace{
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
		Name: workspace.Name, Namespace: workspace.Namespace,
		OwnerReferences: []metav1.OwnerReference{{UID: workspace.UID, Controller: new(true)}},
		Status:          corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(workspace, worktree, home, &corev1.Pod{}).
		WithObjects(workspace, worktree, home).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).Build()
	reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, RunnerImage: testRunnerImage}
	key := client.ObjectKeyFromObject(workspace)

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
}

func TestWorkspaceMountsExplicitWorktreeMetadataAtStableVolumeRoot(t *testing.T) {
	t.Parallel()

	const mountName = "source"

	assertions := assert.New(t)
	requirements := require.New(t)
	ctx := context.Background()
	scheme := runtime.NewScheme()
	requirements.NoError(corev1.AddToScheme(scheme))
	requirements.NoError(repositoriesv1alpha1.AddToScheme(scheme))
	requirements.NoError(workspacesv1alpha1.AddToScheme(scheme))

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
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(worktree).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).Build()
	workspace := &workspacesv1alpha1.Workspace{
		Name: "explicit-worktree", Namespace: testNamespace,
		Spec: workspacesv1alpha1.WorkspaceSpec{Mounts: []workspacesv1alpha1.WorkspaceMount{{
			Name: mountName, Path: mountName, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name},
		}}},
	}

	resolved, err := (workspacemodel.MountQuery{
		Reader:     kubeClient,
		LiveReader: kubeClient,
		Namespace:  workspace.Namespace,
	}).ResolvePodMounts(ctx, &workspace.Spec)
	requirements.NoError(err)
	requirements.Len(resolved.VolumeMounts, 2)
	assertions.Equal(corev1.VolumeMount{Name: mountName, MountPath: "/workspace/source", SubPath: "worktree/explicit"}, resolved.VolumeMounts[0])
	assertions.Equal(corev1.VolumeMount{Name: mountName, MountPath: "/mnt/rc/worktrees/explicit"}, resolved.VolumeMounts[1])
}

const (
	testHomeEnvironment        = "ubuntu-dev"
	testEnvironmentReadyReason = "EnvironmentReady"
)

func TestWorkspaceReconcilePinsRevisionRecordedOnHome(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	ctx := context.Background()

	scheme := runtime.NewScheme()
	requirements.NoError(corev1.AddToScheme(scheme), "register core API types")
	requirements.NoError(coordinationv1.AddToScheme(scheme), "register coordination API types")
	requirements.NoError(rbacv1.AddToScheme(scheme), "register RBAC API types")
	requirements.NoError(repositoriesv1alpha1.AddToScheme(scheme), "register Repository API types")
	requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")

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
	workspace := &workspacesv1alpha1.Workspace{
		Name: testWorkspaceName, Namespace: testNamespace, UID: types.UID("workspace-uid"),
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			Environments: []workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: environment.Name}},
		},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
		WithStatusSubresource(workspace, environment, &workspacesv1alpha1.WorkspaceExec{}, &corev1.PersistentVolumeClaim{}, &corev1.Pod{}).
		WithObjects(environment, workspace, revisionPVC(t, scheme, environment, environment.Status.CurrentVolumeClaimName)).
		Build()
	reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, RunnerImage: "ghcr.io/example/rc/runner:test"}
	key := types.NamespacedName{Name: workspace.Name, Namespace: workspace.Namespace}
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
}

// TestWorkspaceReconcileRefusesAHomeOfAnotherEnvironment switches the Home
// environment of a Workspace whose home was cloned from another one: the
// home holds the first environment's revision, so the Workspace must not pin
// the second one to it.
func TestWorkspaceReconcileRefusesAHomeOfAnotherEnvironment(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	ctx := context.Background()

	scheme := runtime.NewScheme()
	requirements.NoError(corev1.AddToScheme(scheme))
	requirements.NoError(coordinationv1.AddToScheme(scheme))
	requirements.NoError(rbacv1.AddToScheme(scheme))
	requirements.NoError(repositoriesv1alpha1.AddToScheme(scheme))
	requirements.NoError(workspacesv1alpha1.AddToScheme(scheme))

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
	workspace := &workspacesv1alpha1.Workspace{
		Name: testWorkspaceName, Namespace: testNamespace, UID: types.UID("workspace-uid"),
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			Environments: []workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: first.Name}},
		},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
		WithStatusSubresource(workspace, first, second, &workspacesv1alpha1.WorkspaceExec{}, &corev1.PersistentVolumeClaim{}, &corev1.Pod{}).
		WithObjects(first, second, workspace, revisionPVC(t, scheme, first, first.Status.CurrentVolumeClaimName)).
		Build()
	reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, RunnerImage: testRunnerImage}
	key := types.NamespacedName{Name: workspace.Name, Namespace: workspace.Namespace}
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
}

func TestWorkspaceReconcileClonesEnvironmentAndCreatesRuntime(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	ctx := context.Background()

	scheme := runtime.NewScheme()
	requirements.NoError(corev1.AddToScheme(scheme), "register core API types")
	requirements.NoError(coordinationv1.AddToScheme(scheme), "register coordination API types")
	requirements.NoError(rbacv1.AddToScheme(scheme), "register RBAC API types")
	requirements.NoError(repositoriesv1alpha1.AddToScheme(scheme), "register Repository API types")
	requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")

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
	workspace := &workspacesv1alpha1.Workspace{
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
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
		WithStatusSubresource(workspace, environment, worktree, &workspacesv1alpha1.WorkspaceExec{}, &corev1.PersistentVolumeClaim{}, &corev1.Pod{}).
		WithObjects(environment, prefix, worktree, workspace, revisionPVC(t, scheme, environment, environment.Status.CurrentVolumeClaimName), revisionPVC(t, scheme, prefix, testPrefixEarlier)).
		Build()
	reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, RunnerImage: "ghcr.io/example/rc/runner:test"}
	key := types.NamespacedName{Name: workspace.Name, Namespace: workspace.Namespace}

	_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
	requirements.NoError(err, "create Workspace home clone")

	home := new(corev1.PersistentVolumeClaim)
	requirements.NoError(kubeClient.Get(ctx, client.ObjectKey{Namespace: workspace.Namespace, Name: "workspace-" + workspace.Name + "-home"}, home), "get Workspace home PVC")
	requirements.NotNil(home.Spec.DataSource, "Environment Workspace clones current PVC")
	assertions.Equal(environment.Status.CurrentVolumeClaimName, home.Spec.DataSource.Name, "clone the committed revision")

	home.Status.Phase = corev1.ClaimBound
	requirements.NoError(kubeClient.Status().Update(ctx, home), "mark Workspace home bound")

	wrongRole := &rbacv1.Role{Name: workspaceobj.DefaultWorkspaceServiceAccount, Namespace: workspace.Namespace, Rules: []rbacv1.PolicyRule{{Resources: []string{"wrong"}, Verbs: []string{"get"}}}}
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
	assertions.Equal(workspaceobj.WorkspaceRuntimePolicyVersion, pod.Annotations[workspaceobj.WorkspaceRuntimePolicyAnnotation], "record the restricted runtime policy")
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
	assertions.True(metav1.IsControlledBy(pod, workspace), "Workspace owns runtime Pod")
	assertions.Contains(pod.Spec.Containers[0].VolumeMounts, corev1.VolumeMount{
		Name:      testEnvironmentVolume,
		MountPath: "/opt/rc/envs/py",
		ReadOnly:  true,
	}, "mount the Prefix environment read-only under its own directory")

	prefixClaim := new(corev1.PersistentVolumeClaim)
	requirements.NoError(kubeClient.Get(ctx, client.ObjectKey{Namespace: workspace.Namespace, Name: volumeclaim.WorkspaceEnvironmentName(workspace.Name, "py")}, prefixClaim), "clone the Prefix revision")
	assertions.Equal([]corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, prefixClaim.Spec.AccessModes, "a clone belongs to one Workspace, which mounts it read-only")
	requirements.NotNil(prefixClaim.Spec.DataSource)
	assertions.Equal(testPrefixEarlier, prefixClaim.Spec.DataSource.Name)
	assertions.Contains(pod.Spec.Containers[0].Args, "--activation-file")

	serviceAccount := new(corev1.ServiceAccount)
	requirements.NoError(kubeClient.Get(ctx, types.NamespacedName{Name: "rc-workspace", Namespace: workspace.Namespace}, serviceAccount), "get shared ServiceAccount")

	role := new(rbacv1.Role)
	requirements.NoError(kubeClient.Get(ctx, types.NamespacedName{Name: "rc-workspace", Namespace: workspace.Namespace}, role), "get shared Role")
	assertions.Contains(role.Rules, rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{"persistentvolumeclaims"}, Verbs: []string{workspaceobj.VerbGet}}, "nested rcctl can preflight storage with read-only access")
	assertions.Contains(role.Rules[1].Resources, "workspaceexecs", "nested rcctl can manage process resources")

	holders := worktreeHoldersOf(t, kubeClient, worktree)
	requirements.Len(holders, 1, "claim each writable Worktree atomically")
	assertions.Equal(workspace.UID, holders[0].UID, "Workspace UID holds the Worktree writer")
	assertions.Equal(worktrees.Write, holders[0].Mode)

	leases := new(coordinationv1.LeaseList)
	requirements.NoError(kubeClient.List(ctx, leases, client.InNamespace(workspace.Namespace)))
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
			VolumeClaimName: volumeclaim.WorkspaceEnvironmentName(workspace.Name, "py"),
			Materialization: workspacesv1alpha1.EnvironmentMaterializationClone,
		},
	}, persisted.Status.Environments, "pin the cloned Home and Prefix revisions")
	assertions.Equal(environment.Status.CurrentImage, persisted.Status.RuntimeImage, "snapshot exact image string")
	assertions.Equal(home.Name, persisted.Status.HomeVolumeClaimName, "publish home PVC")
	ready := meta.FindStatusCondition(persisted.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
	requirements.NotNil(ready, "publish Ready condition")
	assertions.Equal(metav1.ConditionFalse, ready.Status, "pending Pod is not ready")
	activeProcess := &workspacesv1alpha1.WorkspaceExec{
		Name: "active", Namespace: workspace.Namespace,
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: workspace.Name},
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
		Name: "lost-writer-helper", Namespace: workspace.Namespace,
		Labels: map[string]string{workspaceobj.WorkspaceManagedByLabel: workspace.Name, workspaceobj.HotMountHelperLabel: workspaceobj.HotMountLabelValue}, Spec: corev1.PodSpec{Volumes: []corev1.Volume{{Name: "lost-source", PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: worktree.Status.VolumeClaimName}}}}}
	requirements.NoError(controllerutil.SetControllerReference(workspace, helper, scheme))
	requirements.NoError(kubeClient.Create(ctx, helper))

	for range 3 {
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		requirements.NoError(err, "reconcile lost Worktree writer")
	}

	assertions.True(apierrors.IsNotFound(kubeClient.Get(ctx, client.ObjectKeyFromObject(helper), new(corev1.Pod))), "stop writing a Worktree whose writer was lost")
}

func TestWorkspaceSuspendsAfterIdleTimeout(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	scheme := runtime.NewScheme()
	requirements.NoError(corev1.AddToScheme(scheme), "register core API types")
	requirements.NoError(coordinationv1.AddToScheme(scheme), "register coordination API types")
	requirements.NoError(rbacv1.AddToScheme(scheme), "register RBAC API types")
	requirements.NoError(repositoriesv1alpha1.AddToScheme(scheme), "register Repository API types")
	requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")

	now := metav1.NewTime(time.Now().Add(-time.Second))
	workspace := &workspacesv1alpha1.Workspace{
		Name: "idle", Namespace: testNamespace, UID: types.UID("workspace-uid"),
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning, Image: testRuntimeImage,
			Storage:     &workspacesv1alpha1.PersistentStorageSpec{StorageClassName: testStorageClass, Size: resource.MustParse("20Gi")},
			IdleTimeout: &metav1.Duration{Duration: time.Nanosecond},
		},
		Status: workspacesv1alpha1.WorkspaceStatus{RuntimeImage: testRuntimeImage, Conditions: []metav1.Condition{{
			Type: workspacesv1alpha1.WorkspaceConditionReady, Status: metav1.ConditionTrue, Reason: testWorkspaceReadyReason, LastTransitionTime: now,
		}}},
	}
	home := &corev1.PersistentVolumeClaim{Name: workspace.Name, Namespace: workspace.Namespace, OwnerReferences: []metav1.OwnerReference{{UID: workspace.UID, Controller: new(true)}}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}}
	process := &workspacesv1alpha1.WorkspaceExec{
		Name: "codex-finished", Namespace: workspace.Namespace,
		Spec:   workspacesv1alpha1.WorkspaceExecSpec{TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: workspace.Name}, Command: []string{testTrueValue}},
		Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseSucceeded, CompletedAt: &now},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace, process, home).WithObjects(workspace, home, process).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).Build()
	// Lifecycle decisions run independently; the runtime reconciler applies
	// the resulting desired state and confirms the compute has stopped.
	_, retentionErr := (&WorkspaceRetentionReconciler{Client: kubeClient, APIReader: kubeClient}).Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
	requirements.NoError(retentionErr)

	reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme}
	_, err := reconciler.Reconcile(context.Background(), reconcile.Request{Name: workspace.Name, Namespace: workspace.Namespace})
	requirements.NoError(err, "reconcile idle Workspace")

	persisted := new(workspacesv1alpha1.Workspace)
	requirements.NoError(kubeClient.Get(context.Background(), client.ObjectKeyFromObject(workspace), persisted), "get idle Workspace")
	requirements.Equal(workspacesv1alpha1.WorkspaceDesiredStateSuspended, persisted.Spec.DesiredState, "release runtime compute after the idle timeout")
	requirements.NotNil(persisted.Status.SuspendedAt, "persist confirmed suspension separately from Ready=False")
}

func TestWorkspaceNeverMutatesUnownedRuntimePod(t *testing.T) {
	t.Parallel()

	for _, desiredState := range []workspacesv1alpha1.WorkspaceDesiredState{
		workspacesv1alpha1.WorkspaceDesiredStateRunning,
		workspacesv1alpha1.WorkspaceDesiredStateSuspended,
	} {
		t.Run(string(desiredState), func(t *testing.T) {
			t.Parallel()
			requirements := require.New(t)
			ctx := context.Background()
			scheme := runtime.NewScheme()
			requirements.NoError(corev1.AddToScheme(scheme), "register core API types")
			requirements.NoError(coordinationv1.AddToScheme(scheme), "register coordination API types")
			requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")

			automount := false
			workspace := &workspacesv1alpha1.Workspace{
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
				Name: workspace.Name, Namespace: workspace.Namespace,
				OwnerReferences: []metav1.OwnerReference{{UID: workspace.UID, Controller: new(true)}},
				Status:          corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
			}
			foreignPod := &corev1.Pod{
				Name: workspace.Name, Namespace: workspace.Namespace, UID: types.UID("foreign-pod-uid")}
			kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
				WithStatusSubresource(workspace, home, foreignPod, &workspacesv1alpha1.WorkspaceExec{}).
				WithObjects(workspace, home, foreignPod).
				Build()
			reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme}
			key := client.ObjectKeyFromObject(workspace)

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
}

func TestWorkspaceDeletionLeavesUnownedSameNamePod(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	ctx := context.Background()
	scheme := runtime.NewScheme()
	requirements.NoError(corev1.AddToScheme(scheme), "register core API types")
	requirements.NoError(coordinationv1.AddToScheme(scheme), "register coordination API types")
	requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")

	workspace := &workspacesv1alpha1.Workspace{
		Name: "delete-pod-conflict", Namespace: testNamespace, UID: types.UID("workspace-uid"),
		Finalizers: []string{workspaceFinalizer}}
	foreignPod := &corev1.Pod{
		Name: workspace.Name, Namespace: workspace.Namespace, UID: types.UID("foreign-pod-uid")}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
		WithStatusSubresource(workspace, foreignPod, &workspacesv1alpha1.WorkspaceExec{}).
		WithObjects(workspace, foreignPod).
		Build()
	reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme}
	key := client.ObjectKeyFromObject(workspace)

	requirements.NoError(kubeClient.Delete(ctx, workspace), "request Workspace deletion")
	_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
	requirements.NoError(err, "finalize Workspace without mutating unowned Pod")
	requirements.NoError(kubeClient.Get(ctx, key, new(corev1.Pod)), "retain unowned same-name Pod")
	err = kubeClient.Get(ctx, key, new(workspacesv1alpha1.Workspace))
	requirements.Error(err, "delete Workspace after cleaning only its owned resources")
}

// ROOT CAUSE: hasProcesses excluded never-used Workspaces from idle suspension.
func TestWorkspaceSuspendsWithoutExecutions(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	scheme := runtime.NewScheme()
	requirements.NoError(corev1.AddToScheme(scheme), "register core API types")
	requirements.NoError(coordinationv1.AddToScheme(scheme), "register coordination API types")
	requirements.NoError(rbacv1.AddToScheme(scheme), "register RBAC API types")
	requirements.NoError(repositoriesv1alpha1.AddToScheme(scheme), "register Repository API types")
	requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")

	now := metav1.NewTime(time.Now().Add(-time.Second))
	workspace := &workspacesv1alpha1.Workspace{
		Name: "idle", Namespace: testNamespace, UID: types.UID("workspace-uid"),
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning, Image: testRuntimeImage,
			Storage:     &workspacesv1alpha1.PersistentStorageSpec{StorageClassName: testStorageClass, Size: resource.MustParse("20Gi")},
			IdleTimeout: &metav1.Duration{Duration: time.Nanosecond},
		},
		Status: workspacesv1alpha1.WorkspaceStatus{RuntimeImage: testRuntimeImage, Conditions: []metav1.Condition{{
			Type: workspacesv1alpha1.WorkspaceConditionReady, Status: metav1.ConditionTrue, Reason: testWorkspaceReadyReason, LastTransitionTime: now,
		}}},
	}
	home := &corev1.PersistentVolumeClaim{Name: workspace.Name, Namespace: workspace.Namespace, OwnerReferences: []metav1.OwnerReference{{UID: workspace.UID, Controller: new(true)}}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace, home).WithObjects(workspace, home).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).Build()
	// Lifecycle decisions run independently; the runtime reconciler applies
	// the resulting desired state and confirms the compute has stopped.
	_, retentionErr := (&WorkspaceRetentionReconciler{Client: kubeClient, APIReader: kubeClient}).Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
	requirements.NoError(retentionErr)

	reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme}
	_, err := reconciler.Reconcile(context.Background(), reconcile.Request{Name: workspace.Name, Namespace: workspace.Namespace})
	requirements.NoError(err, "reconcile idle Workspace")

	persisted := new(workspacesv1alpha1.Workspace)
	requirements.NoError(kubeClient.Get(context.Background(), client.ObjectKeyFromObject(workspace), persisted), "get idle Workspace")
	requirements.Equal(workspacesv1alpha1.WorkspaceDesiredStateSuspended, persisted.Spec.DesiredState, "release runtime compute after the idle timeout")
	requirements.NotNil(persisted.Status.SuspendedAt, "persist confirmed suspension separately from Ready=False")
}

func worktreeHoldersOf(t *testing.T, reader client.Reader, worktree *repositoriesv1alpha1.Worktree) []holdset.Holder {
	t.Helper()

	current := new(repositoriesv1alpha1.Worktree)
	require.NoError(t, reader.Get(context.Background(), client.ObjectKeyFromObject(worktree), current))
	state, err := worktrees.Decode(current)
	require.NoError(t, err)

	return state.Holders
}

func revisionPVC(t *testing.T, scheme *runtime.Scheme, env *workspacesv1alpha1.WorkspaceEnvironment, name string) *corev1.PersistentVolumeClaim {
	t.Helper()

	if env.UID == "" {
		env.UID = types.UID(env.Name + "-uid")
	}

	claim := environmentVolumeClaim(env, name, "")
	require.NoError(t, controllerutil.SetControllerReference(env, claim, scheme))

	return claim
}

// ROOT CAUSE:
//
// Dependency rejection published Current before comparing the runtime Pod
// with the manager configuration. Preserve the last observation and its
// generation until a comparison can establish a new result.
func TestWorkspaceDependencyStatus(t *testing.T) {
	t.Parallel()

	missing := []workspacesv1alpha1.LocalReference{{Name: testMissingName}}
	t.Run("suspension waits for a missing ConfigMap before deleting the runtime", func(t *testing.T) {
		t.Parallel()
		f := newRuntimeRecoveryFixture(t)
		ws := f.workspace
		require.NotEmpty(t, ws.Status.HomeVolumeClaimName)
		ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
		ws.Spec.ConfigMapRefs = missing
		require.NoError(t, f.client.Update(f.ctx, ws))

		for range 2 {
			result := f.reconcile(t)
			require.Positive(t, result.RequeueAfter)

			ready := meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
			require.NotNil(t, ready)
			require.Equal(t, "ConfigMapNotFound", ready.Reason)

			current := new(corev1.Pod)
			require.NoError(t, f.client.Get(f.ctx, client.ObjectKeyFromObject(f.pod), current))
			require.Equal(t, f.pod.UID, current.UID)
		}

		ws.Spec.ConfigMapRefs = nil
		require.NoError(t, f.client.Update(f.ctx, ws))
		f.reconcile(t)
		require.True(t, apierrors.IsNotFound(f.client.Get(f.ctx, client.ObjectKeyFromObject(f.pod), new(corev1.Pod))))
	})

	for _, tc := range []struct {
		name        string
		configMaps  []workspacesv1alpha1.LocalReference
		credentials []workspacesv1alpha1.LocalReference
		secrets     []workspacesv1alpha1.LocalReference
		reason      string
	}{
		{name: "missing ConfigMap", configMaps: missing, reason: "ConfigMapNotFound"},
		{name: "missing Credential", credentials: missing, reason: "CredentialNotFound"},
		{name: "missing Secret", secrets: missing, reason: "SecretNotFound"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newRuntimeRecoveryFixture(t)
			require.NoError(t, configsv1alpha1.AddToScheme(f.reconciler.Scheme))
			ws := f.workspace
			ws.Generation = 1
			ws.Spec.DataPlane = &workspacesv1alpha1.WorkspaceDataPlaneSpec{Enabled: true}
			store, err := managerconfig.NewStore(managerconfig.ManagerConfig{
				Runtime:   managerconfig.RuntimeConfig{RunnerImage: testRunnerImage},
				DataPlane: managerconfig.DataPlaneConfig{GatewaySPIFFEID: "spiffe://example.org/gateway"},
			}, nil, "1")
			require.NoError(t, err)

			f.reconciler.Config = store
			require.NoError(t, f.client.Update(f.ctx, ws))
			require.NoError(t, f.client.Delete(f.ctx, f.pod))
			f.reconcile(t)
			pod := f.setPodReady(t, "running-uid")
			pod.Annotations["workspaces.rc.ayaka.io/runtime-config-hash"] = "previous"
			require.NoError(t, f.client.Update(f.ctx, pod))
			f.reconcile(t)
			require.NotNil(t, ws.Status.DataPlane)
			secret := client.ObjectKey{Namespace: ws.Namespace, Name: ws.Status.DataPlane.AccessTokenSecretName}
			previous := meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionOutdated)
			require.NotNil(t, previous)
			require.Equal(t, "ManagerConfigChanged", previous.Reason)
			previous = previous.DeepCopy()
			ws.Generation++
			ws.Spec.ConfigMapRefs = tc.configMaps
			ws.Spec.CredentialRefs = tc.credentials
			ws.Spec.SecretRefs = tc.secrets
			require.NoError(t, f.client.Update(f.ctx, ws))

			for range 2 {
				result := f.reconcile(t)
				require.Positive(t, result.RequeueAfter)

				ready := meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
				require.NotNil(t, ready)
				require.Equal(t, tc.reason, ready.Reason)
				require.Equal(t, pod.Name, ws.Status.RuntimePodName)
				require.Equal(t, ws.Generation, ready.ObservedGeneration)
				require.Nil(t, ws.Status.DataPlane)
				require.NoError(t, f.client.Get(f.ctx, secret, new(corev1.Secret)))
				current := new(corev1.Pod)
				require.NoError(t, f.client.Get(f.ctx, client.ObjectKeyFromObject(pod), current))
				require.Equal(t, pod.UID, current.UID)
				require.Equal(t, previous, meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionOutdated))
			}

			// Removing the invalid reference restores the original topology.
			ws.Spec.ConfigMapRefs = nil
			ws.Spec.SecretRefs = nil
			ws.Spec.CredentialRefs = nil
			ws.Generation++
			require.NoError(t, f.client.Update(f.ctx, ws))
			f.reconcile(t)

			recovered := meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionOutdated)
			require.NotNil(t, recovered)
			require.Equal(t, ws.Generation, recovered.ObservedGeneration)
			require.Equal(t, previous.Reason, recovered.Reason)
			require.NotNil(t, ws.Status.DataPlane)
			require.Equal(t, secret.Name, ws.Status.DataPlane.AccessTokenSecretName)
		})
	}
}

// ROOT CAUSE:
//
// Status publication fetched the latest resource version by name and wrote a
// plan computed for a different UID or an older set of revision pins. Refuse
// stale writes before they can replace another reconciliation's decisions.
func TestWorkspaceStatusSnapshot(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		staleUID bool
		wantErr  string
	}{
		{name: "rejects a replacement Workspace", staleUID: true, wantErr: "changed identity"},
		{name: "preserves a concurrently recorded Prefix revision", wantErr: "changed Environment pins"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			prefix := testPrefixEnvironment(testEnvironmentNode, workspacesv1alpha1.EnvironmentRevision{Revision: 2, Image: testCapturedImage})
			ws := environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: prefix.Name})
			ws.Finalizers = []string{workspaceFinalizer}
			ws.Status.Environments = []workspacesv1alpha1.PinnedEnvironment{{Name: prefix.Name, Revision: 1}}
			f := newEnvironmentsFixture(t, ws, prefix)
			base, ok := f.client.(client.WithWatch)
			require.True(t, ok)

			f.reconciler.Client = interceptor.NewClient(base, interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					err := c.Get(ctx, key, obj, opts...)
					cached, ok := obj.(*workspacesv1alpha1.Workspace)
					if err != nil || !ok {
						return err
					}

					if tc.staleUID {
						cached.UID = "previous"
					} else {
						cached.Status.Environments = nil
					}

					return nil
				},
			})

			_, err := f.reconciler.Reconcile(t.Context(), reconcile.Request{NamespacedName: f.key})
			require.ErrorContains(t, err, tc.wantErr)
			assert.Equal(t, ws.Status, f.workspace().Status)
		})
	}
}

// ROOT CAUSE:
//
// A Prefix rejection discarded a completed Home comparison. Publish the
// higher-priority drift without committing any partial resolution results.
func TestWorkspaceEnvironmentDrift(t *testing.T) {
	t.Parallel()

	home := testHomeEnvironmentWith(workspacesv1alpha1.EnvironmentRevision{Revision: 2, Image: testCapturedImage})
	prefix := testPrefixEnvironment(testEnvironmentNode, workspacesv1alpha1.EnvironmentRevision{Revision: 2, Image: testCapturedImage})
	ws := environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: home.Name}, workspacesv1alpha1.WorkspaceEnvironmentReference{Name: prefix.Name})
	ws.Generation = 4
	ws.Status.RuntimeImage = testLinuxImage
	ws.Status.Environments = []workspacesv1alpha1.PinnedEnvironment{
		{Name: home.Name, Revision: 1},
		{Name: prefix.Name, Revision: 1},
	}
	ws.Status.DataPlane = &workspacesv1alpha1.WorkspaceDataPlaneStatus{AccessTokenSecretName: "published-token"}
	f := newEnvironmentsFixture(t, ws, home, prefix)
	f.reconcile()
	require.Equal(t, "EnvironmentRevisionMissing", f.ready().Reason)
	current := f.workspace()
	assert.Equal(t, ws.Status.Environments, current.Status.Environments)
	assert.Equal(t, ws.Status.DataPlane, current.Status.DataPlane)
	drift := meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionOutdated)
	require.NotNil(t, drift)
	assert.Equal(t, "EnvironmentAdvanced", drift.Reason)
	assert.Equal(t, ws.Generation, drift.ObservedGeneration)
}
