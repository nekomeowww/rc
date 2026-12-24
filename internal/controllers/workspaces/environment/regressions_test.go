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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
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
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/environmentbuild"
	"github.com/nekomeowww/rc/internal/objects/workspaces/environmentrevision"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// regressionFixture is a WorkspaceEnvironment and the children a test
// starts from, on a fake API server.
type regressionFixture struct {
	t      *testing.T
	scheme *runtime.Scheme
	env    *workspacesv1alpha1.WorkspaceEnvironment
	// server is the fake API server. Tests read the outcome from it.
	server client.WithWatch
}

const regressionEnvSpecConfigMap = "regression-envspec"

// newRegressionEnvironment returns a WorkspaceEnvironment named name whose
// current revision is the bound, blank revision 1.
func newRegressionEnvironment(name string) *workspacesv1alpha1.WorkspaceEnvironment {
	current := volumeclaim.Name(volumeclaim.EnvironmentCurrent, name, 1)

	return &workspacesv1alpha1.WorkspaceEnvironment{
		Name:       name,
		Namespace:  testNamespace,
		UID:        types.UID(name + "-uid"),
		Generation: 1,
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			Image: testRuntimeImage,
			Storage: workspacesv1alpha1.PersistentStorageSpec{
				StorageClassName: testStorageClass,
				Size:             resource.MustParse("10Gi"),
			},
		},
		Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
			ObservedGeneration:     1,
			CurrentRevision:        1,
			CurrentImage:           testRuntimeImage,
			CurrentVolumeClaimName: current,
			Revisions: []workspacesv1alpha1.EnvironmentRevision{
				{
					Revision:        1,
					VolumeClaimName: current,
				},
			},
		},
	}
}

func withRegressionEnvSpec(env *workspacesv1alpha1.WorkspaceEnvironment) {
	env.Spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{
		ConfigMapRef: corev1.ConfigMapKeySelector{
			Name: regressionEnvSpecConfigMap,
			Key:  workspacesv1alpha1.EnvironmentEnvSpecKey,
		},
	}
}

func newRegressionFixture(t *testing.T, env *workspacesv1alpha1.WorkspaceEnvironment, objs ...client.Object) *regressionFixture {
	t.Helper()

	scheme := workspacetest.NewScheme(t)

	all := append([]client.Object{env}, objs...)
	server := fake.NewClientBuilder().
		WithScheme(scheme).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
		WithIndex(&workspacesv1alpha1.Workspace{}, ReferenceIndexField, extractWorkspaceRefs).
		WithStatusSubresource(env, &corev1.PersistentVolumeClaim{}, &corev1.Pod{}, &workspacesv1alpha1.Workspace{}).
		WithObjects(all...).
		Build()

	return &regressionFixture{
		t:      t,
		scheme: scheme,
		env:    env,
		server: server,
	}
}

// owned sets env as the controller of obj and returns obj.
func owned[T client.Object](t *testing.T, env *workspacesv1alpha1.WorkspaceEnvironment, obj T) T {
	t.Helper()
	require.NoError(t, controllerutil.SetControllerReference(env, obj, workspacetest.NewScheme(t)))

	return obj
}

// boundClaim returns a bound PVC named name of env's storage shape.
func boundClaim(t *testing.T, env *workspacesv1alpha1.WorkspaceEnvironment, name string) *corev1.PersistentVolumeClaim {
	t.Helper()

	claim := owned(t, env, environmentVolumeClaim(env, name, ""))
	claim.Status.Phase = corev1.ClaimBound

	return claim
}

func regressionEnvSpecSource() *corev1.ConfigMap {
	return &corev1.ConfigMap{
		Name:      regressionEnvSpecConfigMap,
		Namespace: testNamespace,
		Data: map[string]string{
			workspacesv1alpha1.EnvironmentEnvSpecKey: testValidEnvSpec,
		},
	}
}

