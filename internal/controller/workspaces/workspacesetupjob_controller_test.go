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
	"strings"
	"testing"
	"time"

	"github.com/nekomeowww/rc/envbuild/pkg/report"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
)

const testOptedInPushSecret = "opted-in-push"

// testJobNameLabel is the label the Job controller puts on a Job's Pods.
const testJobNameLabel = "job-name"

const testValidEnvSpecJSON = `{"schemaVersion":"envspec/v1","platform":{"os":"linux","arch":"amd64"},"base":{"image":"registry.example.com/base:latest"}}`

func TestWorkspaceSetupJobReconciler(t *testing.T) {
	t.Parallel()

	t.Run("fails a job whose push secret is not opted in", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newSetupTestScheme(t)

		unlabeledSecret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "unlabeled-push",
				Namespace: testNamespace,
			},
			Type: corev1.SecretTypeDockerConfigJson,
			Data: map[string][]byte{
				corev1.DockerConfigJsonKey: []byte(`{"auths":{}}`),
			},
		}
		setupJob := &workspacesv1alpha1.WorkspaceSetupJob{
			ObjectMeta: metav1.ObjectMeta{
				Name:       "build-secret-check",
				Namespace:  testNamespace,
				UID:        types.UID("uid-secret-check"),
				Generation: 1,
			},
			Spec: workspacesv1alpha1.WorkspaceSetupJobSpec{
				EnvSpecJSON: testValidEnvSpecJSON,
				Output: workspacesv1alpha1.WorkspaceSetupJobOutput{
					EnvRepository: testEnvRepository,
					PushSecretRef: "unlabeled-push",
				},
			},
		}

		c := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(&workspacesv1alpha1.WorkspaceSetupJob{}).
			WithObjects(unlabeledSecret, setupJob).
			Build()

		reconciler := &WorkspaceSetupJobReconciler{
			Client:                   c,
			Scheme:                   scheme,
			EnvBuildImage:            testEnvBuildImage,
			AllowDefaultSetupRuntime: true,
		}

		_, err := reconciler.Reconcile(ctx, ctrl.Request{
			NamespacedName: types.NamespacedName{
				Namespace: testNamespace,
				Name:      setupJob.Name,
			},
		})
		require.NoError(t, err)

		var updated workspacesv1alpha1.WorkspaceSetupJob
		require.NoError(t, c.Get(ctx, types.NamespacedName{
			Namespace: testNamespace,
			Name:      setupJob.Name,
		}, &updated))
		assert.Equal(t, workspacesv1alpha1.WorkspaceSetupJobPhaseFailed, updated.Status.Phase)
		assert.Equal(t, ReasonSetupJobSecretNotOptedIn, updated.Status.Reason)

		// No batch/v1 Job should have been created.
		var jobs batchv1.JobList
		require.NoError(t, c.List(ctx, &jobs))
		assert.Empty(t, jobs.Items)
	})

	t.Run("builds the Job and publishes setups from its result", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newSetupTestScheme(t)
		now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

		pushSecret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      testOptedInPushSecret,
				Namespace: testNamespace,
				Labels: map[string]string{
					workspacesv1alpha1.BuildSecretOptInLabel: workspacesv1alpha1.BuildSecretOptInValue,
				},
			},
			Type: corev1.SecretTypeDockerConfigJson,
			Data: map[string][]byte{
				corev1.DockerConfigJsonKey: []byte(`{"auths":{}}`),
			},
		}
		setupJob := &workspacesv1alpha1.WorkspaceSetupJob{
			ObjectMeta: metav1.ObjectMeta{
				Name:       "build-publish",
				Namespace:  testNamespace,
				UID:        types.UID("uid-build-publish"),
				Generation: 1,
			},
			Spec: workspacesv1alpha1.WorkspaceSetupJobSpec{
				EnvSpecJSON: testValidEnvSpecJSON,
				Output: workspacesv1alpha1.WorkspaceSetupJobOutput{
					EnvRepository: testEnvRepository,
					PushSecretRef: testOptedInPushSecret,
				},
				PublishSetups: true,
			},
		}

		c := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(&workspacesv1alpha1.WorkspaceSetupJob{}, &workspacesv1alpha1.WorkspaceSetup{}, &batchv1.Job{}).
			WithObjects(pushSecret, setupJob).
			Build()

		reconciler := &WorkspaceSetupJobReconciler{
			Client:                c,
			Scheme:                scheme,
			EnvBuildImage:         testEnvBuildImage,
			SetupRuntimeClassName: testSetupRuntimeClass,
			Clock: func() time.Time {
				return now
			},
		}

		key := types.NamespacedName{
			Namespace: testNamespace,
			Name:      setupJob.Name,
		}

		// Reconcile 1: creates hardened batch/v1 Job and transitions to Building.
		_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		require.NoError(t, err)

		var current workspacesv1alpha1.WorkspaceSetupJob
		require.NoError(t, c.Get(ctx, key, &current))
		assert.Equal(t, workspacesv1alpha1.WorkspaceSetupJobPhaseBuilding, current.Status.Phase)
		require.NotEmpty(t, current.Status.JobName)

		var batchJob batchv1.Job
		require.NoError(t, c.Get(ctx, types.NamespacedName{
			Namespace: testNamespace,
			Name:      current.Status.JobName,
		}, &batchJob))
		podSpec := batchJob.Spec.Template.Spec
		require.NotNil(t, podSpec.RuntimeClassName)
		assert.Equal(t, testSetupRuntimeClass, *podSpec.RuntimeClassName)
		run := findSetupJobContainer(t, podSpec.InitContainers, setupJobRunContainerName)
		assert.Equal(t, testBaseImage, run.Image)
		assert.Equal(t, []corev1.LocalObjectReference{
			{
				Name: testOptedInPushSecret,
			},
		}, podSpec.ImagePullSecrets)

		var envSpecConfigMap corev1.ConfigMap
		require.NoError(t, c.Get(ctx, types.NamespacedName{
			Namespace: testNamespace,
			Name:      SetupJobEnvSpecConfigMapName(current.Status.JobName),
		}, &envSpecConfigMap))
		assert.Equal(t, map[string]string{
			testEnvSpecFileName: testValidEnvSpecJSON,
		}, envSpecConfigMap.Data)
		assert.Equal(t, SetupJobManagedByValue, envSpecConfigMap.Labels[SetupJobManagedByLabel])
		assert.Equal(t, setupJob.Name, envSpecConfigMap.Labels[SetupJobNameLabel])
		owner := metav1.GetControllerOf(&envSpecConfigMap)
		require.NotNil(t, owner)
		assert.Equal(t, "WorkspaceSetupJob", owner.Kind)
		assert.Equal(t, setupJob.Name, owner.Name)
		assert.Equal(t, setupJob.UID, owner.UID)

		// A repeated reconcile before the Job is observed adopts the existing
		// ConfigMap instead of failing.
		require.NoError(t, c.Delete(ctx, &batchJob))
		_, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		require.NoError(t, err)
		require.NoError(t, c.Get(ctx, types.NamespacedName{
			Namespace: testNamespace,
			Name:      current.Status.JobName,
		}, &batchJob))

		// Simulate Job completion + /dev/termination-log BuildResult.
		resultPayload, err := report.EncodeTerminationLog(report.BuildResult{
			Phase: report.BuildPhaseSucceeded,
			ResolvedEnv: &envspec.ResolvedEnv{
				BuildKey:    "finalbk1234",
				ContentHash: "finalch5678",
				Image:       "registry.example.com/envs/demo@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
				Overlays: []envspec.ResolvedOverlay{
					{
						Name:      testSetupName,
						Image:     testSetupDigestA,
						MountPath: testSetupMountPath,
						Activation: &envspec.ActivationSpec{
							PathPrepend: []string{testSetupBinPath},
						},
					},
				},
			},
			Steps: []report.BuildStepSummary{
				{
					Name:       "system",
					Status:     report.StepStatusCompleted,
					DurationMs: 420,
				},
			},
			CacheStats: report.BuildCacheStats{
				TotalSteps: 1,
			},
		})
		require.NoError(t, err)

		batchJob.Status.Succeeded = 1
		batchJob.Status.Conditions = []batchv1.JobCondition{
			{
				Type:   batchv1.JobComplete,
				Status: corev1.ConditionTrue,
			},
		}
		require.NoError(t, c.Status().Update(ctx, &batchJob))

		jobPod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      current.Status.JobName + "-pod",
				Namespace: testNamespace,
				Labels: map[string]string{
					testJobNameLabel: current.Status.JobName,
				},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodSucceeded,
				ContainerStatuses: []corev1.ContainerStatus{
					{
						Name: setupJobContainerName,
						State: corev1.ContainerState{
							Terminated: &corev1.ContainerStateTerminated{
								ExitCode: 0,
								Message:  string(resultPayload),
							},
						},
					},
				},
			},
		}
		require.NoError(t, c.Create(ctx, jobPod))

		// Reconcile 2: decodes termination log, marks Succeeded, publishes WorkspaceSetup CR.
		_, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		require.NoError(t, err)

		require.NoError(t, c.Get(ctx, key, &current))
		assert.Equal(t, workspacesv1alpha1.WorkspaceSetupJobPhaseSucceeded, current.Status.Phase)
		assert.Equal(t, ReasonSetupJobSucceeded, current.Status.Reason)
		require.NotNil(t, current.Status.ResolvedEnv)
		assert.Equal(t, "finalbk1234", current.Status.BuildKey)
		assert.Equal(t, "finalch5678", current.Status.ContentHash)
		assert.Len(t, current.Status.Steps, 1)

		var published workspacesv1alpha1.WorkspaceSetup
		require.NoError(t, c.Get(ctx, types.NamespacedName{
			Namespace: testNamespace,
			Name:      testSetupName,
		}, &published))
		assert.Equal(t, testSetupDigestA, published.Spec.Image)
		assert.Equal(t, int64(1), published.Spec.Revision)
		assert.Equal(t, testSetupMountPath, published.Spec.MountPath)
	})

	t.Run("attributes an out-of-memory failure to the Job Pod", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newSetupTestScheme(t)
		now := time.Date(2026, 11, 30, 12, 5, 0, 0, time.UTC)
		startTime := metav1.NewTime(now.Add(-2 * time.Minute))

		setupJob := &workspacesv1alpha1.WorkspaceSetupJob{
			ObjectMeta: metav1.ObjectMeta{
				Name:       "build-oom",
				Namespace:  testNamespace,
				UID:        types.UID("uid-build-oom"),
				Generation: 1,
			},
			Spec: workspacesv1alpha1.WorkspaceSetupJobSpec{
				EnvSpecJSON: testValidEnvSpecJSON,
				Output: workspacesv1alpha1.WorkspaceSetupJobOutput{
					EnvRepository: testEnvRepository,
				},
			},
			Status: workspacesv1alpha1.WorkspaceSetupJobStatus{
				Phase:     workspacesv1alpha1.WorkspaceSetupJobPhaseBuilding,
				JobName:   testOOMJobName,
				StartTime: &startTime,
			},
		}

		failedBatchJob := &batchv1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Name:      testOOMJobName,
				Namespace: testNamespace,
			},
			Status: batchv1.JobStatus{
				Failed: 1,
				Conditions: []batchv1.JobCondition{
					{
						Type:    batchv1.JobFailed,
						Status:  corev1.ConditionTrue,
						Reason:  "BackoffLimitExceeded",
						Message: "Job has reached the specified backoff limit",
					},
				},
			},
		}

		jobPod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "rc-setup-oom-job-pod",
				Namespace: testNamespace,
				Labels: map[string]string{
					testJobNameLabel: testOOMJobName,
				},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodFailed,
				ContainerStatuses: []corev1.ContainerStatus{
					{
						Name: setupJobContainerName,
						State: corev1.ContainerState{
							Terminated: &corev1.ContainerStateTerminated{
								ExitCode: 137,
								Reason:   testReasonOOMKilled,
							},
						},
					},
				},
			},
		}

		c := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(&workspacesv1alpha1.WorkspaceSetupJob{}).
			WithObjects(setupJob, failedBatchJob, jobPod).
			Build()

		reconciler := &WorkspaceSetupJobReconciler{
			Client:                c,
			Scheme:                scheme,
			SetupRuntimeClassName: testSetupRuntimeClass,
			Clock: func() time.Time {
				return now
			},
		}

		_, err := reconciler.Reconcile(ctx, ctrl.Request{
			NamespacedName: types.NamespacedName{
				Namespace: testNamespace,
				Name:      setupJob.Name,
			},
		})
		require.NoError(t, err)

		var updated workspacesv1alpha1.WorkspaceSetupJob
		require.NoError(t, c.Get(ctx, types.NamespacedName{
			Namespace: testNamespace,
			Name:      setupJob.Name,
		}, &updated))
		assert.Equal(t, workspacesv1alpha1.WorkspaceSetupJobPhaseFailed, updated.Status.Phase)
		assert.Equal(t, ReasonSetupJobOutOfMemory, updated.Status.Reason)
		assert.Contains(t, updated.Status.Message, "job-pod/rc-setup-oom-job-pod")
	})

	t.Run("refuses a root setup without a runtime class", func(t *testing.T) {
		t.Parallel()

		updated, jobs := reconcileUnstartedSetupJob(t, "build-no-runtime", testValidEnvSpecJSON, func(*WorkspaceSetupJobReconciler) {})

		assert.Equal(t, workspacesv1alpha1.WorkspaceSetupJobPhaseFailed, updated.Status.Phase)
		assert.Equal(t, ReasonSetupJobRuntimeClassRequired, updated.Status.Reason)
		assert.Contains(t, updated.Status.Message, "--setup-runtime-class")
		assert.NotNil(t, updated.Status.CompletionTime)
		ready := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceSetupJobConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, ReasonSetupJobRuntimeClassRequired, ready.Reason)
		assert.Empty(t, jobs)
	})

	t.Run("allows the default runtime for development", func(t *testing.T) {
		t.Parallel()

		updated, jobs := reconcileUnstartedSetupJob(t, "build-default-runtime", testValidEnvSpecJSON, func(r *WorkspaceSetupJobReconciler) {
			r.AllowDefaultSetupRuntime = true
		})

		assert.Equal(t, workspacesv1alpha1.WorkspaceSetupJobPhaseBuilding, updated.Status.Phase)
		require.Len(t, jobs, 1)
		assert.Nil(t, jobs[0].Spec.Template.Spec.RuntimeClassName)
	})

	t.Run("fails an unresolvable base preset", func(t *testing.T) {
		t.Parallel()

		presetSpec := `{"schemaVersion":"envspec/v1","platform":{"os":"linux","arch":"amd64"},"base":{"preset":"ubuntu"}}`
		updated, jobs := reconcileUnstartedSetupJob(t, "build-preset", presetSpec, func(r *WorkspaceSetupJobReconciler) {
			r.SetupRuntimeClassName = testSetupRuntimeClass
		})

		assert.Equal(t, workspacesv1alpha1.WorkspaceSetupJobPhaseFailed, updated.Status.Phase)
		assert.Equal(t, ReasonSetupJobInvalidSpec, updated.Status.Reason)
		assert.Contains(t, updated.Status.Message, "Could not resolve EnvSpec base image")
		assert.Empty(t, jobs)
	})

	// ROOT CAUSE:
	//
	// upsertWorkspaceSetup replaced any WorkspaceSetup with an overlay's name,
	// including one that no WorkspaceSetupJob had published.
	//
	// publishSetups now fails the job with PublishConflict and leaves a
	// WorkspaceSetup without the WorkspaceSetupJob managed-by label as it is.
	t.Run("does not overwrite an unmanaged WorkspaceSetup", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newSetupTestScheme(t)
		handMade := &workspacesv1alpha1.WorkspaceSetup{
			ObjectMeta: metav1.ObjectMeta{
				Name:      testSetupName,
				Namespace: testNamespace,
			},
			Spec: workspacesv1alpha1.WorkspaceSetupSpec{
				Image:     "registry.example.com/hand-made@sha256:" + strings.Repeat("b", 64),
				MountPath: testSetupMountPath,
			},
		}
		setupJob := &workspacesv1alpha1.WorkspaceSetupJob{
			ObjectMeta: metav1.ObjectMeta{
				Name:       "build-conflict",
				Namespace:  testNamespace,
				UID:        types.UID("uid-build-conflict"),
				Generation: 1,
			},
			Spec: workspacesv1alpha1.WorkspaceSetupJobSpec{
				EnvSpecJSON: testValidEnvSpecJSON,
				Output: workspacesv1alpha1.WorkspaceSetupJobOutput{
					EnvRepository: testEnvRepository,
				},
				PublishSetups: true,
			},
		}
		c := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(&workspacesv1alpha1.WorkspaceSetupJob{}, &workspacesv1alpha1.WorkspaceSetup{}, &batchv1.Job{}).
			WithObjects(handMade, setupJob).
			Build()
		reconciler := &WorkspaceSetupJobReconciler{
			Client:                c,
			Scheme:                scheme,
			EnvBuildImage:         testEnvBuildImage,
			SetupRuntimeClassName: testSetupRuntimeClass,
		}
		key := types.NamespacedName{
			Namespace: testNamespace,
			Name:      setupJob.Name,
		}

		_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		require.NoError(t, err)
		var current workspacesv1alpha1.WorkspaceSetupJob
		require.NoError(t, c.Get(ctx, key, &current))
		finishSetupJobWithResult(ctx, t, c, current.Status.JobName, report.BuildResult{
			Phase: report.BuildPhaseSucceeded,
			ResolvedEnv: &envspec.ResolvedEnv{
				Image: "registry.example.com/envs/demo@sha256:" + strings.Repeat("c", 64),
				Overlays: []envspec.ResolvedOverlay{
					{
						Name:      testSetupName,
						Image:     testSetupDigestA,
						MountPath: testSetupMountPath,
					},
				},
			},
		})

		_, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		require.NoError(t, err)

		require.NoError(t, c.Get(ctx, key, &current))
		assert.Equal(t, workspacesv1alpha1.WorkspaceSetupJobPhaseFailed, current.Status.Phase)
		assert.Equal(t, ReasonSetupJobPublishConflict, current.Status.Reason)
		assert.Contains(t, current.Status.Message, testSetupName)

		var after workspacesv1alpha1.WorkspaceSetup
		require.NoError(t, c.Get(ctx, types.NamespacedName{
			Namespace: testNamespace,
			Name:      testSetupName,
		}, &after))
		assert.Equal(t, handMade.Spec.Image, after.Spec.Image, "a WorkspaceSetup the job does not manage stays as it is")
	})
}

