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
	"errors"
	"slices"
	"testing"
	"time"

	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/workspacemodel"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	testingclock "k8s.io/utils/clock/testing"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const (
	testWarmWakeRunnerImage = "runner:latest"
	testWarmWakeRCKubeImage = "rc-kube:latest"
)

func newWarmWakeTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, batchv1.AddToScheme(scheme))
	require.NoError(t, coordinationv1.AddToScheme(scheme))
	require.NoError(t, rbacv1.AddToScheme(scheme))
	require.NoError(t, storagev1.AddToScheme(scheme))
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	return scheme
}

func TestEphemeralDockerPVCRetainedDuringWarmSuspendAndDeletedOnArchiveOrNoArchive(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)

	t.Run("RetainedOnWarmSuspendAndDeletedOnArchiveComplete", func(t *testing.T) {
		t.Parallel()

		scheme := newWarmWakeTestScheme(t)
		ws := &workspacesv1alpha1.Workspace{
			Name:       "ws-warm",
			Namespace:  testNamespace,
			UID:        types.UID("uid-ws-warm"),
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
				Docker:       &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						Enabled:        true,
						AfterSuspended: &metav1.Duration{Duration: time.Hour},
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "ws-warm-home",
				SuspendedAt:         ptr.To(metav1.NewTime(now)),
			},
		}

		homePVC := &corev1.PersistentVolumeClaim{
			Name:      "ws-warm-home",
			UID:       "warm-home-uid",
			Namespace: testNamespace,
			Status:    corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

		dockerPVC := &corev1.PersistentVolumeClaim{
			Name:      workspaceobj.WorkspaceDockerEphemeralClaimName(ws.Name),
			Namespace: testNamespace,
			Status:    corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, dockerPVC, scheme))

		fc := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, homePVC, dockerPVC).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			WithObjects(ws, homePVC, dockerPVC).
			Build()

		r := &WorkspaceReconciler{
			Client:      fc,
			APIReader:   fc,
			Scheme:      scheme,
			RunnerImage: testWarmWakeRunnerImage,
			RCKubeImage: testWarmWakeRCKubeImage,
			Clock:       testingclock.NewFakeClock(now),
			Docker: workspaceobj.DockerConfig{
				RuntimeClass: "kata-clh",
				StorageClass: "local-lvm",
			},
			StorageArchive: storagearchive.Config{
				DefaultBucket:      "archive-bucket",
				DefaultRegion:      "us-east-1",
				RepoPasswordSecret: "test-secret",
			},
		}

		// 1. Warm suspend retains <ws>-docker-ephemeral.
		res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
		require.NoError(t, err)
		assert.Equal(t, time.Hour, res.RequeueAfter)

		gotDockerPVC := new(corev1.PersistentVolumeClaim)
		require.NoError(t, fc.Get(context.Background(), client.ObjectKeyFromObject(dockerPVC), gotDockerPVC), "ephemeral docker PVC must be retained during WarmSuspended")

		// 2. Completing archive Job deletes both home PVC and <ws>-docker-ephemeral.
		job := &batchv1.Job{
			Name:      storagearchive.PushJobName(ws),
			Namespace: testNamespace,
			UID:       "archive-push-job-uid",
			OwnerReferences: []metav1.OwnerReference{
				*metav1.NewControllerRef(ws, workspacesv1alpha1.GroupVersion.WithKind(testArchiveKind)),
			},
			Status: batchv1.JobStatus{
				Succeeded: 1,
				Conditions: []batchv1.JobCondition{
					{Type: batchv1.JobComplete, Status: corev1.ConditionTrue},
				},
			},
		}
		require.NoError(t, fc.Create(context.Background(), job))

		wsLatest := new(workspacesv1alpha1.Workspace)
		require.NoError(t, fc.Get(context.Background(), client.ObjectKeyFromObject(ws), wsLatest))
		wsLatest.Status.StorageArchive = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
			State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
		}
		require.NoError(t, fc.Status().Update(context.Background(), wsLatest))

		// Remove hold pod so reconcileArchiveJob reaches completeArchiveJob.
		holdPod := &corev1.Pod{Name: storagearchive.HoldPodName(ws), Namespace: testNamespace}
		require.NoError(t, fc.Delete(context.Background(), holdPod))

		r.Clock = testingclock.NewFakeClock(now.Add(2 * time.Hour))
		_, err = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
		require.NoError(t, err)

		err = fc.Get(context.Background(), client.ObjectKeyFromObject(dockerPVC), new(corev1.PersistentVolumeClaim))
		assert.True(t, apierrors.IsNotFound(err), "ephemeral docker PVC must be deleted when archiving completes")
	})

	t.Run("DeletedOnSuspendWhenArchiveDisabled", func(t *testing.T) {
		t.Parallel()

		scheme := newWarmWakeTestScheme(t)
		ws := &workspacesv1alpha1.Workspace{
			Name:       "ws-noarchive",
			Namespace:  testNamespace,
			UID:        types.UID("uid-ws-noarchive"),
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
				Docker:       &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("10Gi"),
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "ws-noarchive-home",
			},
		}

		homePVC := &corev1.PersistentVolumeClaim{
			Name:      "ws-noarchive-home",
			Namespace: testNamespace,
			Status:    corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

		dockerPVC := &corev1.PersistentVolumeClaim{
			Name:      workspaceobj.WorkspaceDockerEphemeralClaimName(ws.Name),
			Namespace: testNamespace,
			Status:    corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, dockerPVC, scheme))

		fc := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, homePVC, dockerPVC).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			WithObjects(ws, homePVC, dockerPVC).
			Build()

		r := &WorkspaceReconciler{
			Client:      fc,
			APIReader:   fc,
			Scheme:      scheme,
			RunnerImage: testWarmWakeRunnerImage,
			RCKubeImage: testWarmWakeRCKubeImage,
			Clock:       testingclock.NewFakeClock(now),
			Docker: workspaceobj.DockerConfig{
				RuntimeClass: "kata-clh",
				StorageClass: "local-lvm",
			},
		}

		_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
		require.NoError(t, err)

		err = fc.Get(context.Background(), client.ObjectKeyFromObject(dockerPVC), new(corev1.PersistentVolumeClaim))
		assert.True(t, apierrors.IsNotFound(err), "ephemeral docker PVC must be deleted on suspend when archive is disabled")
	})
}