// succeededBuildPod returns a build Pod of env that built testValidEnvSpec
// onto the PVC claimName and reported its result.
func succeededBuildPod(t *testing.T, env *workspacesv1alpha1.WorkspaceEnvironment, claimName string) *corev1.Pod {
	t.Helper()

	applied, err := json.Marshal(builder.ApplyResult{})
	require.NoError(t, err)

	return owned(t, env, &corev1.Pod{
		Name:      workspaceobj.EnvironmentBuildName(env.Name),
		Namespace: env.Namespace,
		Annotations: map[string]string{
			environmentbuild.DigestAnnotation: workspacesv1alpha1.ComputeEnvSpecDigest([]byte(testValidEnvSpec)),
			environmentbuild.ClaimAnnotation:  claimName,
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodSucceeded,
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

// reconciler returns a reconciler that reads the cache through cached and
// the API server through the fake server.
func (f *regressionFixture) reconciler(cached client.Client) *WorkspaceEnvironmentReconciler {
	return &WorkspaceEnvironmentReconciler{
		Client:    cached,
		APIReader: f.server,
		Scheme:    f.scheme,
		Config:    workspacetest.NewManagerConfigStore(f.t),
	}
}

func (f *regressionFixture) reconcile(r *WorkspaceEnvironmentReconciler) error {
	_, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.env)})

	return err
}

func (f *regressionFixture) environment() *workspacesv1alpha1.WorkspaceEnvironment {
	f.t.Helper()

	env := new(workspacesv1alpha1.WorkspaceEnvironment)
	require.NoError(f.t, f.server.Get(context.Background(), client.ObjectKeyFromObject(f.env), env))

	return env
}

// exists reports whether the API server has obj's kind named name.
func (f *regressionFixture) exists(obj client.Object, name string) bool {
	f.t.Helper()

	err := f.server.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: name}, obj)
	if apierrors.IsNotFound(err) {
		return false
	}

	require.NoError(f.t, err)

	return true
}

func TestPruneRevisions(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// pruneRevisions ran in the same pass that promoted a build, on the
	// in-memory status. It collected the blank revision 1 and deleted its
	// PVC before the status write that records revision 2. When that write
	// lost a conflict to a spec update that removed spec.envSpec, the
	// persisted status still named revision 1 as current, its PVC was gone,
	// and StorageReady reported VolumeClaimLost for good.
	//
	// pruneRevisions now waits for a pass whose persisted status already
	// holds the current revision.
	t.Run("keeps the previous current PVC until the promotion is persisted", func(t *testing.T) {
		t.Parallel()

		env := newRegressionEnvironment("prune-promotion")
		withRegressionEnvSpec(env)
		current := boundClaim(t, env, env.Status.CurrentVolumeClaimName)
		built := boundClaim(t, env, volumeclaim.Name(volumeclaim.EnvironmentBuild, env.Name, 2))
		fixture := newRegressionFixture(t, env, regressionEnvSpecSource(), current, built, succeededBuildPod(t, env, built.Name))

		conflicted := false
		cached := interceptor.NewClient(fixture.server, interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				if sub == testStatusSub && !conflicted {
					conflicted = true
					// A user removes spec.envSpec while the pass runs.
					latest := new(workspacesv1alpha1.WorkspaceEnvironment)
					require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(obj), latest))
					latest.Spec.EnvSpec = nil
					require.NoError(t, c.Update(ctx, latest))
				}

				return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
			},
		})
		r := fixture.reconciler(cached)

		_ = fixture.reconcile(r)

		require.True(t, conflicted, "the status write of the promotion conflicted")
		assert.Equal(t, int64(1), fixture.environment().Status.CurrentRevision, "the promotion was not persisted")

		require.NoError(t, fixture.reconcile(r))

		assert.True(t, fixture.exists(new(corev1.PersistentVolumeClaim), current.Name), "the PVC of the persisted current revision is kept")

		storage := meta.FindStatusCondition(fixture.environment().Status.Conditions, condStorageReady)
		require.NotNil(t, storage)
		assert.NotEqual(t, workspacesv1alpha1.ReasonVolumeClaimLost, storage.Reason)
	})
}

