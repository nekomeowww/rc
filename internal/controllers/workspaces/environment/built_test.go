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
	stderrors "errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	clocktesting "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/report"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/environmentbuild"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// ROOT CAUSE:
//
// A build Pod that succeeded but left no readable result is reported as a
// failed build. actBuilt replaced a build for a newer spec.buildRequest
// only when the Pod phase was Failed, so the Succeeded Pod stayed, every
// pass decoded the same unusable result, and the build could never be
// retried.
//
// A newer spec.buildRequest now replaces a finished build Pod in either
// terminal phase.
func TestBuildRequestRetry(t *testing.T) {
	t.Parallel()

	t.Run("replaces a succeeded build Pod whose result cannot be read", func(t *testing.T) {
		t.Parallel()

		env := newRegressionEnvironment("build-unreadable-result")
		withRegressionEnvSpec(env)
		env.Spec.BuildRequest = 1
		env.Generation = 2

		claimName := volumeclaim.Name(volumeclaim.EnvironmentBuild, env.Name, 2)
		pod := succeededBuildPod(t, env, claimName)
		pod.Status.ContainerStatuses = nil // The apply container wrote no result.
		pod.Annotations[workspaceobj.EnvironmentBuildRequestAnnotation] = "0"
		pod.Annotations[workspaceobj.EnvironmentBuildAttemptAnnotation] = "1"
		env.Status.Build = environmentbuild.NewStatus(workspacesv1alpha1.EnvironmentBuildPhaseFailed, pod.Name, pod.Annotations[environmentbuild.DigestAnnotation], 0, 1)

		fixture := newRegressionFixture(t, env,
			regressionEnvSpecSource(),
			boundClaim(t, env, env.Status.CurrentVolumeClaimName),
			boundClaim(t, env, claimName),
			pod,
		)
		r := fixture.reconciler(fixture.server)

		for range 2 {
			require.NoError(t, fixture.reconcile(r))
		}

		current := new(corev1.Pod)
		if fixture.exists(current, pod.Name) {
			assert.Equal(t, "1", current.Annotations[workspaceobj.EnvironmentBuildRequestAnnotation], "the build Pod is replaced for build request 1")
		}

		assert.Equal(t, int64(1), fixture.environment().Status.Build.Request, "status.build follows build request 1")
	})
}

func TestEnvironmentBuildResultTransient(t *testing.T) {
	t.Parallel()

	failed := func(log string) workspaceobj.EnvironmentBuildResult {
		return workspaceobj.EnvironmentBuildResult{
			Apply: &report.ApplyResult{
				FailedStep: &report.FailedStep{
					Name:    testFailedStepName,
					LogTail: log,
				},
			},
		}
	}

	assert.True(t, failed("curl: (56) GnuTLS recv error (-110): The TLS connection was non-properly terminated.").Transient())
	assert.True(t, failed("Failed to download primary link https://example.com/sdk.tar.gz").Transient())
	assert.True(t, failed("dial tcp: lookup example.com: Temporary failure in name resolution").Transient())
	assert.True(t, workspaceobj.EnvironmentBuildResult{Unreadable: "the apply container exited with code 1: read: connection reset by peer"}.Transient())
	assert.False(t, failed("mise ERROR xcodegen is not available on linux").Transient())
	assert.False(t, failed("error: no matching package found for jq").Transient())
	assert.False(t, workspaceobj.EnvironmentBuildResult{}.Transient())
}

