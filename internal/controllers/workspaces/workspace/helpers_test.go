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
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clocktesting "k8s.io/utils/clock/testing"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/environmentclaims"
	"github.com/nekomeowww/rc/internal/models/warmpods"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex/reconcilextest"
)

const (
	testNamespace            = "development"
	testWorkspaceName        = "coding"
	testStorageClass         = "clone-capable"
	testTrueValue            = "true"
	testRuntimeImage         = "workspace:test"
	testRunnerImage          = workspacetest.DefaultRunnerImage
	testWorkspaceReadyReason = workspaceobj.ReasonWorkspaceReady

	repositoryRootMountPath = "/repository"
	reasonNotReady          = workspaceobj.ReasonNotReady
	reasonProvisioning      = workspaceobj.ReasonProvisioning
	warmPoolStateClaimed    = warmpods.StateClaimed

	reasonDockerVolumeProvisioning     = "DockerVolumeProvisioning"
	reasonSystemReplayUnavailable      = workspaceobj.ReasonSystemReplayUnavailable
	reasonEnvironmentVolumePending     = workspaceobj.ReasonEnvironmentVolumePending
	reasonEnvironmentMountPathConflict = workspaceobj.ReasonEnvironmentMountPathConflict
	environmentClaimPendingTimeout     = 5 * time.Minute

	admissionRetryInitial = 5 * time.Second
	admissionRetryMax     = time.Minute

	executionTargetIndex = workspaceexecs.TargetIndex
)

func newTestScheme(tb testing.TB) *runtime.Scheme {
	tb.Helper()

	return workspacetest.NewScheme(tb)
}

func newTestManagerConfigStore(tb testing.TB, mutate ...func(*managerconfig.ManagerConfig)) *managerconfig.Store {
	tb.Helper()

	return workspacetest.NewManagerConfigStore(tb, mutate...)
}

func executionTargetNames(object client.Object) []string {
	return workspaceexecs.ExtractTargetNames(object)
}

func testRCPlatform(t *testing.T) podspec.Runtime {
	t.Helper()

	platform, err := podspec.Resolve(podspec.Target{})
	require.NoError(t, err)

	return platform
}

func environmentEditorPod(environment *workspacesv1alpha1.WorkspaceEnvironment, draftClaimName string) (*corev1.Pod, error) {
	return workspaceobj.NewEditorPod(environment, draftClaimName, environment.EditorImage(), testRCKubeImage)
}

func environmentVolumeClaim(environment *workspacesv1alpha1.WorkspaceEnvironment, name string, source string) *corev1.PersistentVolumeClaim {
	return environmentclaims.New(environment, environmentclaims.Inputs{
		Name:             name,
		SourceClaimName:  source,
		VolumeMode:       environment.Spec.Storage.VolumeModeOrDefault(),
		StorageClassName: environment.Spec.Storage.StorageClassName,
	})
}

// withClients returns a new WorkspaceReconciler with the configuration of r
// on other clients. A reconciler builds its runner once, so a test that
// changes clients starts a new one, as a manager restart would: the new one
// has no expectations or stale-read records.
func withClients(r *WorkspaceReconciler, cached client.Client, live client.Reader) *WorkspaceReconciler {
	return &WorkspaceReconciler{
		Client:               cached,
		APIReader:            live,
		Scheme:               r.Scheme,
		StorageArchive:       r.StorageArchive,
		StorageArchiveClient: r.StorageArchiveClient,
		Metrics:              r.Metrics,
		Clock:                r.Clock,
		Config:               r.Config,
		RolloutMetrics:       r.RolloutMetrics,
		ConfigReloadEvents:   r.ConfigReloadEvents,
		EventRecorder:        r.EventRecorder,
		History:              r.History,
		Activity:             r.Activity,
	}
}

type recordingProcessRuntime struct {
	startedTarget  processwire.Target
	startedRequest processwire.StartRequest
	stoppedTarget  processwire.Target
	stoppedID      string
	startState     processwire.State
	inspectState   processwire.State
	stopState      processwire.State
}

func (processRuntime *recordingProcessRuntime) Start(_ context.Context, target processwire.Target, request processwire.StartRequest) (processwire.State, error) {
	processRuntime.startedTarget = target
	processRuntime.startedRequest = request

	return processRuntime.startState, nil
}

func (processRuntime *recordingProcessRuntime) Inspect(context.Context, processwire.Target, string) (processwire.State, error) {
	return processRuntime.inspectState, nil
}

func (processRuntime *recordingProcessRuntime) Stop(_ context.Context, target processwire.Target, id string) (processwire.State, error) {
	processRuntime.stoppedTarget = target
	processRuntime.stoppedID = id

	return processRuntime.stopState, nil
}