func TestAsyncArchiveHoldPodDeletionOnBlockRWOWake(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name               string
		volumeMode         corev1.PersistentVolumeMode
		accessMode         corev1.PersistentVolumeAccessMode
		expectImmediatePod bool
	}{
		{
			name:               "BlockRWOCreatesRuntimePodImmediately",
			volumeMode:         corev1.PersistentVolumeBlock,
			accessMode:         corev1.ReadWriteOnce,
			expectImmediatePod: true,
		},
		{
			name:               "FilesystemRWOWaitsSynchronously",
			volumeMode:         corev1.PersistentVolumeFilesystem,
			accessMode:         corev1.ReadWriteOnce,
			expectImmediatePod: false,
		},
		{
			name:               "BlockRWOPWaitsSynchronously",
			volumeMode:         corev1.PersistentVolumeBlock,
			accessMode:         corev1.ReadWriteOncePod,
			expectImmediatePod: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			scheme := newWarmWakeTestScheme(t)
			ws := &workspacesv1alpha1.Workspace{
				Name:       "ws-wake",
				Namespace:  testNamespace,
				UID:        types.UID("uid-ws-wake"),
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Archive: &workspacesv1alpha1.StorageArchiveSpec{Enabled: true},
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: "ws-wake-home",
					StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
						State: workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
					},
				},
			}

			homePVC := &corev1.PersistentVolumeClaim{
				Name:      "ws-wake-home",
				Namespace: testNamespace,
				Spec: corev1.PersistentVolumeClaimSpec{
					AccessModes: []corev1.PersistentVolumeAccessMode{tc.accessMode},
					VolumeMode:  ptr.To(tc.volumeMode),
					Resources: corev1.VolumeResourceRequirements{
						Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
					},
				},
				Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
			}
			require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

			holdPod := &corev1.Pod{
				Name:       storagearchive.HoldPodName(ws),
				Namespace:  testNamespace,
				Finalizers: []string{"test.example.com/hold"},
			}
			require.NoError(t, controllerutil.SetControllerReference(ws, holdPod, scheme))

			fc := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(ws, homePVC).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
				WithObjects(ws, homePVC, holdPod).
				Build()

			r := &WorkspaceReconciler{
				Client:      fc,
				APIReader:   fc,
				Scheme:      scheme,
				RunnerImage: testWarmWakeRunnerImage,
				RCKubeImage: testWarmWakeRCKubeImage,
			}

			res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
			require.NoError(t, err)

			// In all cases, delete must have been requested on the hold Pod.
			gotHold := new(corev1.Pod)
			require.NoError(t, fc.Get(context.Background(), client.ObjectKeyFromObject(holdPod), gotHold))
			assert.False(t, gotHold.DeletionTimestamp.IsZero(), "archive-hold Pod deletion must be triggered")

			runtimePod := new(corev1.Pod)
			podErr := fc.Get(context.Background(), client.ObjectKeyFromObject(ws), runtimePod)

			if tc.expectImmediatePod {
				require.NoError(t, podErr, "Block RWO wake should create runtime Pod in the same Reconcile")
				assert.Zero(t, res.RequeueAfter)
			} else {
				assert.True(t, apierrors.IsNotFound(podErr), "non-Block or RWOP wake must wait for hold Pod removal")
				assert.Equal(t, workspaceDependencyRequeue, res.RequeueAfter)
			}
		})
	}
}

func TestReadyWarmWakeSkipsBlindArchiveCredsSecretDelete(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		archiveState workspacesv1alpha1.WorkspaceStorageArchiveState
		expectDelete bool
	}{
		{
			name:         "WarmSuspendedSkipsDelete",
			archiveState: workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
			expectDelete: false,
		},
		{
			name:         "ActiveSkipsDelete",
			archiveState: workspacesv1alpha1.WorkspaceStorageArchiveStateActive,
			expectDelete: false,
		},
		{
			name:         "RestoringDeletesCredsSecret",
			archiveState: workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
			expectDelete: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			scheme := newWarmWakeTestScheme(t)
			ws := &workspacesv1alpha1.Workspace{
				Name:       "ws-ready",
				Namespace:  testNamespace,
				UID:        types.UID("uid-ws-ready"),
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Archive: &workspacesv1alpha1.StorageArchiveSpec{Enabled: true},
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: "ws-ready-home",
				},
			}

			homePVC := &corev1.PersistentVolumeClaim{
				Name:      "ws-ready-home",
				Namespace: testNamespace,
				Status:    corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
			}
			require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

			secret := &corev1.Secret{Name: storagearchive.CredsSecretName(ws), Namespace: ws.Namespace, UID: "credentials"}
			require.NoError(t, controllerutil.SetControllerReference(ws, secret, scheme))
			baseClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(ws, homePVC).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
				WithObjects(ws, homePVC, secret).
				Build()

			r := &WorkspaceReconciler{
				Client:      baseClient,
				APIReader:   baseClient,
				Scheme:      scheme,
				RunnerImage: testWarmWakeRunnerImage,
				RCKubeImage: testWarmWakeRCKubeImage,
			}

			// First reconcile creates the runtime Pod.
			_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
			require.NoError(t, err)

			// Mark runtime Pod Ready and reset Workspace archive state to tc.archiveState.
			pod := new(corev1.Pod)
			require.NoError(t, baseClient.Get(context.Background(), client.ObjectKeyFromObject(ws), pod))
			pod.Status.Phase = corev1.PodRunning
			pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
			require.NoError(t, baseClient.Status().Update(context.Background(), pod))

			wsLatest := new(workspacesv1alpha1.Workspace)
			require.NoError(t, baseClient.Get(context.Background(), client.ObjectKeyFromObject(ws), wsLatest))
			wsLatest.Status.StorageArchive = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{State: tc.archiveState}
			require.NoError(t, baseClient.Status().Update(context.Background(), wsLatest))

			_, err = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
			require.NoError(t, err)

			err = baseClient.Get(t.Context(), client.ObjectKeyFromObject(secret), new(corev1.Secret))
			if tc.expectDelete {
				assert.True(t, apierrors.IsNotFound(err), "Restoring transition must delete the archive credentials Secret")
			} else {
				require.NoError(t, err, "warm wake must leave the credentials Secret alone")
			}
		})
	}
}

