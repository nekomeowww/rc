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
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric/noop"
	batchv1 "k8s.io/api/batch/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/client-go/tools/events"
	clocktesting "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/common/lifecycle"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	environmentctrl "github.com/nekomeowww/rc/internal/controllers/workspaces/environment"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/metrics"
	"github.com/nekomeowww/rc/internal/models/carrierpods"
	"github.com/nekomeowww/rc/internal/models/homepvcs"
	"github.com/nekomeowww/rc/internal/models/runtimepods"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/cliargs"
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
		assertions.Equal(worktreeobj.ContainerName(worktree.Namespace, worktree.Name, worktree.UID), pod.Spec.InitContainers[0].Name)
		assertions.Equal(testRunnerImage, pod.Spec.InitContainers[0].Image, "use the controller runner for internal Git initialization")
		bootstrapActions := decodeLifecycleActions(t, pod.Spec.InitContainers[0].Command)
		requirements.Len(bootstrapActions, 1)
		assertions.Equal("/workspace/repository", bootstrapActions[0].WorkingDirectory)
		assertions.Contains(bootstrapActions[0].Command, worktree.Spec.Branch)
		initializeCommand := decodeLifecycleActions(t, pod.Spec.InitContainers[1].Command)
		assertions.Equal(testRuntimeImage, pod.Spec.InitContainers[1].Image, "use the Workspace image for user lifecycle actions")
		assertions.Equal([]string{lifecycleToolTestName, "prepare"}, initializeCommand[0].Command)
		initializeScript := decodeLifecycleActions(t, pod.Spec.InitContainers[2].Command)
		assertions.Equal("printf initialized", initializeScript[0].Script)
		requirements.NotNil(pod.Spec.Containers[0].Lifecycle)
		requirements.NotNil(pod.Spec.Containers[0].Lifecycle.PreStop)
		beforeStop := decodeLifecycleActions(t, pod.Spec.Containers[0].Lifecycle.PreStop.Exec.Command)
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
		assertions.Equal([]string{podspec.RCKubeExecutable, podmanifest.RunSubcommand}, pod.Spec.Containers[0].Command, "run the injected supervisor")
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
		_, hasActivationFile := cliargs.Lookup(pod.Spec.Containers[0].Args, processwire.ActivationFileFlag)
		assertions.True(hasActivationFile)

		serviceAccount := new(corev1.ServiceAccount)
		requirements.NoError(kubeClient.Get(ctx, types.NamespacedName{Name: "rc-workspace", Namespace: ws.Namespace}, serviceAccount), "get shared ServiceAccount")

		role := new(rbacv1.Role)
		requirements.NoError(kubeClient.Get(ctx, types.NamespacedName{Name: "rc-workspace", Namespace: ws.Namespace}, role), "get shared Role")
		assertions.Contains(role.Rules, rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{"persistentvolumeclaims"}, Verbs: []string{"get"}}, "nested rcctl can preflight storage with read-only access")
		assertions.Contains(role.Rules[1].Resources, "workspaceexecs", "nested rcctl can manage process resources")

		holders := worktreeHoldersOf(t, kubeClient, worktree)
		requirements.Len(holders, 1, "claim each writable Worktree atomically")
		assertions.Equal(ws.UID, holders[0].UID, "Workspace UID holds the Worktree writer")
		assertions.Equal(worktreeobj.Write, holders[0].Mode)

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

		foreign := holdset.Holder{Kind: worktreeobj.KindWorkspace, Name: "another", UID: "another-workspace-uid", Mode: worktreeobj.Write}

		requirements.NoError(kubeClient.Get(ctx, client.ObjectKeyFromObject(worktree), worktree))
		requirements.NoError(holdset.Encode(worktree, worktreeobj.HoldersAnnotation, holdset.State{Holders: []holdset.Holder{foreign}}))
		requirements.NoError(kubeClient.Update(ctx, worktree), "simulate Worktree writer loss")
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		requirements.NoError(err, "reconcile Worktree writer conflict")
		requirements.NoError(kubeClient.Get(ctx, key, pod), "a writer conflict on a Worktree not yet mounted keeps the runtime")
		requirements.NoError(kubeClient.Get(ctx, key, persisted))
		ready = meta.FindStatusCondition(persisted.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		requirements.NotNil(ready)
		assertions.Equal(workspaceobj.ReasonWorktreeInUse, ready.Reason, "surface the conflict as a condition")
		assertions.Contains(ready.Message, "Workspace/another")
		// Once a carrier holds the Worktree for a hot mount, losing its writer
		// stops the runtime at once and removes the carrier after it.
		requirements.NoError(kubeClient.Get(ctx, client.ObjectKeyFromObject(worktree), worktree))
		helper := carrierpods.New(ws, pod, carrierpods.Inputs{
			Name:   workspaceobj.HotMountCarrierName(ws.Name, []string{worktree.Status.VolumeClaimName}),
			Claims: []string{worktree.Status.VolumeClaimName},
			Image:  testRunnerImage,
		})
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
	state, err := worktreeobj.Decode(current)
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

	t.Run("reports a rejected hot-mount carrier Pod", func(t *testing.T) {
		t.Parallel()
		fixture := newAdmissionFixture(t, true)
		runtimePod := &corev1.Pod{
			Name: fixture.workspace.Name, Namespace: fixture.workspace.Namespace, UID: types.UID("runtime-uid"),
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(fixture.workspace, workspacesv1alpha1.GroupVersion.WithKind("Workspace"))},
			Spec:            corev1.PodSpec{NodeName: "admission-node"},
			Status: corev1.PodStatus{
				Phase:      corev1.PodRunning,
				Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			},
		}
		fixture.reject = rejectKind[*corev1.Pod](testPods, errors.New(`violates PodSecurity "baseline:latest": privileged`))

		const mountName = "rejected"

		mount := workspaceobj.HotWorktreeMount{Name: mountName, Worktree: mountName, Path: mountName, ClaimName: mountName}

		err := fixture.reconciler.hotMounter.Sync(fixture.ctx, newTestChildAccess(t, fixture.reconciler, fixture.workspace), fixture.reconciler.kube().Client(), workspace.HotMountTarget{
			Workspace:    fixture.workspace,
			RuntimePod:   runtimePod,
			Planned:      []workspaceobj.HotWorktreeMount{mount},
			CarrierImage: testRunnerImage,
		})

		rej, ok := asRejection(err)
		require.True(t, ok)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, rej.Reason)
		assert.Contains(t, rej.Message, "Hot-mount carrier Pod "+workspaceobj.HotMountCarrierName(fixture.workspace.Name, []string{mountName})+" was rejected by the API server")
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
			Name:       archiveobj.HoldPodName(fixture.workspace),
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

func TestWorkspaceCallBudget(t *testing.T) {
	t.Parallel()

	t.Run("steady-state running workspace emits zero writes, zero live reads, and zero requeue", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		fixture.setPodReady(t, "steady-runtime")
		fixture.reconcile(t)

		cachedCounter := k8stest.NewCallCounter()
		liveCounter := k8stest.NewCallCounter()
		fixture.reconciler = withClients(fixture.reconciler, cachedCounter.Wrap(fixture.client), liveCounter.Wrap(fixture.client))

		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(fixture.workspace)}
		res, err := fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)

		snap := cachedCounter.Snapshot()
		assert.Zero(t, snap.ObjectWrites(), "steady-state running pass must not write objects")
		assert.Zero(t, snap.StatusWrites(), "steady-state running pass must skip no-op status writes")
		assert.Zero(t, liveCounter.Snapshot().Reads(), "a steady-state pass reads only the cache")
	})

	// ROOT CAUSE:
	//
	// A start wrote status once more than it changed state. The pass that
	// created the runtime Pod kept the ResourcesResizing message "Workspace has
	// no runtime Pod", so the next pass, which saw the Pod in the cache, wrote
	// only the message "resources match the spec". And when the kubelet
	// reported the runtime container with empty resources, status took
	// allocatedResources {} in a write of its own.
	//
	// The creating pass now reports the fresh Pod's resources as matching the
	// spec, and empty allocated resources are not published.
	t.Run("starts a Workspace with one status write per state change", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)

		// As after a first pass that waited for the Home PVC: no Pod yet.
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.pod))
		meta.SetStatusCondition(&fixture.workspace.Status.Conditions, metav1.Condition{
			Type:               workspacesv1alpha1.WorkspaceConditionResourcesResizing,
			Status:             metav1.ConditionFalse,
			Reason:             reasonNotResizing,
			Message:            "Workspace has no runtime Pod",
			ObservedGeneration: fixture.workspace.Generation,
		})
		require.NoError(t, fixture.client.Status().Update(fixture.ctx, fixture.workspace))

		// This pass creates the runtime Pod.
		fixture.restart()
		fixture.reconcile(t)

		counter := k8stest.NewCallCounter()
		wrapped := counter.Wrap(fixture.client)
		fixture.reconciler = withClients(fixture.reconciler, wrapped, wrapped)

		// The cache now shows the Pending Pod.
		fixture.reconcile(t)
		assert.Zero(t, counter.Snapshot().StatusWrites(), "a Pending Pod in the cache changes no state")

		pod := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), pod))
		pod.Status = corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:      workspaceobj.RuntimeContainerName,
				Resources: &corev1.ResourceRequirements{},
			}},
		}
		require.NoError(t, fixture.client.Status().Update(fixture.ctx, pod))

		fixture.reconcile(t)
		assert.Zero(t, counter.Snapshot().StatusWrites(), "a container without resources changes no state")
		assert.Nil(t, fixture.workspace.Status.AllocatedResources)
	})

	t.Run("steady-state suspended workspace emits zero writes and zero requeue", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		fixture.workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))

		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(fixture.workspace)}
		// First pass deletes the Pod; second pass converges to Suspended.
		_, err := fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)
		_, err = fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)

		counter := k8stest.NewCallCounter()
		wrapped := counter.Wrap(fixture.client)
		fixture.reconciler = withClients(fixture.reconciler, wrapped, wrapped)

		res, err := fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)

		snap := counter.Snapshot()
		assert.Zero(t, snap.ObjectWrites(), "steady-state suspended pass must not write objects")
		assert.Zero(t, snap.StatusWrites(), "steady-state suspended pass must skip no-op status writes")
	})

	t.Run("domain rejection via BlockedError flushes status once via Patch without Status Update", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		fixture.workspace.Spec.OS = "plan9"
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))

		counter := k8stest.NewCallCounter()
		wrapped := counter.Wrap(fixture.client)
		fixture.reconciler = withClients(fixture.reconciler, wrapped, wrapped)

		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(fixture.workspace)}
		res, err := fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)

		snap := counter.Snapshot()
		assert.Equal(t, int64(1), snap.StatusPatches, "domain rejection must flush status once via Scope.Flush Patch")
		assert.Zero(t, snap.StatusUpdates, "WorkspaceReconciler must not issue out-of-band Status().Update")
		assert.Zero(t, snap.ObjectWrites())

		got := new(workspacesv1alpha1.Workspace)
		require.NoError(t, fixture.client.Get(fixture.ctx, req.NamespacedName, got))
		ready := meta.FindStatusCondition(got.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, "UnsupportedOS", ready.Reason)
	})

	// ROOT CAUSE:
	//
	// failArchiveJob previously deleted the failed push Job before writing
	// ArchiveFailed and LastError to Workspace status. A status conflict or crash
	// between Delete(Job) and status write lost LastError and skipped the 30s
	// retry backoff on the next pass.
	//
	// The archiver now records ArchiveFailed and LastError in the status of one
	// pass and deletes the failed push Job only in a later pass that sees them
	// recorded.
	t.Run("records LastError before deleting a failed push Job", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := newArchiveTestScheme(t)
		ws := &workspacesv1alpha1.Workspace{
			Name:      "archive-fail-order",
			Namespace: testNamespace,
			UID:       "archive-fail-order-uid",
			Status: workspacesv1alpha1.WorkspaceStatus{
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
				},
			},
		}
		job := &batchv1.Job{
			Name:      archiveobj.PushJobName(ws),
			Namespace: testNamespace,
			UID:       "archive-fail-job-uid",
			OwnerReferences: []metav1.OwnerReference{
				*metav1.NewControllerRef(ws, workspacesv1alpha1.GroupVersion.WithKind(testArchiveKind)),
			},
		}

		base := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, job).
			WithObjects(ws, job).
			Build()

		var (
			domain                         *workspace.Workspace
			sawRecordedFailureBeforeDelete bool
		)

		intercepted := interceptor.NewClient(base, interceptor.Funcs{
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				if deletedJob, ok := obj.(*batchv1.Job); ok && deletedJob.Name == job.Name {
					require.NotNil(t, domain.Recorded.StorageArchive)
					assert.NotEmpty(t, domain.Recorded.StorageArchive.LastError)

					sawRecordedFailureBeforeDelete = true
				}

				return c.Delete(ctx, obj, opts...)
			},
		})

		ws.Spec.Storage = &workspacesv1alpha1.PersistentStorageSpec{
			Size: resource.MustParse("1Gi"),
			Archive: &workspacesv1alpha1.StorageArchiveSpec{
				Enabled: true,
			},
		}
		job.Status.Conditions = []batchv1.JobCondition{
			{
				Type:   batchv1.JobFailed,
				Status: corev1.ConditionTrue,
			},
		}

		require.NoError(t, base.Update(ctx, ws))
		require.NoError(t, base.Status().Update(ctx, job))

		archiveCfg := archiveobj.Config{
			DefaultBucket:      testArchiveBucket,
			RepoPasswordSecret: testArchiveHMACSecret,
		}
		reconciler := &WorkspaceReconciler{
			Client:         intercepted,
			APIReader:      intercepted,
			Scheme:         scheme,
			Config:         newTestManagerConfigStore(t, withTestStorageArchive(archiveCfg)),
			StorageArchive: archiveCfg,
		}

		resolved := &workspaceobj.ResolvedWorkspace{
			Runtime:       testRCPlatform(t),
			ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, ctx, ws),
		}
		domain = newTestDomainWorkspace(ws, resolved)

		err := reconciler.archiver().SyncSuspended(ctx, reconciler.kube().Client(), reconciler.kube().LiveReader(), domain)
		blocker, ok := conditions.AsBlockedError(err)
		require.True(t, ok, "got %v", err)
		assert.Equal(t, "ArchiveFailed", blocker.Reason)
		require.NoError(t, base.Get(ctx, client.ObjectKeyFromObject(job), new(batchv1.Job)), "the failed Job must stay until LastError is recorded")

		recordTestArchiveStatus(domain)
		err = reconciler.archiver().SyncSuspended(ctx, reconciler.kube().Client(), reconciler.kube().LiveReader(), domain)
		blocker, ok = conditions.AsBlockedError(err)
		require.True(t, ok, "got %v", err)
		assert.Equal(t, 30*time.Second, blocker.RetryAfter)
		assert.True(t, sawRecordedFailureBeforeDelete, "ArchiveFailed status must be recorded before Delete(Job)")
	})

	t.Run("home provisioning writes status once and waits on watch without polling", func(t *testing.T) {
		t.Parallel()

		scheme := newArchiveTestScheme(t)
		ws := &workspacesv1alpha1.Workspace{
			Name:       "home-budget-ws",
			Namespace:  testNamespace,
			UID:        "home-budget-ws-uid",
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image: testRuntimeImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("1Gi"),
				},
			},
		}
		base := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, &corev1.PersistentVolumeClaim{}).
			WithObjects(ws).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			Build()

		counter := k8stest.NewCallCounter()
		wrapped := counter.Wrap(base)
		reconciler := &WorkspaceReconciler{
			Client:    wrapped,
			APIReader: wrapped,
			Scheme:    scheme,
			Config:    newTestManagerConfigStore(t),
		}

		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)}
		res, err := reconciler.Reconcile(t.Context(), req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter, "provisioning Home PVC must wait on Owned PVC watch without polling")

		first := counter.Snapshot()
		assert.Equal(t, int64(1), first.Creates, "must create only the Home PVC")
		assert.Equal(t, int64(1), first.StatusPatches, "must checkpoint Provisioning status once")
		assert.Zero(t, first.StatusUpdates, "must not issue out-of-band Status().Update")

		counter.Reset()

		res, err = reconciler.Reconcile(t.Context(), req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter, "pending Home PVC must continue waiting on watch")

		second := counter.Snapshot()
		assert.Zero(t, second.ObjectWrites(), "re-checking Pending Home PVC must not write objects")
		assert.Zero(t, second.StatusWrites(), "re-checking Pending Home PVC must skip no-op status write")
	})

	t.Run("steady-state running workspace with RBAC, DataPlane, and DRA emits zero writes and zero requeue", func(t *testing.T) {
		t.Parallel()

		scheme := newArchiveTestScheme(t)
		require.NoError(t, rbacv1.AddToScheme(scheme))
		require.NoError(t, resourcev1.AddToScheme(scheme))

		ws := &workspacesv1alpha1.Workspace{
			Name:       "full-budget-ws",
			Namespace:  testNamespace,
			UID:        "full-budget-ws-uid",
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image: testRuntimeImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("1Gi"),
				},
				AutomountServiceAccountToken: new(true),
				DataPlane: &workspacesv1alpha1.WorkspaceDataPlaneSpec{
					Enabled: true,
				},
				GPU: &workspacesv1alpha1.WorkspaceGPU{
					Count: 1,
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "workspace-full-budget-ws-home",
			},
		}
		home := &corev1.PersistentVolumeClaim{
			Name:      "workspace-full-budget-ws-home",
			Namespace: testNamespace,
			UID:       "home-pvc-uid",
			OwnerReferences: []metav1.OwnerReference{
				*metav1.NewControllerRef(ws, workspacesv1alpha1.GroupVersion.WithKind("Workspace")),
			},
			Status: corev1.PersistentVolumeClaimStatus{
				Phase: corev1.ClaimBound,
			},
		}

		base := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, home, &corev1.Pod{}).
			WithObjects(ws, home).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			Build()

		cfgStore := newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
			cfg.DataPlane.GatewaySPIFFEID = "spiffe://cluster.example.com/ns/rc-system/sa/gateway"
			cfg.GPU.Mode = managerconfig.GPUModeDRA
			cfg.GPU.DRA = &managerconfig.GPUDRAConfig{
				DeviceClassName: "gpu.example.com",
			}
		})
		reconciler := &WorkspaceReconciler{
			Client:    base,
			APIReader: base,
			Scheme:    scheme,
			Config:    cfgStore,
		}

		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)}

		// Pass 1 creates RBAC, DataPlane Secret, DRA ResourceClaimTemplate, and runtime Pod in a single pass with zero requeue cascade.
		res, err := reconciler.Reconcile(t.Context(), req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter, "single-pass startup must wait on Owned Pod watch without polling")

		pod := new(corev1.Pod)
		require.NoError(t, base.Get(t.Context(), req.NamespacedName, pod))
		pod.Status.Phase = corev1.PodRunning
		pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		require.NoError(t, base.Status().Update(t.Context(), pod))

		// Pass 2 converges Ready=True with zero requeue.
		res, err = reconciler.Reconcile(t.Context(), req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter, "converging Ready=True must not requeue")

		// Pass 3 (steady-state) must emit zero object writes, zero status writes, one live Workspace read, and zero requeue.
		cachedCounter := k8stest.NewCallCounter()
		liveCounter := k8stest.NewCallCounter()
		reconciler = withClients(reconciler, cachedCounter.Wrap(base), liveCounter.Wrap(base))

		res, err = reconciler.Reconcile(t.Context(), req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)

		snap := cachedCounter.Snapshot()
		assert.Zero(t, snap.ObjectWrites(), "steady-state pass with RBAC, DataPlane, and DRA must not write objects")
		assert.Zero(t, snap.StatusWrites(), "steady-state pass must skip no-op status writes")
		assert.Zero(t, liveCounter.Snapshot().Reads(), "a steady-state pass reads only the cache")
	})

	t.Run("startup to steady-state convergence emits no spurious requeues", func(t *testing.T) {
		t.Parallel()

		scheme := newArchiveTestScheme(t)
		require.NoError(t, rbacv1.AddToScheme(scheme))

		ws := &workspacesv1alpha1.Workspace{
			Name:       "converge-ws",
			Namespace:  testNamespace,
			UID:        "converge-ws-uid",
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image: testRuntimeImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("1Gi"),
				},
			},
		}

		base := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, &corev1.PersistentVolumeClaim{}, &corev1.Pod{}).
			WithObjects(ws).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    base,
			APIReader: base,
			Scheme:    scheme,
			Config:    newTestManagerConfigStore(t),
		}

		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)}

		// Step 1: Home PVC provisioned -> waits on Owned PVC watch (no requeue).
		res, err := reconciler.Reconcile(t.Context(), req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)

		require.NoError(t, base.Get(t.Context(), req.NamespacedName, ws))
		require.NotEmpty(t, ws.Status.HomeVolumeClaimName)

		home := new(corev1.PersistentVolumeClaim)
		require.NoError(t, base.Get(t.Context(), client.ObjectKey{Namespace: testNamespace, Name: ws.Status.HomeVolumeClaimName}, home))
		home.Status.Phase = corev1.ClaimBound
		require.NoError(t, base.Status().Update(t.Context(), home))

		// Step 2: Home Bound -> runtime Pod created -> waits on Owned Pod watch (no requeue).
		res, err = reconciler.Reconcile(t.Context(), req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)

		pod := new(corev1.Pod)
		require.NoError(t, base.Get(t.Context(), req.NamespacedName, pod))
		pod.Status.Phase = corev1.PodRunning
		pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		require.NoError(t, base.Status().Update(t.Context(), pod))

		// Step 3: Pod Ready -> Ready=True published (no requeue).
		res, err = reconciler.Reconcile(t.Context(), req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)

		// Step 4: Steady-state -> zero writes, zero live reads, zero requeue.
		cachedCounter := k8stest.NewCallCounter()
		liveCounter := k8stest.NewCallCounter()
		reconciler = withClients(reconciler, cachedCounter.Wrap(base), liveCounter.Wrap(base))

		res, err = reconciler.Reconcile(t.Context(), req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)
		assert.Zero(t, cachedCounter.Snapshot().ObjectWrites())
		assert.Zero(t, cachedCounter.Snapshot().StatusWrites())
		assert.Zero(t, liveCounter.Snapshot().Reads())
	})

	t.Run("creates no Home PVC or runtime Pod from a stale cache", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)

		staleCache := fake.NewClientBuilder().
			WithScheme(fixture.reconciler.Scheme).
			WithStatusSubresource(fixture.workspace, &corev1.PersistentVolumeClaim{}, &corev1.Pod{}).
			WithObjects(fixture.workspace.DeepCopy()).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			Build()

		cachedCounter := k8stest.NewCallCounter()
		liveCounter := k8stest.NewCallCounter()
		fixture.reconciler = withClients(fixture.reconciler, cachedCounter.Wrap(staleCache), liveCounter.Wrap(fixture.client))

		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(fixture.workspace)}
		_, err := fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)

		// The recorded Home name means the PVC is not created again; the
		// runtime Pod waits for StorageReady, which the PVC event restores.
		assert.Zero(t, cachedCounter.Snapshot().Creates, "a stale cache must not create a duplicate PVC or Pod")
	})

	t.Run("terminating runtime pod waits on Owned Pod watch without polling", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		fixture.pod.Finalizers = []string{testHoldFinalizer}
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.pod))
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.pod))

		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(fixture.workspace)}
		res, err := fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter, "terminating runtime Pod must wait on Owned Pod watch without polling")

		got := new(workspacesv1alpha1.Workspace)
		require.NoError(t, fixture.client.Get(fixture.ctx, req.NamespacedName, got))
		ready := meta.FindStatusCondition(got.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, "Stopping", ready.Reason)
	})

	t.Run("steady-state running Linux workspace with Worktree and Repository mounts reads only the cache", func(t *testing.T) {
		t.Parallel()

		const (
			appWorktree = "app"
			libWorktree = "lib"
			docsRepo    = "docs"
		)

		ctx := t.Context()
		scheme := newTestScheme(t)

		ws := &workspacesv1alpha1.Workspace{
			Name:       "mounts-budget",
			Namespace:  testNamespace,
			UID:        "mounts-budget-uid",
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image: testRuntimeImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass,
					Size:             resource.MustParse("1Gi"),
				},
				Mounts: []workspacesv1alpha1.WorkspaceMount{
					{
						Name:        appWorktree,
						Path:        appWorktree,
						WorktreeRef: &workspacesv1alpha1.LocalReference{Name: appWorktree},
					},
					{
						Name:        libWorktree,
						Path:        libWorktree,
						WorktreeRef: &workspacesv1alpha1.LocalReference{Name: libWorktree},
					},
					{
						Name:          docsRepo,
						Path:          docsRepo,
						ReadOnly:      true,
						RepositoryRef: &workspacesv1alpha1.LocalReference{Name: docsRepo},
					},
				},
			},
		}
		home := &corev1.PersistentVolumeClaim{
			Name:      ws.Name,
			Namespace: ws.Namespace,
			OwnerReferences: []metav1.OwnerReference{
				{
					UID:        ws.UID,
					Controller: new(true),
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		readyWorktree := func(name string) *repositoriesv1alpha1.Worktree {
			return &repositoriesv1alpha1.Worktree{
				Name:      name,
				Namespace: testNamespace,
				UID:       types.UID(name + "-uid"),
				Status: repositoriesv1alpha1.WorktreeStatus{
					VolumeClaimName: name,
					WorktreePath:    repositoryRootMountPath,
					Conditions: []metav1.Condition{
						{
							Type:   repositoriesv1alpha1.WorktreeConditionReady,
							Status: metav1.ConditionTrue,
							Reason: auditTestReadyReason,
						},
					},
				},
			}
		}
		repository := &repositoriesv1alpha1.Repository{
			Name:      docsRepo,
			Namespace: testNamespace,
			UID:       "docs-uid",
			Status: repositoriesv1alpha1.RepositoryStatus{
				VolumeClaimName: docsRepo,
				Conditions: []metav1.Condition{
					{
						Type:   repositoriesv1alpha1.RepositoryConditionStorageReady,
						Status: metav1.ConditionTrue,
						Reason: auditTestReadyReason,
					},
				},
			},
		}

		base := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, home, &corev1.Pod{}, &repositoriesv1alpha1.Worktree{}, &repositoriesv1alpha1.Repository{}).
			WithObjects(ws, home, readyWorktree(appWorktree), readyWorktree(libWorktree), repository).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			Build()
		reconciler := &WorkspaceReconciler{
			Client:    base,
			APIReader: base,
			Scheme:    scheme,
			Config:    newTestManagerConfigStore(t),
		}
		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)}

		// Pass 1 creates the runtime Pod, pass 2 writes the hot mounts and
		// creates their carrier, and pass 3 publishes Ready=True. Every Pod
		// becomes Ready on a node after each pass, and rc-node attaches every
		// desired hot mount.
		for range 4 {
			_, err := reconciler.Reconcile(ctx, req)
			require.NoError(t, err)

			pods := new(corev1.PodList)
			require.NoError(t, base.List(ctx, pods, client.InNamespace(testNamespace)))

			for index := range pods.Items {
				pod := &pods.Items[index]
				pod.Spec.NodeName = auditTestNodeName
				pod.UID = types.UID(pod.Name + "-uid")
				require.NoError(t, base.Update(ctx, pod))
				pod.Status.Phase = corev1.PodRunning
				pod.Status.Conditions = []corev1.PodCondition{
					{
						Type:   corev1.PodReady,
						Status: corev1.ConditionTrue,
					},
				}

				desired, err := hotmount.Decode(pod.Annotations[hotmount.DesiredAnnotation])
				require.NoError(t, err)

				for _, mount := range desired.Mounts {
					pod.Status.Conditions = append(pod.Status.Conditions, corev1.PodCondition{
						Type:   corev1.PodConditionType(mount.ConditionType()),
						Status: corev1.ConditionTrue,
						Reason: hotmount.ReasonAttached,
					})
				}

				require.NoError(t, base.Status().Update(ctx, pod))
			}
		}

		converged := new(workspacesv1alpha1.Workspace)
		require.NoError(t, base.Get(ctx, req.NamespacedName, converged))
		require.True(t, meta.IsStatusConditionTrue(converged.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady), "the Workspace must converge to Ready")

		cachedCounter := k8stest.NewCallCounter()
		liveCounter := k8stest.NewCallCounter()
		liveGetsByKind := map[string]int{}
		reconciler = withClients(reconciler, cachedCounter.Wrap(base), interceptor.NewClient(liveCounter.Wrap(base), interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				gvk, err := apiutil.GVKForObject(obj, scheme)
				require.NoError(t, err)

				liveGetsByKind[gvk.Kind]++

				return c.Get(ctx, key, obj, opts...)
			},
		}))

		res, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)

		cached := cachedCounter.Snapshot()
		assert.Zero(t, cached.ObjectWrites(), "steady-state pass with mounts must not write objects")
		assert.Zero(t, cached.StatusWrites(), "steady-state pass with mounts must skip no-op status writes")

		live := liveCounter.Snapshot()
		assert.Zero(t, live.Reads(), "steady-state pass with mounts reads only the cache")
		assert.Empty(t, liveGetsByKind, "live GETs by kind per steady-state pass")
	})
}