// withRetentionDefaults fills the collaborators a retention test does not
// care about, so a test can build the reconciler from its clients alone.
func withRetentionDefaults(t *testing.T, r *WorkspaceReconciler) *WorkspaceReconciler {
	t.Helper()

	if r.Config == nil {
		r.Config = newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
			cfg.Needy.Image = "registry.example.com/needy:test"
		})
	}

	if r.Scheme == nil {
		r.Scheme = newTestScheme(t)
	}

	return r
}

const (
	// testHoldFinalizer keeps a test object terminating.
	testHoldFinalizer = "example.com/hold"
	// testGatewayConfigMap names the data plane gateway ConfigMap of tests.
	testGatewayConfigMap = "gateway"

	stageStatus   = "status"
	actionSuspend = "suspend"
)

func newWorktreeIndexObject() client.Object { return new(repositoriesv1alpha1.Worktree) }

func newLeaseIndexObject() client.Object { return new(coordinationv1.Lease) }

// asRejection returns the condition a domain call blocked on.
func asRejection(err error) (*conditions.BlockedError, bool) {
	return conditions.AsBlockedError(err)
}

type admissionFixture struct {
	ctx        context.Context
	client     client.WithWatch
	reconciler *WorkspaceReconciler
	workspace  *workspacesv1alpha1.Workspace
	clock      *clocktesting.FakeClock
	// reject, when set, is returned for creates of matching objects.
	reject  func(client.Object) error
	creates int
}

func (fixture *admissionFixture) reconcile(t *testing.T) reconcile.Result {
	t.Helper()

	result, err := fixture.reconciler.Reconcile(fixture.ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(fixture.workspace)})
	require.NoError(t, err)
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), fixture.workspace))

	return result
}

func (fixture *admissionFixture) ready(t *testing.T) *metav1.Condition {
	t.Helper()

	condition := meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
	require.NotNil(t, condition)

	return condition
}

func newAdmissionFixture(t *testing.T, homeBound bool) *admissionFixture {
	t.Helper()

	scheme := newTestScheme(t)

	ws := &workspacesv1alpha1.Workspace{
		Name:       "quota",
		Namespace:  testNamespace,
		UID:        "quota-workspace-uid",
		Finalizers: []string{workspaceFinalizer},
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			Image:        testRuntimeImage,
			Storage: &workspacesv1alpha1.PersistentStorageSpec{
				StorageClassName: testStorageClass,
				Size:             resource.MustParse("1Gi"),
			},
		},
	}

	objects := []client.Object{ws}

	if homeBound {
		objects = append(objects, &corev1.PersistentVolumeClaim{
			Name:            ws.Name,
			Namespace:       ws.Namespace,
			OwnerReferences: []metav1.OwnerReference{{UID: ws.UID, Controller: new(true)}},
			Status:          corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		})
	}

	base := fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(ws, &corev1.PersistentVolumeClaim{}, &corev1.Pod{}, &workspacesv1alpha1.WorkspaceExec{}).
		WithObjects(objects...).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
		Build()
	fixture := &admissionFixture{
		ctx:       context.Background(),
		client:    base,
		workspace: ws,
		clock:     clocktesting.NewFakeClock(time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)),
	}
	kubeClient := interceptor.NewClient(base, interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if fixture.reject != nil {
				err := fixture.reject(obj)
				if err != nil {
					fixture.creates++
					return err
				}
			}

			return c.Create(ctx, obj, opts...)
		},
	})
	fixture.reconciler = &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, Config: newTestManagerConfigStore(t), Clock: fixture.clock}
	fixture.reconciler.ensureCollaborators()

	return fixture
}

// countStatusWrites wraps base and counts status subresource writes.
func countStatusWrites(base client.WithWatch, writes *int) client.WithWatch {
	return interceptor.NewClient(base, interceptor.Funcs{
		SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
			*writes++
			return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
		},
		SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			*writes++
			return c.SubResource(sub).Update(ctx, obj, opts...)
		},
	})
}

func resolveTestWorkspaceConfig(
	tb testing.TB,
	r *WorkspaceReconciler,
	ctx context.Context,
	ws *workspacesv1alpha1.Workspace,
) workspaceobj.ReconciledManagerConfig {
	tb.Helper()

	cfg, err := r.resolveManagerConfig(ctx, ws)
	require.NoError(tb, err)

	return cfg
}

func resolveTestWarmPoolConfig(
	tb testing.TB,
	store *managerconfig.Store,
	pool *workspacesv1alpha1.WorkspaceWarmPool,
) workspaceobj.ReconciledManagerConfig {
	tb.Helper()

	target, err := store.ResolveForWarmPool(tb.Context(), pool, nil)
	require.NoError(tb, err)

	return workspaceobj.ReconcileHomeConfig(target, archiveobj.Config{})
}