func TestEnsureWorkspaceAccessSkipsRedundantSSAWhenUnchanged(t *testing.T) {
	t.Parallel()

	scheme := newWarmWakeTestScheme(t)
	applyCalls := 0

	fc := fake.NewClientBuilder().
		WithScheme(scheme).
		WithInterceptorFuncs(interceptor.Funcs{
			Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
				applyCalls++
				return c.Apply(ctx, obj, opts...)
			},
		}).
		Build()

	store := workspacemodel.WorkspaceAccessStore{Client: fc}
	// First call creates SA, Role, RoleBinding (3 SSA calls).
	require.NoError(t, store.ApplyServiceAccount(t.Context(), testNamespace))
	require.NoError(t, store.ApplyRole(t.Context(), testNamespace))
	require.NoError(t, store.ApplyRoleBinding(t.Context(), testNamespace))
	assert.Equal(t, 3, applyCalls)

	// Second call finds matching objects in cache and issues 0 SSA calls.
	applyCalls = 0

	require.NoError(t, store.ApplyServiceAccount(t.Context(), testNamespace))
	require.NoError(t, store.ApplyRole(t.Context(), testNamespace))
	require.NoError(t, store.ApplyRoleBinding(t.Context(), testNamespace))
	assert.Zero(t, applyCalls, "unchanged SA/Role/RoleBinding should not trigger SSA writes")
}

type warmClaimFixture struct {
	kube      client.WithWatch
	pool      *workspacesv1alpha1.WorkspaceWarmPool
	ws        *workspacesv1alpha1.Workspace
	kubeImage string
	docker    workspaceobj.DockerConfig
	pods      []corev1.Pod
}

func newWarmClaimFixture(t *testing.T, replicas int32) warmClaimFixture {
	t.Helper()
	check := require.New(t)
	pool := &workspacesv1alpha1.WorkspaceWarmPool{
		Name:      "warm",
		Namespace: testNamespace,
		UID:       "pool-uid",
		Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
			Replicas: replicas,
			Image:    testRunnerImage,
			Storage:  workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
		},
	}
	ws := &workspacesv1alpha1.Workspace{
		Name:       "warm-client",
		Namespace:  testNamespace,
		UID:        "first-uid",
		Finalizers: []string{workspaceFinalizer},
		Spec: workspacesv1alpha1.WorkspaceSpec{
			Image:       testRunnerImage,
			WarmPoolRef: &workspacesv1alpha1.LocalReference{Name: pool.Name},
			Storage:     pool.Spec.Storage.DeepCopy(),
		},
	}
	kube := k8stest.NewFakeClientBuilder(t, pool, ws).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if obj.GetUID() == "" {
					obj.SetUID(types.UID("created-" + obj.GetName()))
				}

				return c.Create(ctx, obj, opts...)
			},
		}).
		WithStatusSubresource(pool).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
		Build()
	poolController := WorkspaceWarmPoolReconciler{
		Client:      kube,
		APIReader:   kube,
		Scheme:      kube.Scheme(),
		RunnerImage: testRunnerImage,
		RCKubeImage: testRCKubeImage,
	}
	_, err := poolController.Reconcile(t.Context(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(pool)})
	check.NoError(err)

	pods := new(corev1.PodList)
	check.NoError(kube.List(t.Context(), pods, client.InNamespace(testNamespace)))
	check.Len(pods.Items, int(replicas))

	for i := range pods.Items {
		pod := &pods.Items[i]
		pod.Status.Phase = corev1.PodRunning
		pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		check.NoError(kube.Status().Update(t.Context(), pod))
	}

	return warmClaimFixture{
		kube:      kube,
		ws:        ws,
		pool:      pool,
		pods:      pods.Items,
		kubeImage: testRCKubeImage,
	}
}

// reconcileWarmClaim observes whether reconciliation published a warm Pod.
// A cold fallback may provision its own Home in this same pass.
func reconcileWarmClaim(ctx context.Context, r *WorkspaceReconciler, ws *workspacesv1alpha1.Workspace) (bool, error) {
	key := client.ObjectKeyFromObject(ws)
	_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
	if err != nil {
		return false, err
	}

	current := new(workspacesv1alpha1.Workspace)
	err = r.APIReader.Get(ctx, key, current)
	if err != nil || current.Status.RuntimePodName == "" {
		return false, err
	}

	pod := new(corev1.Pod)
	err = r.APIReader.Get(ctx, client.ObjectKey{Namespace: ws.Namespace, Name: current.Status.RuntimePodName}, pod)
	if err != nil {
		return false, err
	}

	return metav1.IsControlledBy(pod, ws) && pod.Labels[workspaceobj.WarmPoolStateLabel] == workspaceobj.WarmPoolStateClaimed, nil
}

