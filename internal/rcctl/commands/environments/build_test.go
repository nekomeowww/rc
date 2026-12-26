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

package environments

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubernetesfake "k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
)

const (
	testSharedKey        = "py.yaml"
	testBuildPod         = "py-build"
	testPrepareContainer = "prepare"
)

const testEnvSpec = "schemaVersion: envspec/v1\nplatform:\n  arch: amd64\nbase:\n  image: registry.example.com/runner:latest\n"

func TestSetEnvSpec(t *testing.T) {
	t.Parallel()

	key := client.ObjectKey{
		Name:      "py",
		Namespace: testNamespace,
	}

	t.Run("creates NAME-envspec and points spec.envSpec at it", func(t *testing.T) {
		t.Parallel()

		environment, _ := newTestEnvironment()
		kube := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(environment).Build()

		updated, err := setEnvSpec(context.Background(), kube, key, []byte(testEnvSpec))
		require.NoError(t, err)

		require.NotNil(t, updated.Spec.EnvSpec)
		assert.Equal(t, corev1.ConfigMapKeySelector{
			Name: "py-envspec",
			Key:  workspacesv1alpha1.EnvironmentEnvSpecKey,
		}, updated.Spec.EnvSpec.ConfigMapRef)

		configMap := new(corev1.ConfigMap)
		require.NoError(t, kube.Get(context.Background(), client.ObjectKey{Name: "py-envspec", Namespace: testNamespace}, configMap))
		assert.Equal(t, testEnvSpec, configMap.Data[workspacesv1alpha1.EnvironmentEnvSpecKey])
		require.Len(t, configMap.OwnerReferences, 1)
		assert.Equal(t, "py", configMap.OwnerReferences[0].Name)
	})

	t.Run("refreshes the ConfigMap key spec.envSpec already selects", func(t *testing.T) {
		t.Parallel()

		environment, _ := newTestEnvironment()
		environment.Spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{
			ConfigMapRef: corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{
					Name: "shared",
				},
				Key: testSharedKey,
			},
		}
		shared := &corev1.ConfigMap{
			Name:      "shared",
			Namespace: testNamespace,
			Data: map[string]string{
				testSharedKey: "old",
				"node.yaml":   "kept",
			},
		}
		kube := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(environment, shared).Build()

		_, err := setEnvSpec(context.Background(), kube, key, []byte(testEnvSpec))
		require.NoError(t, err)

		configMap := new(corev1.ConfigMap)
		require.NoError(t, kube.Get(context.Background(), client.ObjectKeyFromObject(shared), configMap))
		assert.Equal(t, map[string]string{
			testSharedKey: testEnvSpec,
			"node.yaml":   "kept",
		}, configMap.Data)
		assert.Empty(t, configMap.OwnerReferences, "leave a ConfigMap the user created theirs")
	})
}

func TestWriteBuildLogs(t *testing.T) {
	t.Parallel()

	key := client.ObjectKey{
		Name:      "py",
		Namespace: testNamespace,
	}
	pod := &corev1.Pod{
		Name:      testBuildPod,
		Namespace: testNamespace,
		Spec: corev1.PodSpec{
			InitContainers: []corev1.Container{
				{
					Name: testPrepareContainer,
				},
			},
			Containers: []corev1.Container{
				{
					Name: "run",
				},
			},
		},
	}

	t.Run("prints every container of the build Pod in order", func(t *testing.T) {
		t.Parallel()

		environment, _ := newTestEnvironment()
		environment.Status.Build = &workspacesv1alpha1.EnvironmentBuildStatus{
			PodName: testBuildPod,
		}
		subtestPod := pod.DeepCopy()
		kube := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(environment, subtestPod).Build()
		output := new(bytes.Buffer)

		require.NoError(t, writeBuildLogs(context.Background(), kube, kubernetesfake.NewClientset(subtestPod.DeepCopy()), key, logsOptions{}, output))

		// The fake clientset answers every log request with "fake logs".
		assert.Equal(t, "==> prepare <==\nfake logs==> run <==\nfake logs", output.String())
	})

	t.Run("prints one container without a header", func(t *testing.T) {
		t.Parallel()

		environment, _ := newTestEnvironment()
		environment.Status.Build = &workspacesv1alpha1.EnvironmentBuildStatus{
			PodName: testBuildPod,
		}
		subtestPod := pod.DeepCopy()
		kube := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(environment, subtestPod).Build()
		output := new(bytes.Buffer)

		require.NoError(t, writeBuildLogs(context.Background(), kube, kubernetesfake.NewClientset(subtestPod.DeepCopy()), key, logsOptions{container: "run"}, output))

		assert.Equal(t, "fake logs", output.String())
	})

	t.Run("follows a Pending build Pod once its container starts", func(t *testing.T) {
		t.Parallel()

		environment, _ := newTestEnvironment()
		environment.Status.Build = &workspacesv1alpha1.EnvironmentBuildStatus{
			PodName: testBuildPod,
		}
		pending := pod.DeepCopy()
		pending.Status.Phase = corev1.PodPending
		pending.Status.InitContainerStatuses = []corev1.ContainerStatus{{Name: testPrepareContainer, State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "PodInitializing"}}}}
		kube := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(environment, pending).WithStatusSubresource(pending).Build()

		go func() {
			time.Sleep(50 * time.Millisecond)

			started := pending.DeepCopy()
			started.Status.InitContainerStatuses[0].State = corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
			_ = kube.Status().Update(context.Background(), started)
		}()

		output := new(bytes.Buffer)
		start := time.Now()

		require.NoError(t, writeBuildLogs(context.Background(), kube, kubernetesfake.NewClientset(pending), key, logsOptions{container: testPrepareContainer, follow: true}, output))

		assert.GreaterOrEqual(t, time.Since(start), 50*time.Millisecond, "wait for the container instead of failing on a Pending Pod")
		assert.Equal(t, "fake logs", output.String())
	})

	t.Run("fails without a build", func(t *testing.T) {
		t.Parallel()

		environment, _ := newTestEnvironment()
		kube := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(environment).Build()

		err := writeBuildLogs(context.Background(), kube, kubernetesfake.NewClientset(), key, logsOptions{}, new(bytes.Buffer))

		require.ErrorContains(t, err, "has no build Pod")
	})
}