// TestEnvironmentBuildRetry covers the automatic retry of a transient build
// failure.
func TestEnvironmentBuildRetry(t *testing.T) {
	t.Parallel()

	t.Run("persists the next attempt before deleting the failed build Pod", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := workspacetest.NewScheme(t)
		now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		digest := workspacesv1alpha1.ComputeEnvSpecDigest([]byte(testValidEnvSpec))

		envSpec := &corev1.ConfigMap{
			Name:      "retry-envspec",
			Namespace: testNamespace,
			Data: map[string]string{
				workspacesv1alpha1.EnvironmentEnvSpecKey: testValidEnvSpec,
			},
		}
		env := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:       "retry-env",
			Namespace:  testNamespace,
			UID:        "retry-env-uid",
			Generation: 1,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image: testRuntimeImage,
				EnvSpec: &workspacesv1alpha1.EnvironmentEnvSpecSource{
					ConfigMapRef: corev1.ConfigMapKeySelector{
						Name: envSpec.Name,
						Key:  workspacesv1alpha1.EnvironmentEnvSpecKey,
					},
				},
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("10Gi"),
				},
			},
		}
		buildPod := &corev1.Pod{
			Name:      workspaceobj.EnvironmentBuildName(env.Name),
			Namespace: env.Namespace,
			Annotations: map[string]string{
				environmentbuild.DigestAnnotation:              digest,
				workspaceobj.EnvironmentBuildAttemptAnnotation: "1",
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodFailed,
				ContainerStatuses: []corev1.ContainerStatus{
					{
						Name: rcplatform.BuildApplyContainerName,
						State: corev1.ContainerState{
							Terminated: &corev1.ContainerStateTerminated{
								ExitCode:   1,
								Message:    "connection reset by peer",
								FinishedAt: metav1.NewTime(now.Add(-time.Hour)),
							},
						},
					},
				},
			},
		}
		require.NoError(t, controllerutil.SetControllerReference(env, buildPod, scheme))

		base := k8stest.NewFakeClientBuilder(t, env, envSpec, buildPod).
			WithStatusSubresource(env, buildPod).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, ReferenceIndexField, extractWorkspaceRefs).
			Build()
		// The manager crashes right after it deleted the failed Pod: no
		// status write after the delete reaches the API server.
		var deleted bool

		kubeClient := interceptor.NewClient(base, interceptor.Funcs{
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				if _, ok := obj.(*corev1.Pod); ok {
					deleted = true
				}

				return c.Delete(ctx, obj, opts...)
			},
			SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				if deleted {
					return stderrors.New("simulated crash after deleting the build Pod")
				}

				return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
			},
		})
		reconciler := &WorkspaceEnvironmentReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Clock:     clocktesting.NewFakeClock(now),
			Config:    workspacetest.NewManagerConfigStore(t),
		}

		_, _ = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(env)})

		require.True(t, deleted, "the pass deleted the failed build Pod")

		persisted := new(workspacesv1alpha1.WorkspaceEnvironment)
		require.NoError(t, base.Get(ctx, client.ObjectKeyFromObject(env), persisted))
		require.NotNil(t, persisted.Status.Build, "the attempt is written ahead of the delete")
		assert.Equal(t, int32(2), persisted.Status.Build.Attempt)
		assert.Equal(t, workspacesv1alpha1.EnvironmentBuildPhasePending, persisted.Status.Build.Phase)
	})
}