func (f warmClaimFixture) reconciler(writer client.Client) *WorkspaceReconciler {
	return &WorkspaceReconciler{
		Client:      writer,
		APIReader:   f.kube,
		Scheme:      f.kube.Scheme(),
		RunnerImage: testRunnerImage,
		RCKubeImage: f.kubeImage,
		Docker:      f.docker,
	}
}

func TestWarmPoolFallback(t *testing.T) {
	t.Parallel()

	t.Run("empty pool provisions a new home", func(t *testing.T) {
		t.Parallel()
		f := newWarmClaimFixture(t, 0)
		ctx := t.Context()
		check := require.New(t)
		key := client.ObjectKeyFromObject(f.ws)
		_, err := f.reconciler(f.kube).Reconcile(ctx, reconcile.Request{NamespacedName: key})
		check.NoError(err)
		check.NoError(f.kube.Get(ctx, key, f.ws))
		check.NotEmpty(f.ws.Status.HomeVolumeClaimName)

		home := new(corev1.PersistentVolumeClaim)
		check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: f.ws.Status.HomeVolumeClaimName}, home))
		assert.True(t, metav1.IsControlledBy(home, f.ws))
	})

	for _, tc := range []struct {
		name   string
		change func(*testing.T, *warmClaimFixture)
	}{
		{
			name: "pod is running but not ready",
			change: func(t *testing.T, f *warmClaimFixture) {
				t.Helper()

				pod := &f.pods[0]
				pod.Status.Conditions[0].Status = corev1.ConditionFalse
				require.NoError(t, f.kube.Status().Update(t.Context(), pod))
			},
		},
		{
			name: "ready pod is being deleted",
			change: func(t *testing.T, f *warmClaimFixture) {
				t.Helper()

				pod := &f.pods[0]
				pod.Finalizers = []string{"example.com/hold"}
				require.NoError(t, f.kube.Update(t.Context(), pod))
				require.NoError(t, f.kube.Delete(t.Context(), pod))
			},
		},
		{
			// ROOT CAUSE:
			// Comparing class names alone missed label-selected placement
			// requirements on Workspaces sharing a class with the pool.
			name: "same class but a different RuntimeDefinition placement",
			change: func(t *testing.T, f *warmClaimFixture) {
				t.Helper()

				f.ws.Labels = map[string]string{"tier": "scheduled"}

				def := configsv1alpha1.RuntimeDefinition{
					Name: "scheduled-runtime",
					Spec: configsv1alpha1.RuntimeDefinitionSpec{
						Match: configsv1alpha1.RuntimeDefinitionMatch{Labels: map[string]string{"tier": "scheduled"}},
						Pod:   &runtimedef.PodRequirements{NodeSelector: map[string]string{"storage": "ssd"}},
					},
				}
				require.NoError(t, f.kube.Create(t.Context(), &def))
			},
		},
		{
			name: "different injected rc-kube image",
			change: func(_ *testing.T, f *warmClaimFixture) {
				f.kubeImage = "example.com/rc-kube:v2"
			},
		},
		{
			name: "missing compatibility fingerprint",
			change: func(t *testing.T, f *warmClaimFixture) {
				t.Helper()

				pod := &f.pods[0]
				pod.Annotations = nil
				require.NoError(t, f.kube.Update(t.Context(), pod))
			},
		},
		{
			name:   "pod image differs",
			change: func(_ *testing.T, f *warmClaimFixture) { f.ws.Spec.Image = "example.com/other:v2" },
		},
		{
			name: "workspace requires a Docker sidecar",
			change: func(t *testing.T, f *warmClaimFixture) {
				t.Helper()

				f.ws.Spec.Docker = &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true}
				f.docker.AllowUnsafeDefaultRuntime = true
			},
		},
		{
			name: "workspace needs a data plane identity",
			change: func(_ *testing.T, f *warmClaimFixture) {
				f.ws.Spec.DataPlane = &workspacesv1alpha1.WorkspaceDataPlaneSpec{Enabled: true}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newWarmClaimFixture(t, 1)
			ctx := t.Context()
			check := require.New(t)
			verify := assert.New(t)
			tc.change(t, &f)
			check.NoError(f.kube.Update(ctx, f.ws))

			pod := &f.pods[0]
			claimed, err := reconcileWarmClaim(ctx, f.reconciler(f.kube), f.ws)
			check.NoError(err)
			verify.False(claimed)
			check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(pod), pod))
			verify.True(metav1.IsControlledBy(pod, f.pool))
			verify.Equal(workspaceobj.WarmPoolStateAvailable, pod.Labels[workspaceobj.WarmPoolStateLabel])

			home := new(corev1.PersistentVolumeClaim)
			check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(pod)}, home))
			verify.True(metav1.IsControlledBy(home, f.pool))
		})
	}
}