func TestManagerConfigRollout(t *testing.T) {
	t.Parallel()

	t.Run("rolls out the home volume mode and attributes Pods", func(t *testing.T) {
		t.Parallel()

		raw := []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
rollouts:
  homeVolumeMode:
    default: Filesystem
    rules:
      - name: canary-block
        matchNamespaces: ["canary-*"]
        value: Block
  features:
    dockerLazy:
      default: false
      rules:
        - name: canary-lazy
          matchNamespaces: ["canary-*"]
          value: true
`)

		store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, raw, "rv-1")
		require.NoError(t, err)

		rec := &WorkspaceReconciler{Config: store}

		const canaryNS = "canary-1"

		t.Run("RolloutAppliesWhenSpecVolumeModeUnset", func(t *testing.T) {
			t.Parallel()

			ws := &workspacesv1alpha1.Workspace{
				Name:      "ws-canary",
				Namespace: canaryNS,
				UID:       "uid-canary",
			}
			cfg := resolveTestWorkspaceConfig(t, rec, context.Background(), ws)

			assert.Equal(t, corev1.PersistentVolumeBlock, cfg.HomeVolumeMode().ToValue())
			assert.True(t, cfg.Docker.Lazy)

			resolved := &workspaceobj.ResolvedWorkspace{
				Runtime:       testRCPlatform(t),
				Image:         cfg.RunnerImage().ToValue(),
				RCKubeImage:   cfg.RCKubeImage().ToValue(),
				HomeClaimName: "ws-canary-home",
				ManagerConfig: cfg,
			}
			resolved.Storage.VolumeMode = cfg.HomeVolumeMode().ToPtr()

			claim := homepvcs.New(ws, homepvcs.Inputs{
				Name:    resolved.HomeClaimName,
				Storage: resolved.Storage,
				Image:   resolved.Image,
			})
			require.NotNil(t, claim.Spec.VolumeMode)
			assert.Equal(t, corev1.PersistentVolumeBlock, *claim.Spec.VolumeMode)

			pod, err := workspaceobj.BuildRuntimePod(ws, resolved)
			require.NoError(t, err)

			rawAnn := pod.Annotations[workspaceobj.WorkspaceRolloutsAnnotation]
			require.NotEmpty(t, rawAnn, "non-default rollout decisions must be stamped on runtime Pod")

			var decoded map[string]string
			require.NoError(t, json.Unmarshal([]byte(rawAnn), &decoded))
			assert.Equal(t, "canary-block=Block", decoded[string(managerconfig.RolloutFlagHomeVolumeMode)])
			assert.Equal(t, "canary-lazy=true", decoded[managerconfig.FeatureFlagKey(managerconfig.RolloutFeatureDockerLazy)])
		})

		t.Run("ExplicitSpecVolumeModeWinsOverRollout", func(t *testing.T) {
			t.Parallel()

			explicitFS := corev1.PersistentVolumeFilesystem
			ws := &workspacesv1alpha1.Workspace{
				Name:      "ws-explicit",
				Namespace: canaryNS,
				UID:       "uid-explicit",
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						VolumeMode: &explicitFS,
					},
				},
			}
			cfg := resolveTestWorkspaceConfig(t, rec, context.Background(), ws)

			resolved := &workspaceobj.ResolvedWorkspace{
				Runtime:       testRCPlatform(t),
				Image:         cfg.RunnerImage().ToValue(),
				HomeClaimName: "ws-explicit-home",
				Storage:       workspacesv1alpha1.PersistentStorageSpec{VolumeMode: &explicitFS},
			}
			resolved.Storage.VolumeMode = cfg.HomeVolumeMode().ToPtr()

			claim := homepvcs.New(ws, homepvcs.Inputs{
				Name:    resolved.HomeClaimName,
				Storage: resolved.Storage,
				Image:   resolved.Image,
			})
			require.NotNil(t, claim.Spec.VolumeMode)
			assert.Equal(t, corev1.PersistentVolumeFilesystem, *claim.Spec.VolumeMode, "explicit spec.storage.volumeMode must override rollout")
		})

		t.Run("UnmatchedCohortStaysCurrentOnCanaryRollout", func(t *testing.T) {
			t.Parallel()

			prodWS := &workspacesv1alpha1.Workspace{
				Name:      "ws-prod",
				Namespace: "prod-1",
				UID:       "uid-prod",
			}
			canaryWS := &workspacesv1alpha1.Workspace{
				Name:      "ws-canary",
				Namespace: canaryNS,
				UID:       "uid-canary",
			}

			prodCfg := resolveTestWorkspaceConfig(t, rec, context.Background(), prodWS)
			canaryCfg := resolveTestWorkspaceConfig(t, rec, context.Background(), canaryWS)

			assert.Empty(t, prodCfg.Rollouts.ActiveDecisions)
			assert.NotEqual(t, prodCfg.Effective.RuntimeConfigHash(), canaryCfg.Effective.RuntimeConfigHash())
		})

		t.Run("keeps running Pods current when only homeVolumeMode rolls out", func(t *testing.T) {
			t.Parallel()

			store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
rollouts:
  homeVolumeMode:
    default: Filesystem
`), "rv-1")
			require.NoError(t, err)

			rec := &WorkspaceReconciler{Config: store}
			ws := &workspacesv1alpha1.Workspace{
				Name:      "ws-home-mode",
				Namespace: canaryNS,
				UID:       "uid-home-mode",
			}

			cfgBefore := resolveTestWorkspaceConfig(t, rec, t.Context(), ws)
			assert.Equal(t, corev1.PersistentVolumeFilesystem, cfgBefore.HomeVolumeMode().ToValue())

			resolvedBefore := &workspaceobj.ResolvedWorkspace{
				Runtime:       testRCPlatform(t),
				Image:         cfgBefore.RunnerImage().ToValue(),
				RCKubeImage:   cfgBefore.RCKubeImage().ToValue(),
				HomeClaimName: "ws-home-mode-home",
				ManagerConfig: cfgBefore,
			}
			podBefore, err := workspaceobj.BuildRuntimePod(ws, resolvedBefore)
			require.NoError(t, err)

			_, err = store.ReloadFromYAML([]byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
rollouts:
  homeVolumeMode:
    default: Filesystem
    rules:
      - name: canary-block
        matchNamespaces: ["canary-*"]
        value: Block
`), "rv-2")
			require.NoError(t, err)

			cfgAfter := resolveTestWorkspaceConfig(t, rec, t.Context(), ws)
			assert.Equal(t, corev1.PersistentVolumeBlock, cfgAfter.HomeVolumeMode().ToValue())
			assert.Equal(t, "canary-block=Block", cfgAfter.Rollouts.ActiveDecisions[string(managerconfig.RolloutFlagHomeVolumeMode)])
			assert.Equal(t, cfgBefore.Effective.RuntimeConfigHash(), cfgAfter.Effective.RuntimeConfigHash(), "homeVolumeMode-only rollout must keep RuntimeConfigHash stable")

			resolvedAfter := *resolvedBefore
			resolvedAfter.ManagerConfig = cfgAfter
			fingerprintAfter, err := workspaceobj.ComputePlanFingerprint(ws, &resolvedAfter)
			require.NoError(t, err)
			assert.Equal(t, podBefore.Annotations[workspaceobj.WorkspacePlanFingerprintAnnotation], fingerprintAfter, "existing running Pod keeps its plan on homeVolumeMode rollout")

			newClaim := homepvcs.New(ws, homepvcs.Inputs{
				Name:    "ws-home-mode-home-new",
				Storage: workspacesv1alpha1.PersistentStorageSpec{VolumeMode: cfgAfter.HomeVolumeMode().ToPtr()},
				Image:   cfgAfter.RunnerImage().ToValue(),
			})
			require.NotNil(t, newClaim.Spec.VolumeMode)
			assert.Equal(t, corev1.PersistentVolumeBlock, *newClaim.Spec.VolumeMode, "new home PVC must receive rolled-out Block mode")
		})
	})

	t.Run("resolves the effective Docker RuntimeClass for LXCFS", func(t *testing.T) {
		t.Parallel()

		raw := []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
runtime:
  lxcfsDir: /var/lib/lxcfs
docker:
  runtimeClass: kata-example
rollouts:
  lxcfsDir:
    default: /var/lib/lxcfs
    rules:
      - name: skip-kata
        matchRuntimeClasses: ["kata-*"]
        value: ""
`)

		store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, raw, "rv-1")
		require.NoError(t, err)

		rec := &WorkspaceReconciler{Config: store}

		t.Run("ImplicitKataViaDockerSkipsLXCFS", func(t *testing.T) {
			t.Parallel()

			ws := &workspacesv1alpha1.Workspace{
				Name:      "ws-docker-kata",
				Namespace: "tenant-1",
				UID:       "uid-docker-kata",
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Docker: &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
				},
			}

			cfg := resolveTestWorkspaceConfig(t, rec, context.Background(), ws)
			assert.Empty(t, cfg.Effective.Runtime.LXCFSDir, "Workspace inheriting docker.runtimeClass=kata-example must skip LXCFS")
			assert.Equal(t, "skip-kata=disabled", cfg.Rollouts.ActiveDecisions[string(managerconfig.RolloutFlagLXCFSDir)])
		})

		t.Run("ExplicitGVisorKeepsLXCFS", func(t *testing.T) {
			t.Parallel()

			gvisor := "gvisor"
			ws := &workspacesv1alpha1.Workspace{
				Name:      "ws-gvisor",
				Namespace: "tenant-1",
				UID:       "uid-gvisor",
				Spec: workspacesv1alpha1.WorkspaceSpec{
					RuntimeClassName: &gvisor,
				},
			}

			cfg := resolveTestWorkspaceConfig(t, rec, context.Background(), ws)
			assert.Equal(t, "/var/lib/lxcfs", cfg.Effective.Runtime.LXCFSDir)
			assert.Empty(t, cfg.Rollouts.ActiveDecisions)
		})
	})

	// ROOT CAUSE:
	//
	// resolveManagerConfigForTarget previously built EvalContext from base
	// cfg.Defaults.Workspace before evaluating defaults.rules. When a default rule
	// assigned runtimeClassName or docker.enabled (which selects docker.runtimeClass),
	// subsequent rollouts matching matchRuntimeClasses saw an empty RuntimeClass and
	// failed to match.
	//
	// Resolve defaults.rules first against base target metadata, recompute effective
	// RuntimeClass and DockerEnabled from post-defaults values, then evaluate rollouts.
	t.Run("uses the RuntimeClass and Docker settings after defaults", func(t *testing.T) {
		t.Parallel()

		raw := []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
docker:
  runtimeClass: kata-docker
defaults:
  rules:
    - name: prod-kata
      matchNamespaces: ["prod-*"]
      workspace:
        runtimeClassName: kata-prod
    - name: docker-team
      matchNamespaces: ["docker-*"]
      workspace:
        docker:
          enabled: true
rollouts:
  homeVolumeMode:
    default: Filesystem
    rules:
      - name: kata-block
        matchRuntimeClasses: ["kata-*"]
        value: Block
`)

		store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, raw, "rv-1")
		require.NoError(t, err)

		rec := &WorkspaceReconciler{Config: store}

		t.Run("matches rollout on runtimeClass assigned by defaults rule", func(t *testing.T) {
			t.Parallel()

			ws := &workspacesv1alpha1.Workspace{
				Name:      "ws-prod",
				Namespace: "prod-alpha",
				UID:       "uid-prod-alpha",
			}

			cfg := resolveTestWorkspaceConfig(t, rec, context.Background(), ws)
			assert.Equal(t, "kata-prod", cfg.RuntimeClassName().ToValue())
			assert.Equal(t, corev1.PersistentVolumeBlock, cfg.HomeVolumeMode().ToValue())
			assert.Equal(t, "kata-block=Block", cfg.Rollouts.ActiveDecisions[string(managerconfig.RolloutFlagHomeVolumeMode)])
		})

		t.Run("matches rollout on docker runtimeClass assigned by defaults rule", func(t *testing.T) {
			t.Parallel()

			ws := &workspacesv1alpha1.Workspace{
				Name:      "ws-docker",
				Namespace: "docker-team",
				UID:       "uid-docker-team",
			}

			cfg := resolveTestWorkspaceConfig(t, rec, context.Background(), ws)
			assert.True(t, cfg.DockerEnabled().ToValue())
			assert.Equal(t, corev1.PersistentVolumeBlock, cfg.HomeVolumeMode().ToValue())
			assert.Equal(t, "kata-block=Block", cfg.Rollouts.ActiveDecisions[string(managerconfig.RolloutFlagHomeVolumeMode)])

			placement := cfg.ArchivePlacement(ws, nil)
			assert.Empty(t, placement.NodeSelector, "manager config Docker settings are no longer a placement source")
			assert.Nil(t, placement.RuntimeClassName)
		})
	})

	// Decision R1 of the Pod Modules design: lazy is a setting of the Docker
	// entry of the Pod Manifest, so it joins the plan fingerprint and a
	// toggle follows the update policy instead of never reaching a running
	// Pod.
	t.Run("changes the plan fingerprint when Docker lazy toggles", func(t *testing.T) {
		t.Parallel()

		wsObj := &workspacesv1alpha1.Workspace{
			Name:      "ws-docker",
			Namespace: "tenant-a",
		}

		resolvedLazyOff := &workspaceobj.ResolvedWorkspace{
			Runtime: testRCPlatform(t),
			Image:   testRunnerImage,
			Docker: &podspec.WorkspaceDockerPodConfig{
				Image: "docker:28-dind",
				Lazy:  false,
			},
		}

		resolvedLazyOn := &workspaceobj.ResolvedWorkspace{
			Runtime: testRCPlatform(t),
			Image:   testRunnerImage,
			Docker: &podspec.WorkspaceDockerPodConfig{
				Image: "docker:28-dind",
				Lazy:  true,
			},
		}

		hashOff, err := workspaceobj.ComputePlanFingerprint(wsObj, resolvedLazyOff)
		require.NoError(t, err)

		hashOn, err := workspaceobj.ComputePlanFingerprint(wsObj, resolvedLazyOn)
		require.NoError(t, err)

		assert.NotEqual(t, hashOff, hashOn, "toggling docker.lazy must change the plan fingerprint")
	})
}

func TestManagerConfigWorkspaceSettings(t *testing.T) {
	t.Parallel()

	store := newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
		cfg.Runtime.PodLevelResources = new(true)
		cfg.Needy.Image = "example/actor"
		cfg.DataPlane.GatewaySPIFFEID = "spiffe://example.test/gateway"
	})

	r := &WorkspaceReconciler{Config: store}
	cfg := resolveTestWorkspaceConfig(t, r, t.Context(), new(workspacesv1alpha1.Workspace))
	check := assert.New(t)
	check.Equal(new(true), cfg.Effective.Runtime.PodLevelResources)
	check.Equal("example/actor", cfg.Effective.Needy.Image)
	check.Equal("spiffe://example.test/gateway", cfg.Effective.DataPlane.GatewaySPIFFEID)
	check.Equal(string(workspaceobj.DefaultGPUResourceNames().Count), cfg.Effective.GPU.Resource)

	warm := resolveTestWarmPoolConfig(t, store, new(workspacesv1alpha1.WorkspaceWarmPool))
	check.Equal(cfg.Effective.Runtime.PodLevelResources, warm.Effective.Runtime.PodLevelResources)
	check.Equal(managerconfig.DefaultDockerDinDImage, cfg.Docker.DinDImage)
	check.Equal(managerconfig.DefaultDockerStorageSize, cfg.Docker.DefaultStorage.String())
	check.Equal(cfg.Docker, warm.Docker)
}

func TestWorkspaceConfigSetup(t *testing.T) {
	t.Parallel()

	store := newTestManagerConfigStore(t)

	r := &WorkspaceReconciler{Config: store}
	_, err := r.resolveManagerConfig(t.Context(), new(workspacesv1alpha1.Workspace))
	require.NoError(t, err)

	r.Config = nil
	_, err = r.resolveManagerConfig(t.Context(), new(workspacesv1alpha1.Workspace))
	require.ErrorContains(t, err, "manager config store")
}

const (
	testDefaultsNamespace    = "defaults-ns"
	testDefaultsRuntimeClass = "kata-defaults"
	testDefaultsRunnerImage  = "ghcr.io/example/runner:test"
)

func TestDockerDefaults(t *testing.T) {
	t.Parallel()

	withDockerDefaultOn := func(cfg *managerconfig.ManagerConfig) {
		cfg.Docker.RuntimeClass = testDefaultsRuntimeClass
		cfg.Defaults.Workspace.Docker = &managerconfig.DockerDefaults{Enabled: new(true)}
	}

	t.Run("follows the cluster default", func(t *testing.T) {
		t.Parallel()

		t.Run("inherits cluster default when spec.docker is omitted", func(t *testing.T) {
			t.Parallel()

			ws := &workspacesv1alpha1.Workspace{
				Name:      "ws-default",
				Namespace: testDefaultsNamespace,
			}

			r := &WorkspaceReconciler{Config: newTestManagerConfigStore(t, withDockerDefaultOn)}
			assert.True(t, resolveTestWorkspaceConfig(t, r, t.Context(), ws).DockerEnabled().ToValue())

			r.Config = newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.Docker.RuntimeClass = testDefaultsRuntimeClass
				cfg.Defaults.Workspace.Docker = &managerconfig.DockerDefaults{Enabled: new(false)}
			})
			assert.False(t, resolveTestWorkspaceConfig(t, r, t.Context(), ws).DockerEnabled().ToValue())
		})

		t.Run("explicit spec.docker.enabled=false opts out of cluster default", func(t *testing.T) {
			t.Parallel()

			ws := &workspacesv1alpha1.Workspace{
				Name:      "ws-opt-out",
				Namespace: testDefaultsNamespace,
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
						Enabled: false,
					},
				},
			}

			r := &WorkspaceReconciler{Config: newTestManagerConfigStore(t, withDockerDefaultOn)}
			assert.False(t, resolveTestWorkspaceConfig(t, r, t.Context(), ws).DockerEnabled().ToValue())
		})

		t.Run("non-Linux Workspace ignores cluster defaultEnabled when spec.docker is omitted", func(t *testing.T) {
			t.Parallel()

			r := &WorkspaceReconciler{
				Config: newTestManagerConfigStore(t, withDockerDefaultOn),
			}
			rt, err := podspec.Resolve(podspec.Target{OS: corev1.Windows})
			require.NoError(t, err)

			ws := &workspacesv1alpha1.Workspace{
				Name:      "ws-win",
				Namespace: testDefaultsNamespace,
			}
			resolved := &workspaceobj.ResolvedWorkspace{
				Runtime:       rt,
				ManagerConfig: resolveTestWorkspaceConfig(t, r, t.Context(), ws),
			}

			require.NoError(t, (&workspace.Workspace{
				Raw:  ws,
				Plan: resolved,
			}).SyncDocker(t.Context(), r.kube().Client()))
			assert.Nil(t, resolved.Docker)
		})
	})

	t.Run("applies to the default WarmPool", func(t *testing.T) {
		t.Parallel()

		t.Run("resolves defaultWarmPool when spec.warmPoolRef is omitted", func(t *testing.T) {
			t.Parallel()

			rt, err := podspec.Resolve(podspec.Target{OS: corev1.Linux})
			require.NoError(t, err)

			ws := &workspacesv1alpha1.Workspace{
				Name:      "ws-blank",
				Namespace: testDefaultsNamespace,
			}
			resolved := &workspaceobj.ResolvedWorkspace{
				Runtime: rt,
				Image:   testDefaultsRunnerImage,
			}

			assert.Equal(t, "pool-default", workspaceobj.WorkspaceWarmPoolName(ws, "pool-default"))
			assert.True(t, workspaceobj.WorkspaceEligibleForWarmPool(ws, resolved, "pool-default"))
			assert.False(t, workspaceobj.WorkspaceEligibleForWarmPool(ws, resolved, ""))

			ws.Spec.WarmPoolRef = &workspacesv1alpha1.LocalReference{Name: "pool-explicit"}
			assert.Equal(t, "pool-explicit", workspaceobj.WorkspaceWarmPoolName(ws, "pool-default"))
		})

		t.Run("warm pool inherits docker.defaultEnabled and matches Workspace", func(t *testing.T) {
			t.Parallel()

			store := newTestManagerConfigStore(t, withDockerDefaultOn)
			pool := &workspacesv1alpha1.WorkspaceWarmPool{}
			assert.True(t, resolveTestWarmPoolConfig(t, store, pool).DockerEnabled().ToValue())

			pool.Spec.Docker = &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: false}
			assert.False(t, resolveTestWarmPoolConfig(t, store, pool).DockerEnabled().ToValue())

			res := corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("1"),
					corev1.ResourceMemory: resource.MustParse("1Gi"),
				},
				Limits: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("1"),
					corev1.ResourceMemory: resource.MustParse("1Gi"),
				},
			}
			ws := &workspacesv1alpha1.Workspace{}
			r := &WorkspaceReconciler{Config: store}
			cfg := resolveTestWorkspaceConfig(t, r, t.Context(), ws)
			resolved := plannedWarmWorkspace(t, ws, testRCPlatform(t), testDefaultsRunnerImage, cfg)

			manifestArgs := warmManifestArgs(t, resolved.RuntimeDef.RuntimeFingerprint(), runtimedef.DockerModePrivileged)
			runtimeRes, dockerRes := podspec.SplitDockerResources(res)
			candidate := &corev1.Pod{
				Spec: corev1.PodSpec{
					RuntimeClassName: new(testDefaultsRuntimeClass),
					InitContainers: []corev1.Container{
						{
							Name: podspec.DockerContainerName,
							SecurityContext: &corev1.SecurityContext{
								Privileged: new(true),
							},
							Resources: dockerRes,
							Args:      append(slices.Clone(manifestArgs), "--", "dockerd"),
						},
					},
					Containers: []corev1.Container{
						{
							Name:      "rc-kube",
							Image:     testDefaultsRunnerImage,
							Resources: runtimeRes,
							Args:      manifestArgs,
						},
					},
				},
			}

			assert.True(t, workspaceobj.WarmPodMatchesWorkspace(candidate, resolved, res))

			ws.Spec.Docker = &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: false}
			resolved = plannedWarmWorkspace(t, ws, testRCPlatform(t), testDefaultsRunnerImage, resolveTestWorkspaceConfig(t, r, t.Context(), ws))
			assert.False(t, workspaceobj.WarmPodMatchesWorkspace(candidate, resolved, res))
		})
	})

	// ROOT CAUSE:
	//
	// WorkspaceDockerSpec.Enabled previously had `json:"enabled,omitempty"` alongside
	// `+kubebuilder:default=true`. When a Go client (such as `rcctl workspace create --docker=false`)
	// serialized `&WorkspaceDockerSpec{Enabled: false}`, Go omitted `enabled` and emitted `{}`,
	// causing the Kubernetes API server to default `spec.docker.enabled` back to `true`.
	//
	// Removing `omitempty` from `Enabled` guarantees `"enabled":false` is emitted on the wire
	// whenever `spec.docker` is non-nil, while `spec.docker == nil` remains omitted.
	t.Run("keeps an explicit false in JSON", func(t *testing.T) {
		t.Parallel()

		raw, err := json.Marshal(&workspacesv1alpha1.WorkspaceDockerSpec{Enabled: false})
		require.NoError(t, err)
		assert.JSONEq(t, `{"enabled":false}`, string(raw))
	})
}

// warmManifestArgs returns the Pod Manifest argument of a warm Pod
// container whose plan has fingerprint and enables Docker in mode.
func warmManifestArgs(t *testing.T, fingerprint string, mode runtimedef.DockerMode) []string {
	t.Helper()

	encoded, err := podmanifest.Encode(&podmanifest.Manifest{
		APIVersion:  podmanifest.APIVersion,
		Fingerprint: fingerprint,
		Docker:      &podmanifest.Docker{Mode: mode, Socket: podspec.DockerSocketPath},
	})
	require.NoError(t, err)

	return []string{"--" + podmanifest.ManifestFlag + "=" + encoded}
}

// decodeLifecycleActions returns the lifecycle actions of an rc-kube
// lifecycle command line.
func decodeLifecycleActions(t *testing.T, command []string) []lifecycle.Action {
	t.Helper()

	encoded, ok := cliargs.Lookup(command, "actions")
	require.True(t, ok, "the lifecycle command has no --actions argument")

	actions, err := lifecycle.Decode(encoded)
	require.NoError(t, err)

	return actions
}

func TestWorkspaceReconcilerConcurrentReconciles(t *testing.T) {
	t.Parallel()

	const count = 8

	scheme := newTestScheme(t)
	objects := make([]client.Object, 0, count)

	for i := range count {
		name := fmt.Sprintf("concurrent-ws-%02d", i)
		objects = append(objects, &workspacesv1alpha1.Workspace{
			Name:       name,
			Namespace:  testNamespace,
			UID:        types.UID(name + "-uid"),
			Generation: 1,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image:        testRuntimeImage,
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass,
					Size:             resource.MustParse("20Gi"),
				},
			},
		})
	}

	kubeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(
			&workspacesv1alpha1.Workspace{},
			&corev1.PersistentVolumeClaim{},
			&corev1.Pod{},
		).
		WithObjects(objects...).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
		WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).
		WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
		Build()

	wsMetrics, err := metrics.NewWorkspaceMetrics(noop.NewMeterProvider().Meter(metrics.InstrumentationName))
	require.NoError(t, err)

	reconciler := &WorkspaceReconciler{
		Client:        kubeClient,
		APIReader:     kubeClient,
		Scheme:        scheme,
		Config:        newTestManagerConfigStore(t),
		Metrics:       wsMetrics,
		EventRecorder: events.NewFakeRecorder(128),
	}

	ctx := t.Context()

	var wg sync.WaitGroup

	errs := make(chan error, count)

	for i := range count {
		name := fmt.Sprintf("concurrent-ws-%02d", i)
		key := client.ObjectKey{Namespace: testNamespace, Name: name}

		wg.Go(func() {
			// Pass 1: add finalizer and create Home PVC.
			_, recErr := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			if recErr != nil {
				errs <- fmt.Errorf("%s pass 1: %w", name, recErr)
				return
			}

			ws := new(workspacesv1alpha1.Workspace)

			getErr := kubeClient.Get(ctx, key, ws)
			if getErr != nil {
				errs <- fmt.Errorf("%s get after pass 1: %w", name, getErr)
				return
			}

			// Bind Home PVC and reconcile to create the runtime Pod.
			if ws.Status.HomeVolumeClaimName == "" {
				errs <- fmt.Errorf("%s expected status.homeVolumeClaimName after pass 1", name)
				return
			}

			pvc := new(corev1.PersistentVolumeClaim)

			getErr = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: ws.Status.HomeVolumeClaimName}, pvc)
			if getErr != nil {
				errs <- fmt.Errorf("%s get home pvc: %w", name, getErr)
				return
			}

			pvc.Status.Phase = corev1.ClaimBound
			pvc.Status.Capacity = corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("20Gi")}

			updErr := kubeClient.Status().Update(ctx, pvc)
			if updErr != nil {
				errs <- fmt.Errorf("%s bind pvc: %w", name, updErr)
				return
			}

			_, recErr = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			if recErr != nil {
				errs <- fmt.Errorf("%s pass 2: %w", name, recErr)
				return
			}

			// Mark runtime Pod Running+Ready and reconcile to Ready=True.
			pod := new(corev1.Pod)

			getErr = kubeClient.Get(ctx, runtimepods.KeyOf(ws), pod)
			if getErr != nil {
				errs <- fmt.Errorf("%s get runtime pod: %w", name, getErr)
				return
			}

			pod.Status.Phase = corev1.PodRunning
			pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}

			updErr = kubeClient.Status().Update(ctx, pod)
			if updErr != nil {
				errs <- fmt.Errorf("%s mark pod ready: %w", name, updErr)
				return
			}

			_, recErr = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			if recErr != nil {
				errs <- fmt.Errorf("%s pass 3: %w", name, recErr)
				return
			}

			getErr = kubeClient.Get(ctx, key, ws)
			if getErr != nil {
				errs <- fmt.Errorf("%s get ready ws: %w", name, getErr)
				return
			}

			ready := meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
			if ready == nil || ready.Status != metav1.ConditionTrue {
				errs <- fmt.Errorf("%s expected Ready=True, got %+v", name, ready)
				return
			}

			// Suspend and confirm the runtime Pod is removed.
			ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
			ws.Generation++

			updErr = kubeClient.Update(ctx, ws)
			if updErr != nil {
				errs <- fmt.Errorf("%s suspend ws: %w", name, updErr)
				return
			}

			for range 2 {
				_, recErr = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				if recErr != nil {
					errs <- fmt.Errorf("%s suspend pass: %w", name, recErr)
					return
				}
			}

			getErr = kubeClient.Get(ctx, key, ws)
			if getErr != nil {
				errs <- fmt.Errorf("%s get suspended ws: %w", name, getErr)
				return
			}

			ready = meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
			if ready == nil || ready.Reason != workspaceobj.ReasonSuspended {
				errs <- fmt.Errorf("%s expected Suspended, got %+v", name, ready)
				return
			}

			// Delete and run finalizer to completion.
			delErr := kubeClient.Delete(ctx, ws)
			if delErr != nil {
				errs <- fmt.Errorf("%s delete ws: %w", name, delErr)
				return
			}

			_, recErr = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			if recErr != nil {
				errs <- fmt.Errorf("%s finalize pass: %w", name, recErr)
				return
			}

			getErr = kubeClient.Get(ctx, key, new(workspacesv1alpha1.Workspace))
			if !apierrors.IsNotFound(getErr) {
				errs <- fmt.Errorf("%s expected workspace deleted, got err=%w", name, getErr)
			}
		})
	}

	wg.Wait()
	close(errs)

	for err := range errs {
		require.NoError(t, err)
	}
}