// ROOT CAUSE:
//
// pruneRevisions read Workspace pins only from the informer cache. A
// Workspace whose status already pinned a revision, but whose update the
// cache had not delivered yet, looked unpinned, and the revision's PVC and
// ConfigMap were deleted for good.
//
// pruneRevisions now confirms the pins on the API server before it deletes
// anything.
func TestPruneRevisionsPins(t *testing.T) {
	t.Parallel()

	t.Run("keeps a revision whose pin the cache has not seen", func(t *testing.T) {
		t.Parallel()

		env := newRegressionEnvironment("prune-stale-pin")
		blank := env.Status.CurrentVolumeClaimName
		next := volumeclaim.Name(volumeclaim.EnvironmentDraft, env.Name, 2)
		env.Status.CurrentRevision = 2
		env.Status.CurrentVolumeClaimName = next
		env.Status.Revisions = append(env.Status.Revisions, workspacesv1alpha1.EnvironmentRevision{
			Revision:        2,
			VolumeClaimName: next,
		})

		workspace := &workspacesv1alpha1.Workspace{
			Name:      "pinning",
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Environments: []workspacesv1alpha1.WorkspaceEnvironmentReference{
					{Name: env.Name},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				Environments: []workspacesv1alpha1.PinnedEnvironment{
					{Name: env.Name, Revision: 1},
				},
			},
		}
		fixture := newRegressionFixture(t, env, boundClaim(t, env, blank), boundClaim(t, env, next), workspace)

		// The cache has not delivered the Workspace yet.
		cached := interceptor.NewClient(fixture.server, interceptor.Funcs{
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				if _, ok := list.(*workspacesv1alpha1.WorkspaceList); ok {
					return nil
				}

				return c.List(ctx, list, opts...)
			},
		})

		require.NoError(t, fixture.reconcile(fixture.reconciler(cached)))

		assert.True(t, fixture.exists(new(corev1.PersistentVolumeClaim), blank), "the pinned revision keeps its PVC")
		assert.NotNil(t, workspaceobj.FindEnvironmentRevision(fixture.environment().Status, 1), "the pinned revision stays recorded")
	})
}

// activeEdit returns a running WorkspaceExec that targets env.
func activeEdit(env *workspacesv1alpha1.WorkspaceEnvironment) *workspacesv1alpha1.WorkspaceExec {
	return &workspacesv1alpha1.WorkspaceExec{
		Name:      env.Name + "-edit",
		Namespace: env.Namespace,
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
				Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
				Name: env.Name,
			},
			Command:      []string{"true"},
			DesiredState: workspacesv1alpha1.WorkspaceExecDesiredStateRunning,
		},
		Status: workspacesv1alpha1.WorkspaceExecStatus{
			Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning,
		},
	}
}

// ROOT CAUSE:
//
// ensureDraft records the draft PVC name in status before it checks the
// owner, so a foreign PVC with the draft's name ends up in
// status.draftVolumeClaimName while DraftReady reports VolumeClaimConflict.
// ResizeStorage needs only StorageReady and expanded that foreign PVC to
// spec.storage.size.
//
// ResizeStorage now expands only a draft PVC this Environment controls.
func TestResizeStorage(t *testing.T) {
	t.Parallel()

	t.Run("does not expand a foreign PVC with the draft's name", func(t *testing.T) {
		t.Parallel()

		env := newRegressionEnvironment("resize-foreign-draft")
		current := boundClaim(t, env, env.Status.CurrentVolumeClaimName)
		foreign := environmentVolumeClaim(env, volumeclaim.Name(volumeclaim.EnvironmentDraft, env.Name, 2), env.Status.CurrentVolumeClaimName)
		foreign.OwnerReferences = nil
		foreign.Status.Phase = corev1.ClaimBound
		env.Spec.Storage.Size = resource.MustParse("20Gi")
		fixture := newRegressionFixture(t, env, current, foreign, activeEdit(env))

		require.NoError(t, fixture.reconcile(fixture.reconciler(fixture.server)))

		draftReady := meta.FindStatusCondition(fixture.environment().Status.Conditions, condDraftReady)
		require.NotNil(t, draftReady)
		assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimConflict, draftReady.Reason, "the foreign PVC is reported")

		persisted := new(corev1.PersistentVolumeClaim)
		require.True(t, fixture.exists(persisted, foreign.Name))
		size := persisted.Spec.Resources.Requests[corev1.ResourceStorage]
		assert.Equal(t, "10Gi", size.String(), "the foreign PVC keeps its size")
	})
}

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