func TestWarmPoolClaimRecovery(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name           string
		failHomeUpdate bool
	}{
		{name: "status retry keeps the original pod and home"},
		{name: "retry finishes a failed home transfer", failHomeUpdate: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			check := require.New(t)
			verify := assert.New(t)
			f := newWarmClaimFixture(t, 2)
			failure := errors.New("injected write failure")
			writer := interceptor.NewClient(f.kube, interceptor.Funcs{
				Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
					if _, ok := obj.(*corev1.PersistentVolumeClaim); ok && tc.failHomeUpdate {
						return failure
					}

					return c.Update(ctx, obj, opts...)
				},
				SubResourceUpdate: func(_ context.Context, _ client.Client, sub string, obj client.Object, _ ...client.SubResourceUpdateOption) error {
					check.False(tc.failHomeUpdate, "status must wait for home adoption")

					check.Equal(statusSubresource, sub)
					check.IsType(f.ws, obj)

					return failure
				},
			})
			claimed, err := reconcileWarmClaim(ctx, f.reconciler(writer), f.ws)
			check.ErrorIs(err, failure)
			verify.False(claimed)

			key := client.ObjectKeyFromObject(f.ws)
			check.NoError(f.kube.Get(ctx, key, f.ws))
			check.Empty(f.ws.Status.RuntimePodName)
			check.Empty(f.ws.Status.HomeVolumeClaimName)

			pods := new(corev1.PodList)
			selector := client.MatchingLabels{workspaceobj.WarmPoolStateLabel: workspaceobj.WarmPoolStateClaimed}
			check.NoError(f.kube.List(ctx, pods, selector))
			check.Len(pods.Items, 1)
			first := pods.Items[0]
			check.True(metav1.IsControlledBy(&first, f.ws))

			home := new(corev1.PersistentVolumeClaim)
			homeKey := client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(&first)}
			check.NoError(f.kube.Get(ctx, homeKey, home))

			if tc.failHomeUpdate {
				check.True(metav1.IsControlledBy(home, f.pool))
			} else {
				check.True(metav1.IsControlledBy(home, f.ws))
			}

			// A fresh reconciler has only the persisted ownership to recover from.
			// A new default must not disqualify a Pod already adopted on the first pass.
			f.ws.Spec.Storage.StorageClassName = "new-default"
			check.NoError(f.kube.Update(ctx, f.ws))
			claimed, err = reconcileWarmClaim(ctx, f.reconciler(f.kube), f.ws)
			check.NoError(err)
			check.True(claimed)
			check.NoError(f.kube.Get(ctx, key, f.ws))
			verify.Equal(first.Name, f.ws.Status.RuntimePodName)
			verify.Equal(home.Name, f.ws.Status.HomeVolumeClaimName)
			verify.Equal(testRunnerImage, f.ws.Status.RuntimeImage)
			check.NoError(f.kube.Get(ctx, homeKey, home))
			verify.True(metav1.IsControlledBy(home, f.ws))
			verify.Equal(workspaceobj.WarmPoolStateClaimed, home.Labels[workspaceobj.WarmPoolStateLabel])

			// Check the original spare by name so deletion cannot pass a claimed-count check.
			for i := range f.pods {
				spare := &f.pods[i]
				if spare.Name == first.Name {
					continue
				}

				spareHome := workspaceobj.PodHomeClaimName(spare)
				check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(spare), spare))
				verify.True(metav1.IsControlledBy(spare, f.pool))
				verify.Equal(workspaceobj.WarmPoolStateAvailable, spare.Labels[workspaceobj.WarmPoolStateLabel])
				verify.Equal(spareHome, workspaceobj.PodHomeClaimName(spare))
				verify.True(conditions.IsPodReady(spare))
				verify.Nil(spare.DeletionTimestamp)

				pvc := new(corev1.PersistentVolumeClaim)
				check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: spareHome}, pvc))
				verify.True(metav1.IsControlledBy(pvc, f.pool))
				verify.Equal(workspaceobj.WarmPoolStateAvailable, pvc.Labels[workspaceobj.WarmPoolStateLabel])
				verify.Nil(pvc.DeletionTimestamp)
			}
		})
	}
}

func TestWarmPoolClaimConflict(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		replicas int32
	}{
		{name: "a competing workspace wins the last pod", replicas: 1},
		{name: "a conflict leaves another pod available to claim", replicas: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			check := require.New(t)
			verify := assert.New(t)
			f := newWarmClaimFixture(t, tc.replicas)
			winner := f.ws.DeepCopy()
			winner.Name = "contender"
			winner.UID = "second-uid"
			winner.ResourceVersion = ""
			check.NoError(f.kube.Create(ctx, winner))

			// Interleave the other claim between listing the pod and writing its resource version.
			var (
				staleWrite error
				contested  string
			)

			// Give the contender only the selected pod, independent of list order.
			other := f.reconciler(f.kube)
			other.APIReader = interceptor.NewClient(f.kube, interceptor.Funcs{
				List: func(ctx context.Context, reader client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
					err := reader.List(ctx, list, opts...)
					if err != nil {
						return err
					}

					if pods, ok := list.(*corev1.PodList); ok {
						pods.Items = slices.DeleteFunc(pods.Items, func(p corev1.Pod) bool {
							return p.Name != contested
						})
					}

					return nil
				},
			})

			writer := interceptor.NewClient(f.kube, interceptor.Funcs{
				Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
					if pod, ok := obj.(*corev1.Pod); ok && contested == "" {
						contested = pod.Name
						claimed, err := reconcileWarmClaim(ctx, other, winner)
						check.NoError(err)
						check.True(claimed)

						staleWrite = c.Update(ctx, obj, opts...)

						return staleWrite
					}

					return c.Update(ctx, obj, opts...)
				},
			})
			claimed, err := reconcileWarmClaim(ctx, f.reconciler(writer), f.ws)
			check.NoError(err)
			check.True(apierrors.IsConflict(staleWrite), "both workspaces must have selected the same pod")
			check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(f.ws), f.ws))
			check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(winner), winner))
			verify.Equal(contested, winner.Status.RuntimePodName)

			if tc.replicas == 1 {
				verify.False(claimed)
				verify.Empty(f.ws.Status.RuntimePodName)
				verify.NotEqual(winner.Status.HomeVolumeClaimName, f.ws.Status.HomeVolumeClaimName)
			} else {
				verify.True(claimed)
				verify.NotEqual(winner.Status.HomeVolumeClaimName, f.ws.Status.HomeVolumeClaimName)
			}

			for i := range f.pods {
				pod := &f.pods[i]

				owner := f.ws
				if pod.Name == contested {
					owner = winner
				}

				check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(pod), pod))
				verify.True(metav1.IsControlledBy(pod, owner))
				verify.Equal(pod.Name, owner.Status.RuntimePodName)

				home := new(corev1.PersistentVolumeClaim)
				check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(pod)}, home))
				verify.True(metav1.IsControlledBy(home, owner))
				verify.Equal(home.Name, owner.Status.HomeVolumeClaimName)
			}
		})
	}
}