func newTestWorkspaceManagerConfig(
	tb testing.TB,
	ws *workspacesv1alpha1.Workspace,
	mutate ...func(*managerconfig.ManagerConfig),
) workspaceobj.ReconciledManagerConfig {
	tb.Helper()

	store := newTestManagerConfigStore(tb, mutate...)

	target, err := store.ResolveForWorkspace(tb.Context(), ws, nil)
	require.NoError(tb, err)

	return workspaceobj.ReconcileHomeConfig(target, archiveobj.Config{})
}

func withTestStorageArchive(archive archiveobj.Config) func(*managerconfig.ManagerConfig) {
	return func(cfg *managerconfig.ManagerConfig) {
		sa := managerconfig.StorageArchiveConfig{
			ClusterName:       archive.ClusterName,
			Bucket:            archive.DefaultBucket,
			Region:            archive.DefaultRegion,
			Endpoint:          archive.Endpoint,
			AccessRoleARN:     archive.AccessRoleARN,
			BlockArchiveImage: archive.BlockArchiveImage,
			HoldImage:         archive.HoldImage,
			Format:            archive.Format,
			RestoreMode:       archive.RestoreMode,
		}
		if archive.DisableTLS {
			sa.DisableTLS = new(true)
		}
		if archive.DefaultAfterSuspended != 0 {
			sa.AfterSuspended = &metav1.Duration{Duration: archive.DefaultAfterSuspended}
		}
		if archive.SessionDuration != 0 {
			sa.SessionDuration = &metav1.Duration{Duration: archive.SessionDuration}
		}
		if archive.RestoreParallel != 0 {
			sa.RestoreParallel = new(archive.RestoreParallel)
		}

		kopia := managerconfig.KopiaConfig{
			Image:     archive.KopiaImage,
			Resources: archive.KopiaResources.DeepCopy(),
			TmpfsSize: archive.KopiaTmpfsSize,
			ExtraArgs: archive.KopiaExtraArgs,
			ExtraEnvs: archive.KopiaExtraEnvs,
		}
		if archive.KopiaContentCacheMB != 0 {
			kopia.ContentCacheMB = new(archive.KopiaContentCacheMB)
		}
		if archive.KopiaMetadataCacheMB != 0 {
			kopia.MetadataCacheMB = new(archive.KopiaMetadataCacheMB)
		}
		if kopia.Image != "" || kopia.Resources != nil || kopia.ContentCacheMB != nil || kopia.MetadataCacheMB != nil || kopia.TmpfsSize != nil || len(kopia.ExtraArgs) > 0 || len(kopia.ExtraEnvs) > 0 {
			sa.Kopia = &kopia
		}

		cfg.StorageArchive = sa
	}
}

const (
	lifecycleRepositoryTestName = "repository"
	lifecycleToolTestName       = "tool"
	testRCKubeImage             = "ghcr.io/example/rc/rc-kube:test"
)

const (
	testHomeEnvironment        = "ubuntu-dev"
	testEnvironmentReadyReason = "EnvironmentReady"
)

func revisionPVC(t *testing.T, scheme *runtime.Scheme, env *workspacesv1alpha1.WorkspaceEnvironment, name string) *corev1.PersistentVolumeClaim {
	t.Helper()

	if env.UID == "" {
		env.UID = types.UID(env.Name + "-uid")
	}

	claim := environmentVolumeClaim(env, name, "")
	require.NoError(t, controllerutil.SetControllerReference(env, claim, scheme))

	return claim
}

func requestFor(ws *workspacesv1alpha1.Workspace) reconcile.Request {
	return reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)}
}

func lifecycleWorkspace(now time.Time) *workspacesv1alpha1.Workspace {
	return &workspacesv1alpha1.Workspace{
		Name: "lifecycle", Namespace: testNamespace, UID: "lifecycle-uid", CreationTimestamp: metav1.NewTime(now.Add(-2 * time.Hour)), Finalizers: []string{workspaceFinalizer},
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState:         workspacesv1alpha1.WorkspaceDesiredStateRunning,
			Image:                testRuntimeImage,
			Storage:              &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
			IdleTimeout:          &metav1.Duration{Duration: time.Hour},
			DeleteAfterSuspended: &metav1.Duration{Duration: time.Hour},
		},
	}
}

// runningWorkspace is Ready since readySince. Its Pod is a placeholder:
// newRetentionTestClient replaces it with a real Ready runtime Pod.
func runningWorkspace(name string, readySince time.Time) (*workspacesv1alpha1.Workspace, *corev1.Pod) {
	ws := &workspacesv1alpha1.Workspace{
		Name:              name,
		Namespace:         testNamespace,
		UID:               types.UID(name + "-uid"),
		Finalizers:        []string{workspaceFinalizer},
		CreationTimestamp: metav1.NewTime(readySince.Add(-time.Minute)),
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			Image:        testRuntimeImage,
			Storage:      &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
		},
		Status: workspacesv1alpha1.WorkspaceStatus{
			PodName: name,
			Conditions: []metav1.Condition{
				{
					Type:               workspacesv1alpha1.WorkspaceConditionReady,
					Status:             metav1.ConditionTrue,
					Reason:             "Ready",
					LastTransitionTime: metav1.NewTime(readySince),
				},
			},
		},
	}
	pod := &corev1.Pod{
		Name: name, Namespace: testNamespace,
		Labels: map[string]string{placeholderPodLabel: testTrueValue},
	}

	return ws, pod
}

