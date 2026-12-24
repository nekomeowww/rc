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
	"encoding/json"
	stderrors "errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/report"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/environmentbuild"
	"github.com/nekomeowww/rc/internal/objects/workspaces/environmentrevision"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// committingEnvironment returns an Environment named name with a bound,
// owned draft PVC and a commit request in flight.
func committingEnvironment(t *testing.T, name string) (*workspacesv1alpha1.WorkspaceEnvironment, []client.Object) {
	t.Helper()

	env := newRegressionEnvironment(name)
	env.Spec.Commit = 1
	env.Generation = 2
	env.Status.DraftVolumeClaimName = volumeclaim.Name(volumeclaim.EnvironmentDraft, name, 2)

	return env, []client.Object{
		boundClaim(t, env, env.Status.CurrentVolumeClaimName),
		boundClaim(t, env, env.Status.DraftVolumeClaimName),
	}
}

// ROOT CAUSE:
//
// readCommitSource trusted the pending commit ConfigMap by name. One that
// an earlier Environment of the same name left behind, before garbage
// collection removed it, was promoted into the new Environment's revision
// and then deleted.
//
// A pending commit ConfigMap that does not reference this Environment's UID
// now rejects the commit with InvalidPendingCommit and is left alone.
func TestCommitPendingOwnership(t *testing.T) {
	t.Parallel()

	t.Run("rejects a pending commit of an earlier Environment of the same name", func(t *testing.T) {
		t.Parallel()

		env, children := committingEnvironment(t, "commit-foreign-pending")
		earlier := env.DeepCopy()
		earlier.UID = "earlier-incarnation-uid"
		pending := pendingCommit(t, earlier, testValidEnvSpec)
		fixture := newRegressionFixture(t, env, append(children, pending)...)

		require.NoError(t, fixture.reconcile(fixture.reconciler(fixture.server)))

		persisted := fixture.environment()
		assert.Equal(t, int64(1), persisted.Status.CurrentRevision, "the foreign content is not promoted")
		assert.True(t, fixture.exists(new(corev1.ConfigMap), pending.Name), "the foreign ConfigMap is not deleted")

		committed := meta.FindStatusCondition(persisted.Status.Conditions, condCommitted)
		require.NotNil(t, committed)
		assert.Equal(t, workspacesv1alpha1.EnvironmentReasonInvalidPendingCommit, committed.Reason)
	})

	t.Run("accepts the pending commit rcctl wrote for this Environment", func(t *testing.T) {
		t.Parallel()

		env, children := committingEnvironment(t, "commit-own-pending")
		fixture := newRegressionFixture(t, env, append(children, pendingCommit(t, env, testValidEnvSpec))...)

		require.NoError(t, fixture.reconcile(fixture.reconciler(fixture.server)))

		persisted := fixture.environment()
		assert.Equal(t, int64(2), persisted.Status.CurrentRevision)
		rev := workspaceobj.FindEnvironmentRevision(persisted.Status, 2)
		require.NotNil(t, rev)
		assert.Equal(t, workspacesv1alpha1.ComputeEnvSpecDigest([]byte(testValidEnvSpec)), rev.EnvSpecDigest)
	})
}

// ROOT CAUSE:
//
// A promotion creates the revision ConfigMap, deletes the pending commit
// ConfigMap, and then writes status. After a crash between the delete and
// the status write, the restarted controller found no pending commit on the
// API server and looked for the revision ConfigMap only in the cache. When
// the cache had not delivered it yet, readCommitSource fell back to the
// previous revision's content. For a blank Environment that content is
// empty, so the commit was promoted without its EnvSpec and activation.
//
// readCommitSource now confirms on the API server that no recovery record
// exists before it inherits the previous revision's content.
func TestCommitRecovery(t *testing.T) {
	t.Parallel()

	t.Run("recovers the committed content the cache has not delivered", func(t *testing.T) {
		t.Parallel()

		env, children := committingEnvironment(t, "commit-recover-stale")
		content, err := workspaceobj.DecodeEnvironmentRevisionContent(pendingCommit(t, env, testValidEnvSpec))
		require.NoError(t, err)

		_, record, err := environmentrevision.Render(env, 2, env.Status.DraftVolumeClaimName, content)
		require.NoError(t, err)
		require.NotNil(t, record)
		owned(t, env, record)
		fixture := newRegressionFixture(t, env, append(children, record)...)

		// The cache of the restarted controller has not delivered the
		// revision ConfigMap the crashed pass created.
		stale := true
		cached := interceptor.NewClient(fixture.server, interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*corev1.ConfigMap); ok && stale && key.Name == record.Name {
					return apierrors.NewNotFound(corev1.Resource("configmaps"), key.Name)
				}

				return c.Get(ctx, key, obj, opts...)
			},
		})

		r := fixture.reconciler(cached)
		// The pass may end with an error, as creating the revision ConfigMap
		// the cache does not show conflicts, but it must not promote the
		// commit without its content.
		_ = fixture.reconcile(r)
		assertCommittedContent(t, fixture.environment(), record.Name, content.Digest())

		// Once the cache delivers the ConfigMap, the promotion completes.
		stale = false

		require.NoError(t, fixture.reconcile(r))

		rev := workspaceobj.FindEnvironmentRevision(fixture.environment().Status, 2)
		require.NotNil(t, rev, "the interrupted promotion completes")
		assertCommittedContent(t, fixture.environment(), record.Name, content.Digest())
	})
}