// ROOT CAUSE:
//
// Warm claims checked the Home volume mode but ignored the StorageClass
// selected for cold provisioning. An available Pod could therefore change
// the class a Workspace received. Check the actual PVC before adopting the Pod.
func TestWarmPoolStorageClass(t *testing.T) {
	t.Parallel()

	const (
		bulk = "bulk"
		fast = "fast"
	)
	for _, tc := range []struct {
		name           string
		explicit       string
		managerDefault string
		warmClass      string
		wantClass      string
		wantWarm       bool
	}{
		{name: "explicit class rejects a different home", explicit: fast, warmClass: bulk, wantClass: fast},
		{name: "manager default rejects a different home", managerDefault: fast, warmClass: bulk, wantClass: fast},
		{name: "a required class rejects an unclassified home", explicit: fast, wantClass: fast},
		{name: "explicit class overrides the manager default", explicit: bulk, managerDefault: fast, warmClass: bulk, wantClass: bulk, wantWarm: true},
		{name: "manager default accepts a matching home", managerDefault: fast, warmClass: fast, wantClass: fast, wantWarm: true},
		{name: "an unspecified class accepts the pool home", warmClass: bulk, wantClass: bulk, wantWarm: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			check := require.New(t)
			verify := assert.New(t)
			f := newWarmClaimFixture(t, 1)
			r := f.reconciler(f.kube)

			if tc.managerDefault != "" {
				cfg := []byte(`apiVersion: config.rc.ayaka.io/v1alpha1
defaults:
  workspace:
    storage:
      storageClassName: ` + tc.managerDefault)
				store, err := managerconfig.NewStore(managerconfig.ManagerConfig{
					Runtime: managerconfig.RuntimeConfig{
						RCKubeImage:       testRCKubeImage,
						PodLevelResources: new(false),
					},
				}, cfg, "rv-1")
				check.NoError(err)

				r.Config = store
			}

			pod := &f.pods[0]
			warmKey := client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(pod)}
			warm := new(corev1.PersistentVolumeClaim)
			check.NoError(f.kube.Get(ctx, warmKey, warm))
			// Simulate a class assigned at provisioning, absent from the pool template.
			if tc.warmClass != "" {
				warm.Spec.StorageClassName = &tc.warmClass
				check.NoError(f.kube.Update(ctx, warm))
			}

			key := client.ObjectKeyFromObject(f.ws)
			check.NoError(f.kube.Get(ctx, key, f.ws))
			f.ws.Spec.Storage.StorageClassName = tc.explicit
			check.NoError(f.kube.Update(ctx, f.ws))
			_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			check.NoError(err)
			check.NoError(f.kube.Get(ctx, key, f.ws))
			check.NotEmpty(f.ws.Status.HomeVolumeClaimName)

			home := new(corev1.PersistentVolumeClaim)
			check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: f.ws.Status.HomeVolumeClaimName}, home))
			verify.Equal(&tc.wantClass, home.Spec.StorageClassName)
			verify.True(metav1.IsControlledBy(home, f.ws))
			check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(pod), pod))

			if tc.wantWarm {
				verify.Equal(pod.Name, f.ws.Status.RuntimePodName)
				verify.Equal(warm.Name, home.Name)
				verify.True(metav1.IsControlledBy(pod, f.ws))

				return
			}

			verify.NotEqual(warm.Name, home.Name)
			verify.True(metav1.IsControlledBy(pod, f.pool))
			verify.Equal(workspaceobj.WarmPoolStateAvailable, pod.Labels[workspaceobj.WarmPoolStateLabel])
			check.NoError(f.kube.Get(ctx, warmKey, warm))
			verify.True(metav1.IsControlledBy(warm, f.pool))
			verify.Equal(workspaceobj.WarmPoolStateAvailable, warm.Labels[workspaceobj.WarmPoolStateLabel])
		})
	}
}