func newRetentionTestClient(t *testing.T, objects ...client.Object) client.Client {
	t.Helper()

	scheme := newTestScheme(t)

	// runningWorkspace returns a placeholder Pod; the real runtime Pod comes
	// from startReadyRuntimes below.
	objects = slices.DeleteFunc(slices.Clone(objects), isPlaceholderPod)

	kubeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
		WithStatusSubresource(&workspacesv1alpha1.Workspace{}, &workspacesv1alpha1.WorkspaceExec{}, &workspacesv1alpha1.Actor{}, &corev1.Pod{}, &corev1.PersistentVolumeClaim{}).
		WithObjects(objects...).
		Build()

	startReadyRuntimes(t, kubeClient, objects...)

	return kubeClient
}

func isPlaceholderPod(obj client.Object) bool {
	pod, ok := obj.(*corev1.Pod)

	return ok && len(pod.OwnerReferences) == 0 && pod.Labels[placeholderPodLabel] == testTrueValue
}

const placeholderPodLabel = "test.example.com/placeholder"

// startReadyRuntimes brings every Workspace whose status says Ready=True to a
// real Ready runtime, the way a manager and kubelet would: the Workspace
// controller creates the Home PVC and runtime Pod, and the test binds the PVC
// and marks the Pod Ready between passes. It then moves Ready back to the
// time the fixture recorded, so retention measures from it.
func startReadyRuntimes(t *testing.T, kubeClient client.Client, objects ...client.Object) {
	t.Helper()

	ctx := context.Background()

	for _, obj := range objects {
		ws, ok := obj.(*workspacesv1alpha1.Workspace)
		if !ok {
			continue
		}

		ready := meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		if ready == nil || ready.Status != metav1.ConditionTrue {
			continue
		}

		readySince := ready.LastTransitionTime
		key := client.ObjectKeyFromObject(ws)
		current := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(ctx, key, current))

		// The runtime starts right at creation, so no retention deadline
		// passes while it starts.
		reconciler := withRetentionDefaults(t, &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Clock: clocktesting.NewFakeClock(current.CreationTimestamp.Add(time.Second))})

		for range 6 {
			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			claims := new(corev1.PersistentVolumeClaimList)
			require.NoError(t, kubeClient.List(ctx, claims, client.InNamespace(ws.Namespace)))

			for index := range claims.Items {
				claim := &claims.Items[index]
				claim.Status.Phase = corev1.ClaimBound
				require.NoError(t, kubeClient.Status().Update(ctx, claim))
			}

			pods := new(corev1.PodList)
			require.NoError(t, kubeClient.List(ctx, pods, client.InNamespace(ws.Namespace)))

			for index := range pods.Items {
				pod := &pods.Items[index]
				pod.Status.Phase = corev1.PodRunning
				pod.Status.Conditions = []corev1.PodCondition{
					{
						Type:   corev1.PodReady,
						Status: corev1.ConditionTrue,
					},
				}
				require.NoError(t, kubeClient.Status().Update(ctx, pod))
			}

			require.NoError(t, kubeClient.Get(ctx, key, current))

			if meta.IsStatusConditionTrue(current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady) {
				break
			}
		}

		require.True(t, meta.IsStatusConditionTrue(current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady), "Workspace %s must start: %+v", ws.Name, meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady))

		meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady).LastTransitionTime = readySince
		current.Status.RunningSince = ws.Status.RunningSince
		current.Status.LastActivityTime = ws.Status.LastActivityTime
		current.Status.Lifecycle = ws.Status.Lifecycle
		require.NoError(t, kubeClient.Status().Update(ctx, current))
	}
}

const (
	testTenantLabel        = "example.com/tenant"
	testDoNotDisrupt       = "karpenter.sh/do-not-disrupt"
	testCostCenter         = "example.com/cost-center"
	testPriorityClass      = "workspace-high"
	testForeignAnnotation  = "example.com/added-by-another-controller"
	testPodMetadataSubject = "metadata"
	testTenantA            = "team-a"
	testForgedValue        = "forged"
)

type podMetadataFixture struct {
	client     client.Client
	reconciler *WorkspaceReconciler
	key        types.NamespacedName
	workspace  *workspacesv1alpha1.Workspace
	podDeletes *atomic.Int32
}

func (fixture podMetadataFixture) reconcile(t *testing.T) {
	t.Helper()

	_, err := fixture.reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: fixture.key})
	require.NoError(t, err)
}

