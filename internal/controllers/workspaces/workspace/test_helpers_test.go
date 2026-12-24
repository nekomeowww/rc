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
	stderrors "errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/environmentclaims"
	"github.com/nekomeowww/rc/internal/models/warmpods"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	testNamespace            = "development"
	testWorkspaceName        = "coding"
	testStorageClass         = "clone-capable"
	testTrueValue            = "true"
	testRuntimeImage         = "workspace:test"
	testRunnerImage          = workspacetest.DefaultRunnerImage
	testWorkspaceReadyReason = workspaceobj.ReasonWorkspaceReady

	workspaceDependencyRequeue = workspaceobj.DefaultDependencyRequeue
	repositoryRootMountPath    = "/repository"
	reasonNotReady             = workspaceobj.ReasonNotReady
	reasonProvisioning         = workspaceobj.ReasonProvisioning
	warmPoolStateClaimed       = warmpods.StateClaimed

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

func testRCPlatform(t *testing.T) rcplatform.Runtime {
	t.Helper()

	platform, err := rcplatform.Resolve(rcplatform.Target{})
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

func newTestSession(ctx context.Context, r *WorkspaceReconciler) reconcilex.Session {
	return reconcilex.NewSession(ctx, r.kube())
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

type recordingProcessRuntime struct {
	startedTarget  processruntime.Target
	startedRequest processruntime.StartRequest
	stoppedTarget  processruntime.Target
	stoppedID      string
	startState     processruntime.State
	inspectState   processruntime.State
	stopState      processruntime.State
}

func (processRuntime *recordingProcessRuntime) Start(_ context.Context, target processruntime.Target, request processruntime.StartRequest) (processruntime.State, error) {
	processRuntime.startedTarget = target
	processRuntime.startedRequest = request

	return processRuntime.startState, nil
}

func (processRuntime *recordingProcessRuntime) Inspect(context.Context, processruntime.Target, string) (processruntime.State, error) {
	return processRuntime.inspectState, nil
}

func (processRuntime *recordingProcessRuntime) Stop(_ context.Context, target processruntime.Target, id string) (processruntime.State, error) {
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

const worktreeHolderIndexName = workspace.WorktreeHolderIndex

const (
	// testHoldFinalizer keeps a test object terminating.
	testHoldFinalizer = "example.com/hold"
	// testGatewayConfigMap names the data plane gateway ConfigMap of tests.
	testGatewayConfigMap = "gateway"

	stageStatus   = "status"
	actionSuspend = "suspend"
)

func newWorktreeIndexObject() client.Object { return new(repositoriesv1alpha1.Worktree) }

func worktreeHolderNames(obj client.Object) []string {
	worktree, ok := obj.(*repositoriesv1alpha1.Worktree)
	if !ok {
		return nil
	}

	return workspace.WorktreeHolderIndexValues(worktree)
}

// asRejection returns the condition a domain call blocked on, whether it
// returned a workspace BlockedError or a ConditionError of a shared model.
func asRejection(err error) (*reconcilex.ConditionError, bool) {
	if blocker, ok := workspaceobj.AsBlockedError(err); ok {
		return &reconcilex.ConditionError{
			Reason:       blocker.Reason,
			Message:      blocker.Message,
			RequeueAfter: blocker.RetryAfter,
		}, true
	}

	return stderrors.AsType[*reconcilex.ConditionError](err)
}