// ROOT CAUSE:
//
// startBuild, syncCommitSystemCapture, and ensureEditorPod built Linux Pods
// without setting BlockVolume=true when the backing PVC used volumeMode=Block.
// Kubelet rejected those Pods with FailedMount because a Block PVC cannot be
// mounted via a filesystem VolumeMount.
//
// The controller must pass BlockVolume=true whenever the build PVC or draft PVC
// uses PersistentVolumeBlock so rcplatform wires the mount-home Native Sidecar
// and VolumeDevice instead of a direct PVC VolumeMount.
func TestEnvironmentBlockVolumePods(t *testing.T) {
	t.Parallel()

	t.Run("wires mount-home sidecar on EnvSpec build Pod for Block volumeMode", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := workspacetest.NewScheme(t)
		blockMode := corev1.PersistentVolumeBlock

		env := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:       "block-build",
			Namespace:  testNamespace,
			UID:        types.UID("block-build-uid"),
			Generation: 1,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Scope: workspacesv1alpha1.EnvironmentScopePrefix,
				Image: testRuntimeImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass,
					Size:             resource.MustParse("10Gi"),
					VolumeMode:       &blockMode,
				},
				EnvSpec: &workspacesv1alpha1.EnvironmentEnvSpecSource{
					ConfigMapRef: corev1.ConfigMapKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{
							Name: "block-build-spec",
						},
						Key: workspacesv1alpha1.EnvironmentEnvSpecKey,
					},
				},
			},
		}
		specCM := &corev1.ConfigMap{
			Name:      "block-build-spec",
			Namespace: testNamespace,
			Data: map[string]string{
				workspacesv1alpha1.EnvironmentEnvSpecKey: testValidEnvSpec,
			},
		}

		kube := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(env, &corev1.PersistentVolumeClaim{}, &corev1.Pod{}).
			WithObjects(env, specCM).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, ReferenceIndexField, extractWorkspaceRefs).
			Build()
		reconciler := &WorkspaceEnvironmentReconciler{
			Client:    kube,
			APIReader: kube,
			Scheme:    scheme,
			Config:    workspacetest.NewManagerConfigStore(t),
		}

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(env)})
		require.NoError(t, err)

		pod := new(corev1.Pod)
		require.NoError(t, kube.Get(ctx, client.ObjectKey{
			Namespace: testNamespace,
			Name:      workspaceobj.EnvironmentBuildName(env.Name),
		}, pod))

		assert.True(t, rcplatform.PodUsesBlockHomeVolume(pod), "Block build Pod must wire the mount-home Native Sidecar")
		require.NotEmpty(t, pod.Spec.InitContainers)
		assert.Equal(t, "mount-home", pod.Spec.InitContainers[0].Name)
		assert.Contains(t, pod.Spec.InitContainers[0].Args, "--mount-path=/opt/rc/envs/block-build")
		require.Len(t, pod.Spec.InitContainers[0].VolumeDevices, 1)
		assert.Equal(t, rcplatform.HomeVolumeName, pod.Spec.InitContainers[0].VolumeDevices[0].Name)

		apply := pod.Spec.Containers[0]
		assert.Equal(t, "rc-mount-home", apply.VolumeMounts[0].Name)
		assert.Equal(t, "/opt/rc/envs", apply.VolumeMounts[0].MountPath)
		require.NotNil(t, apply.VolumeMounts[0].MountPropagation)
		assert.Equal(t, corev1.MountPropagationHostToContainer, *apply.VolumeMounts[0].MountPropagation)
	})

	t.Run("wires mount-home sidecar on commit system capture Pod for Block draft PVC", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := workspacetest.NewScheme(t)
		blockMode := corev1.PersistentVolumeBlock

		env := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:       "block-capture",
			Namespace:  testNamespace,
			UID:        types.UID("block-capture-uid"),
			Generation: 1,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image:  testRuntimeImage,
				Commit: 1,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass,
					Size:             resource.MustParse("10Gi"),
					VolumeMode:       &blockMode,
				},
				Distribution: &workspacesv1alpha1.EnvironmentDistribution{
					Image: &workspacesv1alpha1.EnvironmentImageDistribution{
						Repository: "registry.example.com/envs/block-capture",
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				CurrentRevision:        1,
				CurrentImage:           testRuntimeImage,
				CurrentVolumeClaimName: "block-capture-current-1",
				DraftVolumeClaimName:   "block-capture-draft-2",
			},
		}
		draft := environmentVolumeClaim(env, env.Status.DraftVolumeClaimName, env.Status.CurrentVolumeClaimName)
		require.NoError(t, controllerutil.SetControllerReference(env, draft, scheme))
		draft.Status.Phase = corev1.ClaimBound

		pendingSpec := "schemaVersion: envspec/v1\nplatform:\n  os: linux\n  arch: amd64\nbase:\n  image: ubuntu:24.04\nsystem:\n  packageManager: apt\n  packages:\n    - jq\n"
		pending := &corev1.ConfigMap{
			Name:      workspacesv1alpha1.EnvironmentPendingCommitName(env.Name),
			Namespace: testNamespace,
			Data: map[string]string{
				workspacesv1alpha1.EnvironmentEnvSpecKey: pendingSpec,
			},
		}
		// rcctl sets a non-controller owner reference.
		require.NoError(t, controllerutil.SetOwnerReference(env, pending, scheme))

		kube := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(env, draft, &corev1.Pod{}).
			WithObjects(env, draft, pending).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, ReferenceIndexField, extractWorkspaceRefs).
			Build()
		reconciler := &WorkspaceEnvironmentReconciler{
			Client:    kube,
			APIReader: kube,
			Scheme:    scheme,
			Config:    workspacetest.NewManagerConfigStore(t),
		}

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(env)})
		require.NoError(t, err)

		pod := new(corev1.Pod)
		require.NoError(t, kube.Get(ctx, client.ObjectKey{
			Namespace: testNamespace,
			Name:      workspaceobj.EnvironmentBuildName(env.Name),
		}, pod))

		assert.True(t, rcplatform.PodUsesBlockHomeVolume(pod), "commit capture Pod for Block draft PVC must wire the mount-home Native Sidecar")
		require.NotEmpty(t, pod.Spec.InitContainers)
		assert.Equal(t, "mount-home", pod.Spec.InitContainers[0].Name)
		assert.Equal(t, "rc-mount-home", pod.Spec.Containers[0].VolumeMounts[0].Name)
		assert.Equal(t, "/home", pod.Spec.Containers[0].VolumeMounts[0].MountPath)
	})

	t.Run("wires mount-home sidecar on editor Pod for Block draft PVC", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := workspacetest.NewScheme(t)
		blockMode := corev1.PersistentVolumeBlock

		env := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:       "block-editor",
			Namespace:  testNamespace,
			UID:        types.UID("block-editor-uid"),
			Generation: 1,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Scope: workspacesv1alpha1.EnvironmentScopePrefix,
				Image: testRuntimeImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass,
					Size:             resource.MustParse("10Gi"),
					VolumeMode:       &blockMode,
				},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				CurrentRevision:        1,
				CurrentImage:           testRuntimeImage,
				CurrentVolumeClaimName: "environment-block-editor-current-1",
				DraftVolumeClaimName:   volumeclaim.Name(volumeclaim.EnvironmentDraft, "block-editor", 2),
			},
		}
		current := environmentVolumeClaim(env, env.Status.CurrentVolumeClaimName, "")
		require.NoError(t, controllerutil.SetControllerReference(env, current, scheme))
		current.Status.Phase = corev1.ClaimBound

		draft := environmentVolumeClaim(env, env.Status.DraftVolumeClaimName, current.Name)
		require.NoError(t, controllerutil.SetControllerReference(env, draft, scheme))
		draft.Status.Phase = corev1.ClaimBound

		exec := &workspacesv1alpha1.WorkspaceExec{
			Name:      "edit-block-1",
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
					Name: env.Name,
				},
				Command: []string{testTrueValue},
			},
		}

		kube := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(env, current, draft, &corev1.Pod{}, exec).
			WithObjects(env, current, draft, exec).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, ReferenceIndexField, extractWorkspaceRefs).
			Build()
		reconciler := &WorkspaceEnvironmentReconciler{
			Client:    kube,
			APIReader: kube,
			Scheme:    scheme,
			Config:    workspacetest.NewManagerConfigStore(t),
		}

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(env)})
		require.NoError(t, err)

		editor := new(corev1.Pod)
		require.NoError(t, kube.Get(ctx, client.ObjectKey{
			Namespace: testNamespace,
			Name:      env.Name + "-editor",
		}, editor))

		assert.True(t, rcplatform.PodUsesBlockHomeVolume(editor), "Block editor Pod must wire the mount-home Native Sidecar")
		require.Len(t, editor.Spec.InitContainers, 2)
		assert.Equal(t, "mount-home", editor.Spec.InitContainers[0].Name)
		assert.Contains(t, editor.Spec.InitContainers[0].Args, "--mount-path=/opt/rc/envs/block-editor")
		assert.Equal(t, "rc-mount-home", editor.Spec.Containers[0].VolumeMounts[0].Name)
		assert.Equal(t, "/opt/rc/envs", editor.Spec.Containers[0].VolumeMounts[0].MountPath)
		require.NotNil(t, editor.Spec.Containers[0].VolumeMounts[0].MountPropagation)
		assert.Equal(t, corev1.MountPropagationHostToContainer, *editor.Spec.Containers[0].VolumeMounts[0].MountPropagation)
	})
}
