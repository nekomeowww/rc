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

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/storagearchive"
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
			Namespace: testNamespace,
			Status:    corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

		dockerPVC := &corev1.PersistentVolumeClaim{
			Name:      workspaceDockerEphemeralClaimName(ws.Name),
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
			Docker: DockerConfig{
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
			Name:      workspaceDockerEphemeralClaimName(ws.Name),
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
			Docker: DockerConfig{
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

			secretDeletes := 0
			baseClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(ws, homePVC).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
				WithObjects(ws, homePVC).
				WithInterceptorFuncs(interceptor.Funcs{
					Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
						if _, ok := obj.(*corev1.Secret); ok && obj.GetName() == storagearchive.CredsSecretName(ws) {
							secretDeletes++
						}

						return c.Delete(ctx, obj, opts...)
					},
				}).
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

			secretDeletes = 0
			_, err = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
			require.NoError(t, err)

			if tc.expectDelete {
				assert.Equal(t, 1, secretDeletes, "Restoring transition must delete archive creds Secret")
			} else {
				assert.Zero(t, secretDeletes, "warm wake should not fire blind DELETE on archive creds Secret")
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

	// First call creates SA, Role, RoleBinding (3 SSA calls).
	require.NoError(t, ensureWorkspaceAccess(context.Background(), fc, testNamespace))
	assert.Equal(t, 3, applyCalls)

	// Second call finds matching objects in cache and issues 0 SSA calls.
	applyCalls = 0

	require.NoError(t, ensureWorkspaceAccess(context.Background(), fc, testNamespace))
	assert.Zero(t, applyCalls, "unchanged SA/Role/RoleBinding should not trigger SSA writes")
}