func (fixture podMetadataFixture) readyReason(t *testing.T) string {
	t.Helper()

	current := new(workspacesv1alpha1.Workspace)
	require.NoError(t, fixture.client.Get(context.Background(), fixture.key, current))
	ready := meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
	require.NotNil(t, ready)

	return ready.Reason
}

func newPodMetadataFixture(t *testing.T, spec workspacesv1alpha1.WorkspaceSpec) podMetadataFixture {
	t.Helper()

	scheme := newTestScheme(t)

	spec.Image = testRunnerImage
	spec.Storage = &workspacesv1alpha1.PersistentStorageSpec{
		StorageClassName: testStorageClass,
		Size:             resource.MustParse("20Gi"),
	}
	ws := &workspacesv1alpha1.Workspace{
		Name: testPodMetadataSubject, Namespace: testNamespace, UID: types.UID("metadata-uid"),
		Spec: spec,
	}
	home := &corev1.PersistentVolumeClaim{
		Name:      ws.Name,
		Namespace: ws.Namespace,
		OwnerReferences: []metav1.OwnerReference{{
			UID:        ws.UID,
			Controller: new(true),
		}},
		Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
	}
	podDeletes := new(atomic.Int32)
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(ws, home, &corev1.Pod{}, &workspacesv1alpha1.WorkspaceExec{}).
		WithObjects(ws, home).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
		WithInterceptorFuncs(interceptor.Funcs{
			Delete: func(ctx context.Context, kubeClient client.WithWatch, object client.Object, opts ...client.DeleteOption) error {
				if _, ok := object.(*corev1.Pod); ok {
					podDeletes.Add(1)
				}

				return kubeClient.Delete(ctx, object, opts...)
			},
		}).
		Build()

	return podMetadataFixture{
		client:     kubeClient,
		reconciler: &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, Config: newTestManagerConfigStore(t)},
		key:        client.ObjectKeyFromObject(ws),
		workspace:  ws,
		podDeletes: podDeletes,
	}
}

const (
	testResizeWorkspaceName       = "resize-ws"
	testResizeHomeClaimName       = "resize-ws-home"
	testResizeRunnerImageRef      = "resize-runner:latest"
	testResizeDockerImageRef      = "resize-docker:latest"
	testResizeKataRuntimeClass    = "kata-clh-test"
	testResizeNonKataRuntimeClass = "runc"
)

const (
	testEnvironmentNode      = "node"
	testEnvironmentNodeMount = "/opt/rc/envs/node"
	testEnvironmentNodeSub   = "opt/rc/envs/node"
	testEnvironmentPyBin     = "/opt/rc/envs/py/bin"
	testEnvironmentTools     = "tools"
	testEnvironmentFedora    = "fedora-dev"
	testEnvironmentVolume    = "rc-env-0"
	testBlockEnvBridge       = "rc-mount-env-0"
	testPrefixRevision       = "py-rev-3"
	testPrefixEarlier        = "py-rev-2"
	testToolsRevision        = "tools-rev-1"
	testEnvToolsImage        = "registry.example.com/rc/env-tools:test"
	testHomeRevision         = "ubuntu-dev-rev-1"
	testCapturedImage        = "registry.example.com/envs/node@sha256:0123"
	testAptEnvSpec           = `schemaVersion: envspec/v1
platform:
  os: linux
  arch: amd64
base:
  image: registry.example.com/base:v1
system:
  packageManager: apt
  packages:
    - libgl1
`
	testReplayEnvSpec = `schemaVersion: envspec/v1
platform:
  arch: amd64
base:
  image: registry.example.com/base:v1
overlays:
  - name: tools
    kind: pixi
    files:
      pixi.toml: "[workspace]\n"
`
	// testEscapingEnvSpec mounts its overlay in the directory of the tools
	// environment.
	testEscapingEnvSpec = `schemaVersion: envspec/v1
platform:
  arch: amd64
base:
  image: registry.example.com/base:v1
overlays:
  - name: tools
    kind: pixi
    mountPath: /opt/rc/envs/tools
    files:
      pixi.toml: "[workspace]\n"
`
)

func findInitContainer(pod *corev1.Pod, name string) *corev1.Container {
	for index := range pod.Spec.InitContainers {
		if pod.Spec.InitContainers[index].Name == name {
			return &pod.Spec.InitContainers[index]
		}
	}

	return nil
}

const (
	testLinuxImage        = "example/linux"
	testWindowsExecutable = "rc-kube.exe"
	testWindowsEndpoint   = `\\.\pipe\rc-kube`
	testWindowsMount      = "code"
)

// testLinuxPlanFingerprint is the plan fingerprint of a minimal Linux
// runtime. A change of it replaces every idle Linux runtime Pod, so a test
// pins it.
const testLinuxPlanFingerprint = "546dd7c9a2750f4ce282042a2605b5c55e438258980afa112164144935857bbe"