func TestWaitForBuild(t *testing.T) {
	t.Parallel()

	key := client.ObjectKey{
		Name:      "py",
		Namespace: testNamespace,
	}
	digest := envSpecDigest([]byte(testEnvSpec))
	built := func(phase workspacesv1alpha1.EnvironmentBuildPhase, reason, message string) *workspacesv1alpha1.WorkspaceEnvironment {
		environment, _ := newTestEnvironment()
		environment.Status.Build = &workspacesv1alpha1.EnvironmentBuildStatus{
			Phase:         phase,
			PodName:       testBuildPod,
			EnvSpecDigest: digest,
			Steps: []workspacesv1alpha1.EnvironmentBuildStep{
				{
					Name:   "hf-home",
					Status: workspacesv1alpha1.EnvironmentBuildStepStatusCompleted,
				},
			},
		}
		environment.Status.Conditions = []metav1.Condition{{
			Type:    workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt,
			Status:  metav1.ConditionFalse,
			Reason:  reason,
			Message: message,
		}}

		return environment
	}

	t.Run("prints the steps and the revision of a build that succeeded", func(t *testing.T) {
		t.Parallel()

		environment := built(workspacesv1alpha1.EnvironmentBuildPhaseSucceeded, "BuildSucceeded", "Revision 3 was built from the EnvSpec")
		environment.Status.CurrentRevision = 3
		environment.Status.Revisions = append(environment.Status.Revisions, workspacesv1alpha1.EnvironmentRevision{Revision: 3, EnvSpecDigest: digest})
		kube := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(environment).Build()
		output := new(bytes.Buffer)

		require.NoError(t, waitForBuild(context.Background(), kube, key, digest, 0, output, time.Millisecond))

		assert.Equal(t, "  ✓ hf-home\nBuilt revision 3 of py\n", output.String())
	})

	t.Run("fails with the reason of a build that failed", func(t *testing.T) {
		t.Parallel()

		environment := built(workspacesv1alpha1.EnvironmentBuildPhaseFailed, "BuildFailed", "Step hf-home failed: exit 1")
		kube := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(environment).Build()

		err := waitForBuild(context.Background(), kube, key, digest, 0, new(bytes.Buffer), time.Millisecond)

		require.ErrorContains(t, err, "Step hf-home failed: exit 1")
	})

	t.Run("does not take an earlier build for this one", func(t *testing.T) {
		t.Parallel()

		environment := built(workspacesv1alpha1.EnvironmentBuildPhaseFailed, "BuildFailed", "an earlier failure")
		environment.Status.Build.EnvSpecDigest = "sha256:earlier"
		kube := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(environment).Build()

		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()

		err := waitForBuild(ctx, kube, key, digest, 0, new(bytes.Buffer), time.Millisecond)

		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, workspacesv1alpha1.EnvironmentBuildPhasePending, buildPhase(environment, digest, 0), "the build of this EnvSpec has not started")
	})

	t.Run("waits for a retry instead of taking the failure it retries", func(t *testing.T) {
		t.Parallel()

		environment := built(workspacesv1alpha1.EnvironmentBuildPhaseFailed, "BuildFailed", "curl: (56) GnuTLS recv error")
		kube := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(environment).Build()

		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()

		err := waitForBuild(ctx, kube, key, digest, 1, new(bytes.Buffer), time.Millisecond)

		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, workspacesv1alpha1.EnvironmentBuildPhasePending, buildPhase(environment, digest, 1), "build request 1 has not started")
	})

	t.Run("prints deduplicated waiting status updates and succeeds once the build completes", func(t *testing.T) {
		t.Parallel()

		errPull := built(
			workspacesv1alpha1.EnvironmentBuildPhasePending,
			workspacesv1alpha1.EnvironmentReasonBuildPodWaiting,
			`Build Pod py-build is waiting: container apply (ErrImagePull): failed to pull image`,
		)
		errPull.Status.Build.Steps = nil

		pullBackOff := built(
			workspacesv1alpha1.EnvironmentBuildPhasePending,
			workspacesv1alpha1.EnvironmentReasonBuildPodWaiting,
			`Build Pod py-build is waiting: container apply (ImagePullBackOff): Back-off pulling image`,
		)
		pullBackOff.Status.Build.Steps = nil

		running := built(
			workspacesv1alpha1.EnvironmentBuildPhaseRunning,
			workspacesv1alpha1.EnvironmentReasonBuilding,
			"Building the EnvSpec in Pod py-build",
		)

		succeeded := built(
			workspacesv1alpha1.EnvironmentBuildPhaseSucceeded,
			workspacesv1alpha1.EnvironmentReasonBuildSucceeded,
			"Revision 3 was built from the EnvSpec",
		)
		succeeded.Status.CurrentRevision = 3
		succeeded.Status.Revisions = append(succeeded.Status.Revisions, workspacesv1alpha1.EnvironmentRevision{
			Revision:      3,
			EnvSpecDigest: digest,
		})

		states := []*workspacesv1alpha1.WorkspaceEnvironment{
			errPull,
			errPull,
			pullBackOff,
			pullBackOff,
			running,
			succeeded,
		}
		poll := 0
		base := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(errPull).Build()
		kube := interceptor.NewClient(base, interceptor.Funcs{
			Get: func(_ context.Context, _ client.WithWatch, _ client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
				idx := min(poll, len(states)-1)
				poll++

				target, ok := obj.(*workspacesv1alpha1.WorkspaceEnvironment)
				require.True(t, ok)

				states[idx].DeepCopyInto(target)

				return nil
			},
		})

		output := new(bytes.Buffer)
		require.NoError(t, waitForBuild(context.Background(), kube, key, digest, 0, output, time.Millisecond))

		want := "  ! Build Pod py-build is waiting: container apply (ErrImagePull): failed to pull image\n" +
			"  ! Build Pod py-build is waiting: container apply (ImagePullBackOff): Back-off pulling image\n" +
			"  ✓ hf-home\n" +
			"Built revision 3 of py\n"
		assert.Equal(t, want, output.String())
	})

	t.Run("stays quiet during normal Pending startup without waiting reason", func(t *testing.T) {
		t.Parallel()

		pending := built(
			workspacesv1alpha1.EnvironmentBuildPhasePending,
			workspacesv1alpha1.EnvironmentReasonBuilding,
			"Building the EnvSpec in Pod py-build",
		)
		pending.Status.Build.Steps = nil

		succeeded := built(
			workspacesv1alpha1.EnvironmentBuildPhaseSucceeded,
			workspacesv1alpha1.EnvironmentReasonBuildSucceeded,
			"Revision 3 was built from the EnvSpec",
		)
		succeeded.Status.CurrentRevision = 3
		succeeded.Status.Revisions = append(succeeded.Status.Revisions, workspacesv1alpha1.EnvironmentRevision{
			Revision:      3,
			EnvSpecDigest: digest,
		})

		states := []*workspacesv1alpha1.WorkspaceEnvironment{
			pending,
			pending,
			succeeded,
		}
		poll := 0
		base := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(pending).Build()
		kube := interceptor.NewClient(base, interceptor.Funcs{
			Get: func(_ context.Context, _ client.WithWatch, _ client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
				idx := min(poll, len(states)-1)
				poll++

				target, ok := obj.(*workspacesv1alpha1.WorkspaceEnvironment)
				require.True(t, ok)

				states[idx].DeepCopyInto(target)

				return nil
			},
		})

		output := new(bytes.Buffer)
		require.NoError(t, waitForBuild(context.Background(), kube, key, digest, 0, output, time.Millisecond))

		assert.Equal(t, "  ✓ hf-home\nBuilt revision 3 of py\n", output.String())
	})

	t.Run("ignores BuildPodWaiting from an earlier EnvSpec build", func(t *testing.T) {
		t.Parallel()

		environment := built(
			workspacesv1alpha1.EnvironmentBuildPhasePending,
			workspacesv1alpha1.EnvironmentReasonBuildPodWaiting,
			"Build Pod py-build is waiting: Unschedulable: old build",
		)
		environment.Status.Build.EnvSpecDigest = "sha256:earlier"
		environment.Status.Build.Steps = nil
		kube := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(environment).Build()

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()

		output := new(bytes.Buffer)
		err := waitForBuild(ctx, kube, key, digest, 0, output, time.Millisecond)

		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Empty(t, output.String())
		assert.NotContains(t, err.Error(), "old build")
	})

	t.Run("includes the last waiting reason when the wait times out", func(t *testing.T) {
		t.Parallel()

		waitingMessage := "Build Pod py-build is waiting: Unschedulable: 0/2 nodes are available: 2 Insufficient cpu."
		environment := built(
			workspacesv1alpha1.EnvironmentBuildPhasePending,
			workspacesv1alpha1.EnvironmentReasonBuildPodWaiting,
			waitingMessage,
		)
		environment.Status.Build.Steps = nil
		kube := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(environment).Build()

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()

		output := new(bytes.Buffer)
		err := waitForBuild(ctx, kube, key, digest, 0, output, time.Millisecond)

		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorContains(t, err, waitingMessage)
		assert.Equal(t, "  ! "+waitingMessage+"\n", output.String())
	})
}