func TestWarmPoolHomeSelection(t *testing.T) {
	t.Parallel()

	const requiredClass = "fast"

	// ROOT CAUSE:
	//
	// Finalization fetched the matching Home again after Pod adoption.
	// Reuse the checked PVC and let its resource version guard the update.
	t.Run("skips an incompatible home and claims the next pod", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		check := require.New(t)
		f := newWarmClaimFixture(t, 2)
		f.ws.Spec.Storage.StorageClassName = requiredClass
		check.NoError(f.kube.Update(ctx, f.ws))
		first, second := &f.pods[0], &f.pods[1]
		home := new(corev1.PersistentVolumeClaim)
		check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(second)}, home))
		home.Spec.StorageClassName = &f.ws.Spec.Storage.StorageClassName
		check.NoError(f.kube.Update(ctx, home))

		// Present the incompatible Pod first regardless of the API's list order.
		var homeReads []string

		r := f.reconciler(f.kube)
		r.APIReader = interceptor.NewClient(f.kube, interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*corev1.PersistentVolumeClaim); ok && (key.Name == workspaceobj.PodHomeClaimName(first) || key.Name == home.Name) {
					homeReads = append(homeReads, key.Name)
				}

				return c.Get(ctx, key, obj, opts...)
			},
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				err := c.List(ctx, list, opts...)
				if err != nil {
					return err
				}

				if pods, ok := list.(*corev1.PodList); ok && len(pods.Items) == 2 && pods.Items[0].Name != first.Name {
					slices.Reverse(pods.Items)
				}

				return nil
			},
		})

		claimed, err := reconcileWarmClaim(ctx, r, f.ws)
		check.NoError(err)
		check.True(claimed)
		assert.Equal(t, []string{workspaceobj.PodHomeClaimName(first), home.Name}, homeReads)
		check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(f.ws), f.ws))
		assert.Equal(t, second.Name, f.ws.Status.RuntimePodName)
		assert.Equal(t, home.Name, f.ws.Status.HomeVolumeClaimName)
		check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(first), first))
		assert.True(t, metav1.IsControlledBy(first, f.pool))
	})

	for _, tc := range []struct {
		name        string
		terminating bool
	}{
		{name: "a missing home leaves the pod in the pool"},
		{name: "a terminating home cannot be claimed even if the class matches", terminating: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			check := require.New(t)
			f := newWarmClaimFixture(t, 1)
			f.ws.Spec.Storage.StorageClassName = requiredClass
			check.NoError(f.kube.Update(ctx, f.ws))
			pod := &f.pods[0]
			home := new(corev1.PersistentVolumeClaim)
			check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(pod)}, home))

			if tc.terminating {
				home.Spec.StorageClassName = &f.ws.Spec.Storage.StorageClassName
				home.Finalizers = []string{"example.com/hold-home"}
				check.NoError(f.kube.Update(ctx, home))
			}

			check.NoError(f.kube.Delete(ctx, home))

			claimed, err := reconcileWarmClaim(ctx, f.reconciler(f.kube), f.ws)
			check.NoError(err)
			assert.False(t, claimed)
			check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(pod), pod))
			assert.True(t, metav1.IsControlledBy(pod, f.pool))
		})
	}

	t.Run("a home read error stops the claim before pod adoption", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		check := require.New(t)
		f := newWarmClaimFixture(t, 1)
		f.ws.Spec.Storage.StorageClassName = requiredClass
		check.NoError(f.kube.Update(ctx, f.ws))
		pod := &f.pods[0]
		failure := errors.New("home lookup failed")
		r := f.reconciler(f.kube)
		r.APIReader = interceptor.NewClient(f.kube, interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if key.Name == workspaceobj.PodHomeClaimName(pod) {
					return failure
				}

				return c.Get(ctx, key, obj, opts...)
			},
		})

		claimed, err := reconcileWarmClaim(ctx, r, f.ws)
		check.ErrorIs(err, failure)
		assert.False(t, claimed)
		check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(pod), pod))
		assert.True(t, metav1.IsControlledBy(pod, f.pool))
	})
}

func TestWarmPoolHomeConflict(t *testing.T) {
	t.Parallel()

	t.Run("retry reads the current home of the adopted pod", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		check := require.New(t)
		f := newWarmClaimFixture(t, 1)
		f.ws.Spec.Storage.StorageClassName = "fast"
		check.NoError(f.kube.Update(ctx, f.ws))

		home := new(corev1.PersistentVolumeClaim)
		key := client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(&f.pods[0])}
		check.NoError(f.kube.Get(ctx, key, home))
		home.Spec.StorageClassName = &f.ws.Spec.Storage.StorageClassName
		check.NoError(f.kube.Update(ctx, home))

		const concurrentValue = "updated"

		// Another writer changes the PVC between class validation and adoption.
		writer := interceptor.NewClient(f.kube, interceptor.Funcs{
			Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				if _, ok := obj.(*corev1.Pod); ok {
					home.Labels["other-writer"] = concurrentValue
					check.NoError(c.Update(ctx, home))
				}

				return c.Update(ctx, obj, opts...)
			},
		})
		claimed, err := reconcileWarmClaim(ctx, f.reconciler(writer), f.ws)
		check.True(apierrors.IsConflict(err), "expected a PVC conflict, got %v", err)
		check.False(claimed)

		claimed, err = reconcileWarmClaim(ctx, f.reconciler(f.kube), f.ws)
		check.NoError(err)
		check.True(claimed)
		check.NoError(f.kube.Get(ctx, key, home))
		assert.True(t, metav1.IsControlledBy(home, f.ws))
		assert.Equal(t, concurrentValue, home.Labels["other-writer"])
	})
}

// ROOT CAUSE:
// Checking only the Pod mount shape allowed a mismatched PVC to be adopted
// when no storage class was requested. Check the live Home before adoption (#526).
func TestWarmHomeMode(t *testing.T) {
	t.Parallel()

	f := newWarmClaimFixture(t, 1)
	pod := &f.pods[0]
	home := new(corev1.PersistentVolumeClaim)
	key := client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(pod)}
	require.NoError(t, f.kube.Get(t.Context(), key, home))
	home.Spec.VolumeMode = new(corev1.PersistentVolumeBlock)
	require.NoError(t, f.kube.Update(t.Context(), home))

	claimed, err := reconcileWarmClaim(t.Context(), f.reconciler(f.kube), f.ws)
	require.NoError(t, err)
	assert.False(t, claimed)
	require.NoError(t, f.kube.Get(t.Context(), client.ObjectKeyFromObject(pod), pod))
	assert.True(t, metav1.IsControlledBy(pod, f.pool))
}