const (
	testArchiveStorageClass    = "topolvm-thin"
	testArchiveProvisioner     = "topolvm.io"
	testArchiveCluster         = "example-cluster"
	testArchiveRegion          = "us-east-2"
	testArchiveBucket          = "workspace-archives-bucket"
	testArchiveHMACSecret      = "test-hmac-secret"
	testArchiveKind            = "Workspace"
	testArchiveHomeUID         = "archive-home-uid"
	testSelectedNodeAnnotation = "volume.kubernetes.io/selected-node"
)

type fakeStorageArchiveClient struct {
	mintedPrefixes  []string
	mintedDurations []time.Duration
	deletedPrefixes []string
	mintFunc        func(prefix string, call int) (*archiveobj.Credentials, error)
}

func (f *fakeStorageArchiveClient) MintScopedCredentials(_ context.Context, _, _, prefix string, sessionDuration time.Duration) (*archiveobj.Credentials, error) {
	f.mintedPrefixes = append(f.mintedPrefixes, prefix)
	f.mintedDurations = append(f.mintedDurations, sessionDuration)

	if f.mintFunc != nil {
		return f.mintFunc(prefix, len(f.mintedPrefixes))
	}

	return &archiveobj.Credentials{
		AccessKeyID:     "ASIATESTACCESSKEY",
		SecretAccessKey: "test-secret-key",
		SessionToken:    "test-session-token",
	}, nil
}

func (f *fakeStorageArchiveClient) DeletePrefix(_ context.Context, _, _, prefix string) error {
	f.deletedPrefixes = append(f.deletedPrefixes, prefix)

	return nil
}

func newArchiveTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()

	scheme := newTestScheme(t)

	return scheme
}

const (
	auditTestArchiveBucket    = "example-workspace-archives"
	auditTestRestoreModeJob   = "job"
	auditTestReadyReason      = "Ready"
	auditTestEnvironmentKind  = "WorkspaceEnvironment"
	auditTestStorageClass     = "fast-ssd"
	auditTestKataRuntimeClass = "kata-clh"
	auditTestNodeName         = "node-a"
	auditTestMountName        = "code"
	auditTestStatusSub        = "status"
)

const (
	testSnapshotProvisionFailure = "ProvisioningFailed"
	testVolSnapClass             = "csi-snapclass"
	testVolSnapRestoreClass      = "fast-ssd"
	testVolSnapFallbackClass     = "standard-ssd"
	testVolSnapProvisioner       = "csi.example.com"
	testVolSnapNamespace         = "snap-tenant"
	testVolSnapImage             = "runner:snap-v1"
	testVolSnapNode              = "snap-node-a"
)

func newVolumeSnapshotTestStore(t *testing.T, afterSuspended time.Duration) *managerconfig.Store {
	t.Helper()

	cfg := managerconfig.DefaultConfig()
	cfg.StorageArchive.Format = managerconfig.ArchiveFormatVolumeSnapshot
	cfg.StorageArchive.AfterSuspended = &metav1.Duration{Duration: afterSuspended}
	cfg.StorageArchive.VolumeSnapshot = &managerconfig.VolumeSnapshotConfig{
		SnapshotClassName:        testVolSnapClass,
		KeepLatest:               ptr.To(2),
		RestoreStorageClassName:  testVolSnapRestoreClass,
		FallbackStorageClassName: testVolSnapFallbackClass,
	}

	store, err := managerconfig.NewStore(cfg, nil, "1")
	require.NoError(t, err)

	return store
}

// runtimeRecoveryFixture drives the real controller with API status subresources.
type runtimeRecoveryFixture struct {
	ctx        context.Context
	client     client.WithWatch
	reconciler *WorkspaceReconciler
	workspace  *workspacesv1alpha1.Workspace
	pod        *corev1.Pod
}

func (fixture *runtimeRecoveryFixture) startExecution(t *testing.T) *workspacesv1alpha1.WorkspaceExec {
	t.Helper()

	process := &workspacesv1alpha1.WorkspaceExec{
		Name:      "agent",
		Namespace: fixture.workspace.Namespace,
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: fixture.workspace.Name},
			Command:   []string{"/bin/agent"},
		},
	}
	require.NoError(t, fixture.client.Create(fixture.ctx, process))

	process.Status = workspacesv1alpha1.WorkspaceExecStatus{
		Phase:          workspacesv1alpha1.WorkspaceExecPhaseRunning,
		RuntimePodName: fixture.pod.Name,
		RuntimePodUID:  string(fixture.pod.UID),
	}
	require.NoError(t, fixture.client.Status().Update(fixture.ctx, process))

	return process
}

func (fixture *runtimeRecoveryFixture) endExecution(t *testing.T, process *workspacesv1alpha1.WorkspaceExec) {
	t.Helper()

	completed := metav1.NewTime(time.Now())
	process.Status.Phase = workspacesv1alpha1.WorkspaceExecPhaseSucceeded
	process.Status.CompletedAt = &completed
	require.NoError(t, fixture.client.Status().Update(fixture.ctx, process))
}