// pendingCommit returns the pending commit ConfigMap of env, as rcctl writes
// it, with envSpec.
func pendingCommit(t *testing.T, env *workspacesv1alpha1.WorkspaceEnvironment, envSpec string) *corev1.ConfigMap {
	t.Helper()

	activation, err := json.Marshal(workspacesv1alpha1.EnvironmentActivation{})
	require.NoError(t, err)

	pending := &corev1.ConfigMap{
		Name:      workspacesv1alpha1.EnvironmentPendingCommitName(env.Name),
		Namespace: env.Namespace,
		Labels: map[string]string{
			workspacesv1alpha1.EnvironmentLabel: env.Name,
		},
		Data: map[string]string{
			workspacesv1alpha1.EnvironmentEnvSpecKey:    envSpec,
			workspacesv1alpha1.EnvironmentActivationKey: string(activation),
		},
	}
	// rcctl sets a non-controller owner reference.
	require.NoError(t, controllerutil.SetOwnerReference(env, pending, workspacetest.NewScheme(t)))

	return pending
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
// actRevisionReady recorded an activation-only revision on the blank
// revision's PVC while the first build of spec.envSpec was still
// outstanding. The new revision 2 was no longer the blank revision, so
// RevisionReady reported Built and Ready became True although Built was
// False with EnvSpecNotFound and nothing was ever built.
//
// actRevisionReady no longer records an activation-only revision while an
// EnvSpec Environment only has its blank revision.
func TestRevisionReady(t *testing.T) {
	t.Parallel()

	t.Run("records no activation revision before the first build", func(t *testing.T) {
		t.Parallel()

		env := newRegressionEnvironment("activation-before-build")
		withRegressionEnvSpec(env)
		env.Spec.PathPrepend = []string{"/opt/tools/bin"}
		fixture := newRegressionFixture(t, env, boundClaim(t, env, env.Status.CurrentVolumeClaimName))
		r := fixture.reconciler(fixture.server)

		for range 2 {
			require.NoError(t, fixture.reconcile(r))
		}

		persisted := fixture.environment()
		assert.Equal(t, int64(1), persisted.Status.CurrentRevision, "the blank revision stays current")

		built := meta.FindStatusCondition(persisted.Status.Conditions, condBuilt)
		require.NotNil(t, built)
		assert.Equal(t, workspacesv1alpha1.EnvironmentReasonEnvSpecNotFound, built.Reason)
		assert.False(t, meta.IsStatusConditionTrue(persisted.Status.Conditions, condRevisionReady), "nothing was built")
		assert.False(t, meta.IsStatusConditionTrue(persisted.Status.Conditions, condReady), "nothing was built")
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

const (
	regressionSystemSpecA = "schemaVersion: envspec/v1\nplatform:\n  os: linux\n  arch: amd64\nbase:\n  image: ubuntu:24.04\nsystem:\n  packageManager: apt\n  packages:\n    - curl\n"
	regressionSystemSpecB = "schemaVersion: envspec/v1\nplatform:\n  os: linux\n  arch: amd64\nbase:\n  image: ubuntu:24.04\nsystem:\n  packageManager: apt\n  packages:\n    - jq\n"
)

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
// readRevisionContent decoded the revision ConfigMap it found by name
// without checking its owner. After the immutable revision ConfigMap was
// deleted and an unrelated ConfigMap created under its name, an
// activation-only revision or an inherited commit recorded the unrelated
// ConfigMap's EnvSpec as revision content.
//
// readRevisionContent now refuses a revision ConfigMap this Environment
// does not control.
func TestReadRevisionContent(t *testing.T) {
	t.Parallel()

	t.Run("does not record content of a foreign ConfigMap with a revision's name", func(t *testing.T) {
		t.Parallel()

		env := newRegressionEnvironment("revision-foreign-content")
		content, err := workspaceobj.DecodeEnvironmentRevisionContent(pendingCommit(t, env, testValidEnvSpec))
		require.NoError(t, err)

		entry, record, err := environmentrevision.Render(env, 1, env.Status.CurrentVolumeClaimName, content)
		require.NoError(t, err)

		env.Status.Revisions = []workspacesv1alpha1.EnvironmentRevision{entry}
		env.Status.Activation = entry.Activation.DeepCopy()
		env.Spec.PathPrepend = []string{"/opt/tools/bin"}

		// The revision ConfigMap was replaced by one this Environment does
		// not control.
		foreign := record.DeepCopy()
		foreign.Data[workspacesv1alpha1.EnvironmentEnvSpecKey] = regressionSystemSpecA
		fixture := newRegressionFixture(t, env, boundClaim(t, env, env.Status.CurrentVolumeClaimName), foreign)

		_ = fixture.reconcile(fixture.reconciler(fixture.server))

		foreignContent, err := workspaceobj.DecodeEnvironmentRevisionContent(foreign)
		require.NoError(t, err)

		for _, rev := range fixture.environment().Status.Revisions {
			assert.NotEqual(t, foreignContent.Digest(), rev.EnvSpecDigest, "revision %d does not hold the foreign EnvSpec", rev.Revision)
		}
	})
}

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