// assertCommittedContent checks that revision 2 of env, once recorded,
// holds the committed EnvSpec in the ConfigMap name.
func assertCommittedContent(t *testing.T, env *workspacesv1alpha1.WorkspaceEnvironment, name, digest string) {
	t.Helper()

	rev := workspaceobj.FindEnvironmentRevision(env.Status, 2)
	if rev == nil {
		return
	}

	require.NotNil(t, rev.EnvSpecRef, "the promoted revision keeps the committed EnvSpec")
	assert.Equal(t, name, rev.EnvSpecRef.Name)
	assert.Equal(t, digest, rev.EnvSpecDigest)
}

// succeededCapturePod returns a capture Pod of env for commit request 1 of
// content with digest, which published image.
func succeededCapturePod(t *testing.T, env *workspacesv1alpha1.WorkspaceEnvironment, digest, image string) *corev1.Pod {
	t.Helper()

	published, err := json.Marshal(report.BuildResult{
		Outcome:     report.OutcomeSucceeded,
		ResolvedEnv: &envspec.ResolvedEnv{Image: image},
	})
	require.NoError(t, err)
	applied, err := json.Marshal(builder.ApplyResult{})
	require.NoError(t, err)

	return owned(t, env, &corev1.Pod{
		Name:      workspaceobj.EnvironmentBuildName(env.Name),
		Namespace: env.Namespace,
		Annotations: map[string]string{
			environmentbuild.DigestAnnotation: digest,
			environmentbuild.CommitAnnotation: "1",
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
	})
}

// ROOT CAUSE:
//
// captureSystem matched the kept capture Pod to the commit only by the
// commit request annotation. When the pending commit ConfigMap was
// rewritten with other content under the same request, as a second
// `rcctl env commit` does before it increments spec.commit, the capture of
// the earlier content satisfied the commit, and the new content was
// promoted with an image captured from the old one.
//
// captureSystem now also requires the capture Pod's digest annotation to
// match the pending content, and replaces a Pod that captured other
// content.
func TestCommitCapture(t *testing.T) {
	t.Parallel()

	t.Run("does not promote content with an image captured from other content", func(t *testing.T) {
		t.Parallel()

		env, children := committingEnvironment(t, "commit-capture-digest")
		env.Spec.Distribution = &workspacesv1alpha1.EnvironmentDistribution{
			Image: &workspacesv1alpha1.EnvironmentImageDistribution{
				Repository: "registry.example.com/envs/capture",
			},
		}

		earlier, err := workspaceobj.DecodeEnvironmentRevisionContent(pendingCommit(t, env, regressionSystemSpecA))
		require.NoError(t, err)

		const imageA = "registry.example.com/envs/capture@sha256:aaaa"

		capture := succeededCapturePod(t, env, earlier.Digest(), imageA)
		fixture := newRegressionFixture(t, env, append(children, pendingCommit(t, env, regressionSystemSpecB), capture)...)

		_ = fixture.reconcile(fixture.reconciler(fixture.server))

		persisted := fixture.environment()
		if rev := workspaceobj.FindEnvironmentRevision(persisted.Status, 2); rev != nil {
			assert.NotEqual(t, imageA, rev.Image, "the revision of content B does not run the image captured from content A")
		}

		assert.NotEqual(t, imageA, persisted.Status.CurrentImage)

		pod := new(corev1.Pod)
		if fixture.exists(pod, capture.Name) {
			assert.NotEqual(t, earlier.Digest(), pod.Annotations[environmentbuild.DigestAnnotation], "the capture of content A is replaced")
		}
	})
}

// ROOT CAUSE:
//
// In commit promotion, the controller created the immutable revision ConfigMap
// without recording capturedImage, deleted the pending commit ConfigMap, and
// then updated status. If the status patch failed or crashed between deleting
// pending and persisting status, the next reconcile recovered existingRev with
// capturedImage="" — permanently losing the captured image for that revision.
//
// Persist capturedImage in an annotation on the revision ConfigMap when
// creating the revision, and recover it in ReadCommitSource.
func TestCommitRecoveryAndBuildPromotion(t *testing.T) {
	t.Parallel()

	t.Run("preserves capturedImage across crash recovery when status update fails after revision creation", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := workspacetest.NewScheme(t)

		const captured = "registry.example.com/captured:rev1"

		rev1CM := &corev1.ConfigMap{
			Name:      workspaceobj.EnvironmentRevisionConfigMapName("capture-env", 1),
			Namespace: testNamespace,
			Data: map[string]string{
				workspacesv1alpha1.EnvironmentEnvSpecKey: testValidEnvSpec,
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

		// The controller creates revision ConfigMaps and controls them.
		require.NoError(t, controllerutil.SetControllerReference(env, rev1CM, scheme))

		draftPVC := &corev1.PersistentVolumeClaim{
			Name:      "capture-env-draft",
			Namespace: testNamespace,
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       testEnvKind,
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
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, ReferenceIndexField, extractWorkspaceRefs).
			Build()

		statusPatchCalls := 0
		wrappedClient := interceptor.NewClient(baseClient, interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				if sub == testStatusSub {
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
			Config:    workspacetest.NewManagerConfigStore(t),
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
	// Both commit promotion and EnvSpec build promotion unconditionally
	// assigned Status.CurrentImage to RunnerImage() even when the promoted
	// revision recorded a captured image on entry.Image.
	//
	// Prefer entry.Image when non-empty, falling back to RunnerImage().
	t.Run("records captured image in Status.CurrentImage on build promotion", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := workspacetest.NewScheme(t)

		const (
			baseRunner = "registry.example.com/rc/runner:base"
			captured   = "registry.example.com/envs/built@sha256:def456"
		)

		envSpecCM := &corev1.ConfigMap{
			Name:      "built-captured-envspec",
			Namespace: testNamespace,
			Data: map[string]string{
				workspacesv1alpha1.EnvironmentEnvSpecKey: testValidEnvSpec,
			},
		}
		digest := workspacesv1alpha1.ComputeEnvSpecDigest([]byte(testValidEnvSpec))

		env := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:       "built-captured",
			Namespace:  testNamespace,
			UID:        "built-captured-uid",
			Generation: 2,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image: baseRunner,
				EnvSpec: &workspacesv1alpha1.EnvironmentEnvSpecSource{
					ConfigMapRef: corev1.ConfigMapKeySelector{
						Name: envSpecCM.Name,
						Key:  workspacesv1alpha1.EnvironmentEnvSpecKey,
					},
				},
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

		builtClaim := environmentVolumeClaim(env, "built-captured-current-2", "")
		require.NoError(t, controllerutil.SetControllerReference(env, builtClaim, scheme))
		builtClaim.Status.Phase = corev1.ClaimBound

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
				environmentbuild.DigestAnnotation: digest,
				environmentbuild.ClaimAnnotation:  builtClaim.Name,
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

		require.NoError(t, controllerutil.SetControllerReference(env, buildPod, scheme))

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, ReferenceIndexField, extractWorkspaceRefs).
			WithStatusSubresource(env, buildPod, builtClaim).
			WithObjects(env, envSpecCM, buildPod, builtClaim).
			Build()

		reconciler := &WorkspaceEnvironmentReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Config:    workspacetest.NewManagerConfigStore(t),
		}

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(env)})
		require.NoError(t, err)

		updated := new(workspacesv1alpha1.WorkspaceEnvironment)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(env), updated))
		assert.Equal(t, int64(2), updated.Status.CurrentRevision)
		assert.Equal(t, captured, updated.Status.CurrentImage, "Status.CurrentImage must reflect the captured image of the built revision")
	})
}