// restart discards controller memory while preserving only API objects.
func (fixture *runtimeRecoveryFixture) restart() {
	fixture.reconciler = &WorkspaceReconciler{Client: fixture.client, APIReader: fixture.client, Scheme: fixture.reconciler.Scheme, Config: fixture.reconciler.Config}
}

func (fixture *runtimeRecoveryFixture) reconcile(t *testing.T) reconcile.Result {
	t.Helper()

	result, err := fixture.reconciler.Reconcile(fixture.ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(fixture.workspace)})
	require.NoError(t, err)
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), fixture.workspace))

	return result
}

func (fixture *runtimeRecoveryFixture) setPodReady(t *testing.T, uid string) *corev1.Pod {
	t.Helper()

	pod := new(corev1.Pod)
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), pod))
	pod.UID = types.UID(uid)
	require.NoError(t, fixture.client.Update(fixture.ctx, pod))
	pod.Status = corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}
	require.NoError(t, fixture.client.Status().Update(fixture.ctx, pod))
	fixture.pod = pod

	return pod
}

// newRuntimeRecoveryFixture creates the Workspace and its first runtime Pod
// with a manager config that mutate changes.
func newRuntimeRecoveryFixture(t *testing.T, mutate ...func(*managerconfig.ManagerConfig)) *runtimeRecoveryFixture {
	t.Helper()

	ctx := context.Background()
	scheme := newTestScheme(t)

	ws := &workspacesv1alpha1.Workspace{
		Name: "recovery", Namespace: testNamespace, UID: "workspace-uid",
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning, Image: testRuntimeImage,
			Storage: &workspacesv1alpha1.PersistentStorageSpec{StorageClassName: testStorageClass, Size: resource.MustParse("1Gi")},
		},
	}
	home := &corev1.PersistentVolumeClaim{
		Name: ws.Name, Namespace: ws.Namespace, OwnerReferences: []metav1.OwnerReference{{UID: ws.UID, Controller: new(true)}},
		Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(ws, &workspacesv1alpha1.WorkspaceExec{}, home, &corev1.Pod{}).
		WithObjects(ws, home).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).Build()
	fixture := &runtimeRecoveryFixture{ctx: ctx, client: kubeClient, workspace: ws}
	reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, Config: newTestManagerConfigStore(t, mutate...)}
	fixture.reconciler = reconciler
	key := client.ObjectKeyFromObject(ws)
	request := reconcile.Request{NamespacedName: key}
	_, err := reconciler.Reconcile(ctx, request)
	require.NoError(t, err)

	pod := new(corev1.Pod)
	require.NoError(t, kubeClient.Get(ctx, key, pod))
	pod.UID = types.UID("original-runtime-uid")
	require.NoError(t, kubeClient.Update(ctx, pod))

	require.NoError(t, kubeClient.Get(ctx, key, ws))
	require.NoError(t, kubeClient.Get(ctx, key, pod))

	fixture.pod = pod

	return fixture
}

const (
	testWarmWakeRunnerImage = "runner:latest"
	testWarmWakeRCKubeImage = "rc-kube:latest"
)

func newWarmWakeTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()

	scheme := newTestScheme(t)

	return scheme
}

func plannedWarmWorkspace(t *testing.T, ws *workspacesv1alpha1.Workspace, platform podspec.Runtime, image string, cfg workspaceobj.ReconciledManagerConfig) *workspaceobj.ResolvedWorkspace {
	t.Helper()

	res := &workspaceobj.ResolvedWorkspace{
		Runtime:       platform,
		Image:         image,
		ManagerConfig: cfg,
	}
	if ws.Spec.Storage != nil {
		res.Storage = *ws.Spec.Storage.DeepCopy()
	}

	res.HomeVolume.Requested = cfg.HomeVolumeMode()
	plan, err := cfg.PlanRuntimeDefinitionForWorkspace(ws, res, nil, false)
	require.NoError(t, err)

	res.RuntimeDef = plan

	res.Storage.VolumeMode = new(plan.HomeVolume.Effective)

	return res
}

const (
	testServiceName     = "agent"
	testServiceSecret   = "agent-token"
	testServiceCommand  = "device-agent"
	testServiceVariable = "TOKEN"
	testModeVariable    = "MODE"
	testServiceArgument = "--gateway"
)

func serviceWorkspace() *workspacesv1alpha1.Workspace {
	return &workspacesv1alpha1.Workspace{
		Name: "device", Namespace: testNamespace, UID: "device-uid",
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DefaultWorkingDirectory: "/workspace/app",
			Env: []corev1.EnvVar{
				{
					Name:  testModeVariable,
					Value: "inherited",
				},
				{
					Name: testServiceVariable,
					ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
						Name: testServiceSecret,
						Key:  "token",
					}},
				},
			},
			Services: []workspacesv1alpha1.WorkspaceService{
				{
					Name:    testServiceName,
					Command: []string{testServiceCommand, testServiceArgument},
					Env: []corev1.EnvVar{
						{
							Name:  testModeVariable,
							Value: "service",
						},
						{
							Name: "GATEWAY",
							ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
								Name: testGatewayConfigMap,
								Key:  "url",
							}},
						},
					},
				},
			},
		},
	}
}