// ROOT CAUSE:
//
// After adopting a Pod the retry used only its volume names and overwrote
// the controller of a replacement PVC. Carry the checked identities across
// the Pod update and verify them again before completing each transfer.
func TestWarmAdoption(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		losePod    bool
		losePVC    bool
		legacy     bool
		removePool bool
	}{
		{name: "lost Pod update", losePod: true},
		// ROOT CAUSE:
		//
		// Rechecking eligibility before looking up an adopted Pod let an edit
		// to warmPoolRef start a second runtime after a lost update response.
		// Recover ownership first and check eligibility only for new claims.
		{name: "lost Pod update followed by removal of the pool reference", losePod: true, removePool: true},
		{name: "lost Home update", losePVC: true},
		{name: "lost Workspace status"},
		{name: "legacy Pod adoption", losePod: true, legacy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			check := require.New(t)
			ctx := t.Context()
			f := newWarmClaimFixture(t, 2)
			lost := errors.New("lost update response")
			writer := interceptor.NewClient(f.kube, interceptor.Funcs{
				Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
					err := c.Update(ctx, obj, opts...)
					if err != nil {
						return err
					}

					switch obj.(type) {
					case *corev1.Pod:
						if tc.losePod {
							return lost
						}
					case *corev1.PersistentVolumeClaim:
						if tc.losePVC {
							return lost
						}
					}

					return nil
				},
				SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
					err := c.SubResource(sub).Update(ctx, obj, opts...)
					if err != nil {
						return err
					}
					if ws, ok := obj.(*workspacesv1alpha1.Workspace); ok && ws.Status.RuntimePodName != "" {
						return lost
					}

					return nil
				},
			})
			req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.ws)}
			_, err := f.reconciler(writer).Reconcile(ctx, req)
			check.ErrorIs(err, lost)

			pods := new(corev1.PodList)
			selector := client.MatchingLabels{workspaceobj.WarmPoolStateLabel: workspaceobj.WarmPoolStateClaimed}
			check.NoError(f.kube.List(ctx, pods, selector))
			check.Len(pods.Items, 1)
			first := pods.Items[0].DeepCopy()
			check.NotEmpty(first.UID)
			if tc.removePool {
				check.NoError(f.kube.Get(ctx, req.NamespacedName, f.ws))
				f.ws.Spec.WarmPoolRef = nil
				check.NoError(f.kube.Update(ctx, f.ws))
			}
			if tc.legacy {
				delete(first.Annotations, workspaceobj.WarmPodUIDAnnotation)
				delete(first.Annotations, workspaceobj.WarmHomeUIDAnnotation)
				check.NoError(f.kube.Update(ctx, first))
			}

			key := client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(first)}
			home := new(corev1.PersistentVolumeClaim)
			check.NoError(f.kube.Get(ctx, key, home))
			uid := home.UID
			check.NotEmpty(uid)

			_, err = f.reconciler(f.kube).Reconcile(ctx, req)
			check.NoError(err)
			check.NoError(f.kube.Get(ctx, req.NamespacedName, f.ws))
			check.Equal(first.Name, f.ws.Status.RuntimePodName)
			check.Equal(home.Name, f.ws.Status.HomeVolumeClaimName)
			check.Equal(testRunnerImage, f.ws.Status.RuntimeImage)
			check.NoError(f.kube.Get(ctx, key, home))
			check.Equal(uid, home.UID)
			check.True(metav1.IsControlledBy(home, f.ws))
			check.NoError(f.kube.List(ctx, pods, selector))
			check.Len(pods.Items, 1)
			check.Equal(first.UID, pods.Items[0].UID)
			check.True(metav1.IsControlledBy(&pods.Items[0], f.ws))
			check.NoError(f.kube.List(ctx, pods))
			check.Len(pods.Items, 2)
		})
	}

	t.Run("does not transfer a same-name replacement after losing the Pod update response", func(t *testing.T) {
		t.Parallel()
		check := require.New(t)
		ctx := t.Context()
		f := newWarmClaimFixture(t, 2)
		lost := errors.New("lost adoption response")
		writer := interceptor.NewClient(f.kube, interceptor.Funcs{
			Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				err := c.Update(ctx, obj, opts...)
				if _, ok := obj.(*corev1.Pod); ok && err == nil {
					return lost
				}

				return err
			},
		})
		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.ws)}
		_, err := f.reconciler(writer).Reconcile(ctx, req)
		check.ErrorIs(err, lost)

		pods := new(corev1.PodList)
		check.NoError(f.kube.List(ctx, pods, client.MatchingLabels{workspaceobj.WarmPoolStateLabel: workspaceobj.WarmPoolStateClaimed}))
		check.Len(pods.Items, 1)
		key := client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(&pods.Items[0])}
		home := new(corev1.PersistentVolumeClaim)
		check.NoError(f.kube.Get(ctx, key, home))
		check.NoError(f.kube.Delete(ctx, home))
		home.ResourceVersion = ""
		home.UID = testReplacementUID
		check.NoError(f.kube.Create(ctx, home))
		_, err = f.reconciler(f.kube).Reconcile(ctx, req)
		check.ErrorContains(err, "identity")
		check.NoError(f.kube.Get(ctx, key, home))
		check.True(metav1.IsControlledBy(home, f.pool))
		check.NoError(f.kube.Get(ctx, req.NamespacedName, f.ws))
		check.Empty(f.ws.Status.HomeVolumeClaimName)
	})
}
func plannedWarmWorkspace(t *testing.T, ws *workspacesv1alpha1.Workspace, platform rcplatform.Runtime, image string, cfg workspaceobj.ReconciledManagerConfig) *workspaceobj.RuntimePlan {
	t.Helper()

	res := &workspaceobj.RuntimePlan{
		Runtime:       platform,
		Image:         image,
		ManagerConfig: cfg,
	}
	if ws.Spec.Storage != nil {
		res.Storage = *ws.Spec.Storage.DeepCopy()
	}

	res.HomeVolume.Requested = cfg.HomeVolumeMode()
	plan, rejection := cfg.PlanRuntimeDefinitionForWorkspace(ws, res, nil)
	require.Nil(t, rejection)

	res.RuntimeDef = plan

	res.Storage.VolumeMode = new(plan.HomeVolume.Effective)

	return res
}