func reconcileUnstartedSetupJob(
	t *testing.T,
	name string,
	envSpecJSON string,
	configure func(*WorkspaceSetupJobReconciler),
) (workspacesv1alpha1.WorkspaceSetupJob, []batchv1.Job) {
	t.Helper()

	ctx := context.Background()
	scheme := newSetupTestScheme(t)
	setupJob := &workspacesv1alpha1.WorkspaceSetupJob{
		ObjectMeta: metav1.ObjectMeta{
			Name:       name,
			Namespace:  testNamespace,
			UID:        types.UID("uid-" + name),
			Generation: 1,
		},
		Spec: workspacesv1alpha1.WorkspaceSetupJobSpec{
			EnvSpecJSON: envSpecJSON,
			Output: workspacesv1alpha1.WorkspaceSetupJobOutput{
				EnvRepository: testEnvRepository,
			},
		},
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&workspacesv1alpha1.WorkspaceSetupJob{}).
		WithObjects(setupJob).
		Build()
	reconciler := &WorkspaceSetupJobReconciler{
		Client:        c,
		Scheme:        scheme,
		EnvBuildImage: testEnvBuildImage,
	}
	configure(reconciler)

	key := types.NamespacedName{
		Namespace: testNamespace,
		Name:      name,
	}
	_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
	require.NoError(t, err)

	var updated workspacesv1alpha1.WorkspaceSetupJob
	require.NoError(t, c.Get(ctx, key, &updated))
	var jobs batchv1.JobList
	require.NoError(t, c.List(ctx, &jobs))

	return updated, jobs.Items
}

// finishSetupJobWithResult marks the batch Job of the reconciled setup job
// complete and adds its Pod carrying res as the termination log.
func finishSetupJobWithResult(
	ctx context.Context,
	t *testing.T,
	c client.Client,
	jobName string,
	res report.BuildResult,
) {
	t.Helper()

	payload, err := report.EncodeTerminationLog(res)
	require.NoError(t, err)

	var batchJob batchv1.Job
	require.NoError(t, c.Get(ctx, types.NamespacedName{
		Namespace: testNamespace,
		Name:      jobName,
	}, &batchJob))
	batchJob.Status.Succeeded = 1
	batchJob.Status.Conditions = []batchv1.JobCondition{
		{
			Type:   batchv1.JobComplete,
			Status: corev1.ConditionTrue,
		},
	}
	require.NoError(t, c.Status().Update(ctx, &batchJob))
	require.NoError(t, c.Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      jobName + "-pod",
			Namespace: testNamespace,
			Labels: map[string]string{
				testJobNameLabel: jobName,
			},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodSucceeded,
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name: setupJobContainerName,
					State: corev1.ContainerState{
						Terminated: &corev1.ContainerStateTerminated{
							Message: string(payload),
						},
					},
				},
			},
		},
	}))
}