const (
	// testForeignOwnerAPIVersion and testForeignOwnerName name a controller
	// other than rc that owns an object with a name rc derives.
	testForeignOwnerAPIVersion = "apps/v1"
	testForeignOwnerName       = "other-app"
	testLateStorageClass       = "late"
	testClaimEventKind         = "PersistentVolumeClaim"
	testRuntimeContainerName   = "runtime"
)

func resolveWorkspaceBase(
	ctx context.Context,
	reconciler *WorkspaceReconciler,
	ws *workspacesv1alpha1.Workspace,
) (*workspaceobj.ResolvedWorkspace, error) {
	mgrCfg, err := reconciler.resolveManagerConfig(ctx, ws)
	if err != nil {
		return nil, err
	}

	resolved, err := workspaceobj.PlanPlatform(ws, mgrCfg)
	if err != nil {
		return resolved, err
	}

	err = (&workspace.Workspace{Raw: ws, Plan: resolved}).ResolveEnvironments(ctx, reconciler.kube().Client())

	return resolved, err
}

// newTestDomainWorkspace wraps ws for a direct domain call, with its current
// status as the recorded status of the pass.
func newTestDomainWorkspace(ws *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace) *workspace.Workspace {
	return &workspace.Workspace{
		Raw:      ws,
		Plan:     resolved,
		Recorded: ws.Status.DeepCopy(),
	}
}

// recordTestArchiveStatus stands in for the status write between two passes:
// the archive status the last call planned becomes the recorded status.
func recordTestArchiveStatus(ws *workspace.Workspace) {
	ws.Recorded.StorageArchive = ws.Plan.StorageArchiveStatus.DeepCopy()
}

const worktreeHolderIndexName = workspace.WorktreeHolderIndex

const repositoryHolderIndexName = workspace.RepositoryHolderIndex

func repositoryHolderNames(obj client.Object) []string {
	return workspace.RepositoryHolderIndexValues(obj)
}

func worktreeHolderNames(obj client.Object) []string {
	worktree, ok := obj.(*repositoriesv1alpha1.Worktree)
	if !ok {
		return nil
	}

	return workspace.WorktreeHolderIndexValues(worktree)
}

// newPhaseTestWorkspace returns a running Workspace for a phase handler test.
func newPhaseTestWorkspace() *workspacesv1alpha1.Workspace {
	return &workspacesv1alpha1.Workspace{
		Namespace:  testNamespace,
		Name:       testWorkspaceName,
		UID:        types.UID("phase-test-uid"),
		Generation: 1,
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			Image:        testRuntimeImage,
			Storage: &workspacesv1alpha1.PersistentStorageSpec{
				StorageClassName: testStorageClass,
				Size:             resource.MustParse("20Gi"),
			},
		},
	}
}

// newPhaseTestState builds the pass state of ws the way a pass does, over a
// fake client that holds ws, so a test calls one step of a phase handler
// directly.
func newPhaseTestState(t *testing.T, ws *workspacesv1alpha1.Workspace) *workspaceState {
	t.Helper()

	kubeClient := fake.NewClientBuilder().
		WithScheme(newTestScheme(t)).
		WithObjects(ws.DeepCopy()).
		WithStatusSubresource(&workspacesv1alpha1.Workspace{}).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
		WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).
		WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
		Build()

	pass := reconcilextest.NewPassFromClient(t, kubeClient, ws, reconcilex.WithClock(clocktesting.NewFakePassiveClock(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))))

	r := &WorkspaceReconciler{Config: newTestManagerConfigStore(t)}
	state, err := r.newState(pass)
	require.NoError(t, err)

	return state
}

// newPhaseTestCollaborators returns the long-lived collaborators the phase
// handlers take, built as the reconciler builds them.
func newPhaseTestCollaborators(t *testing.T) (*workspace.Archiver, *workspace.HotMounter, *reconcilex.AdmissionRetries) {
	t.Helper()

	r := &WorkspaceReconciler{}
	r.ensureCollaborators()

	return r.storageArchiver, r.hotMounter, r.admissionRetries
}

// newTestChildAccess returns the childAccess of a new pass over ws on the
// clients of r, so a test can call a hot-mount step directly.
func newTestChildAccess(t *testing.T, r *WorkspaceReconciler, ws *workspacesv1alpha1.Workspace) childAccess {
	t.Helper()

	pass, err := reconcilex.NewPass(t.Context(), r.kube(), ws)
	require.NoError(t, err)

	return childAccess{pass}
}