func TestRetryFailedBuild(t *testing.T) {
	t.Parallel()

	key := client.ObjectKey{
		Name:      "py",
		Namespace: testNamespace,
	}
	digest := envSpecDigest([]byte(testEnvSpec))
	withBuild := func(phase workspacesv1alpha1.EnvironmentBuildPhase) *workspacesv1alpha1.WorkspaceEnvironment {
		environment, _ := newTestEnvironment()
		environment.Spec.BuildRequest = 2
		environment.Status.Build = &workspacesv1alpha1.EnvironmentBuildStatus{
			Phase:         phase,
			PodName:       testBuildPod,
			EnvSpecDigest: digest,
			Request:       2,
		}

		return environment
	}

	t.Run("requests a retry of a failed build of the EnvSpec", func(t *testing.T) {
		t.Parallel()

		kube := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(withBuild(workspacesv1alpha1.EnvironmentBuildPhaseFailed)).Build()

		request, retried, err := retryFailedBuild(context.Background(), kube, key, digest)
		require.NoError(t, err)

		assert.True(t, retried)
		assert.Equal(t, int64(3), request)

		environment := new(workspacesv1alpha1.WorkspaceEnvironment)
		require.NoError(t, kube.Get(context.Background(), key, environment))
		assert.Equal(t, int64(3), environment.Spec.BuildRequest)
	})

	t.Run("retries the latest build without an EnvSpec", func(t *testing.T) {
		t.Parallel()

		kube := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(withBuild(workspacesv1alpha1.EnvironmentBuildPhaseFailed)).Build()

		request, retried, err := retryFailedBuild(context.Background(), kube, key, "")
		require.NoError(t, err)

		assert.True(t, retried)
		assert.Equal(t, int64(3), request)
	})

	t.Run("leaves a build that did not fail alone", func(t *testing.T) {
		t.Parallel()

		for _, phase := range []workspacesv1alpha1.EnvironmentBuildPhase{
			workspacesv1alpha1.EnvironmentBuildPhaseRunning,
			workspacesv1alpha1.EnvironmentBuildPhaseSucceeded,
		} {
			kube := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(withBuild(phase)).Build()

			request, retried, err := retryFailedBuild(context.Background(), kube, key, digest)
			require.NoError(t, err)

			assert.False(t, retried, phase)
			assert.Equal(t, int64(2), request, phase)
		}
	})

	t.Run("leaves a failed build of another EnvSpec alone", func(t *testing.T) {
		t.Parallel()

		kube := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(withBuild(workspacesv1alpha1.EnvironmentBuildPhaseFailed)).Build()

		_, retried, err := retryFailedBuild(context.Background(), kube, key, "sha256:other")
		require.NoError(t, err)

		assert.False(t, retried, "a changed EnvSpec is built without a retry")
	})
}

func TestBuildHelpMarksRequiredFlags(t *testing.T) {
	t.Parallel()

	command := NewCommand(new(kubeconfig.Flags))
	build, _, err := command.Find([]string{"build"})
	require.NoError(t, err)

	assert.Contains(t, build.Flags().Lookup("file").Usage, "(required unless --retry)")
	assert.NotNil(t, build.Flags().Lookup("retry"))
}
