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

package daemonctrl

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/yaml"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/needypod"
	"github.com/nekomeowww/rc/pkg/needy"
)

type needyHarness struct {
	t          *testing.T
	client     client.Client
	reconciler *Reconciler
	now        time.Time
}

func newNeedyHarness(t *testing.T, config needypod.Config, objects ...client.Object) *needyHarness {
	t.Helper()
	scheme := needyTestScheme(t)
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
	harness := &needyHarness{
		t:      t,
		client: kube,
		now:    time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC),
	}
	harness.reconciler = NewReconciler(
		kube,
		scheme,
		config,
		WithClock(func() time.Time { return harness.now }),
	)

	return harness
}

func (harness *needyHarness) reconcile() reconcile.Result {
	harness.t.Helper()
	result, err := harness.reconciler.Reconcile(context.Background(), reconcile.Request{Namespace: testNamespace, Name: needypod.DaemonName})
	require.NoError(harness.t, err)

	return result
}

func (harness *needyHarness) get(name string, object client.Object) error {
	return harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: name}, object)
}

func TestNeedyDoesNothingInANamespaceWithoutNeedy(t *testing.T) {
	t.Parallel()

	plain := executorWorkspace()
	plain.Spec.Needy = nil
	harness := newNeedyHarness(t, needyTestConfig(), plain)
	harness.reconcile()

	assert.True(t, apierrors.IsNotFound(harness.get(needypod.DaemonName, &appsv1.Deployment{})))
	assert.True(t, apierrors.IsNotFound(harness.get(needypod.FilesSecretName, &corev1.Secret{})))
}

func TestNeedyRunsADaemonForAnExecutorWorkspace(t *testing.T) {
	t.Parallel()

	workspace := executorWorkspace()
	workspace.Spec.Needy.Executor.Labels = map[string]string{"tier": "build"}
	harness := newNeedyHarness(t, needyTestConfig(), workspace)
	harness.reconcile()

	var credential corev1.Secret

	require.NoError(t, harness.get(testExecutorName+"-needy-runner", &credential))
	value := string(credential.Data[needypod.CredentialKey])
	assert.True(t, needy.IsSecret(value))
	assert.Equal(t, testExecutorName, credential.OwnerReferences[0].Name)

	var runners corev1.Secret

	require.NoError(t, harness.get(needypod.FilesSecretName, &runners))

	var file struct {
		Runners []needy.StaticRunner `json:"runners"`
	}

	require.NoError(t, yaml.Unmarshal(runners.Data[needypod.RunnersFileKey], &file))
	assert.Equal(t, []needy.StaticRunner{
		{
			Name:           "ws-" + testExecutorName,
			CredentialHash: needy.Hash(value),
			Roles:          []needy.Role{needy.RoleExecutor},
			Labels: map[string]string{
				"tier":                                 "build",
				workspacesv1alpha1.NeedyWorkspaceLabel: testExecutorName,
			},
		},
	}, file.Runners)

	var deployment appsv1.Deployment

	require.NoError(t, harness.get(needypod.DaemonName, &deployment))
	assert.Equal(t, int32(1), *deployment.Spec.Replicas)
	assert.Equal(t, appsv1.RecreateDeploymentStrategyType, deployment.Spec.Strategy.Type)
	spec := deployment.Spec.Template.Spec
	assert.False(t, *spec.AutomountServiceAccountToken)
	assert.Empty(t, spec.NodeSelector)
	assert.NotNil(t, spec.Volumes[0].EmptyDir)
	command := strings.Join(spec.Containers[0].Command, " ")
	assert.Contains(t, command, " --disable-host-files")

	probe := spec.Containers[0].ReadinessProbe
	require.NotNil(t, probe.Exec, "the daemon's NetworkPolicy must not refuse its own readiness probe")
	assert.Equal(t, needy.NewCLI().DaemonCheck().Args(), probe.Exec.Command)
	assert.Contains(t, command, "--runners-file /etc/needy/files/runners.yaml")
	assert.Contains(t, command, "--clients-file /etc/needy/files/clients.yaml")

	filesVolume := spec.Volumes[slices.IndexFunc(spec.Volumes, func(volume corev1.Volume) bool {
		return volume.Name == needypod.FilesVolume
	})]
	assert.Equal(t, needypod.FilesSecretName, filesVolume.Secret.SecretName)
	assert.Empty(t, filesVolume.Secret.Items)
	require.NoError(t, harness.get(needypod.DaemonName, &corev1.Service{}))

	// The credential is stable across reconciles, and a prefixed credential
	// from before plain secrets is replaced.
	harness.reconcile()
	require.NoError(t, harness.get(testExecutorName+"-needy-runner", &credential))
	assert.Equal(t, value, string(credential.Data[needypod.CredentialKey]))
}

func TestNeedyPlacesTheDaemonOnKVMAndKeepsItsState(t *testing.T) {
	t.Parallel()

	config := needyTestConfig()
	config.DaemonKVM = true
	config.DaemonStorageClass = "fast"
	config.GatewayBlockCIDRs = []string{"10.0.0.0/8"}
	harness := newNeedyHarness(t, config, executorWorkspace())
	harness.reconcile()

	var claim corev1.PersistentVolumeClaim

	require.NoError(t, harness.get(needypod.StateClaimName, &claim))
	assert.Equal(t, "fast", *claim.Spec.StorageClassName)

	var deployment appsv1.Deployment

	require.NoError(t, harness.get(needypod.DaemonName, &deployment))
	spec := deployment.Spec.Template.Spec
	assert.Equal(t, needypod.StateClaimName, spec.Volumes[0].PersistentVolumeClaim.ClaimName)
	assert.Contains(t, spec.Containers[0].VolumeMounts, corev1.VolumeMount{
		Name:      needypod.StateVolume,
		MountPath: needypod.DataDirectory + "/files",
		SubPath:   "data-files",
	})
	assert.Contains(t, spec.Containers[0].VolumeMounts, corev1.VolumeMount{
		Name:      needypod.StateVolume,
		MountPath: needypod.DataDirectory + "/sync",
		SubPath:   "data-sync",
	})
	assert.Contains(t, spec.Containers[0].VolumeMounts, corev1.VolumeMount{
		Name:      needypod.StateVolume,
		MountPath: needypod.DataDirectory + "/conflicts",
		SubPath:   "data-conflicts",
	})
	assert.Equal(t, map[string]string{testKVMResource: testTrueValue}, spec.NodeSelector)
	assert.Equal(t, []int64{testKVMGroup}, spec.SecurityContext.SupplementalGroups)
	assert.Contains(t, spec.Containers[0].Resources.Limits, corev1.ResourceName(testKVMResource))
	assert.Contains(t, strings.Join(spec.Containers[0].Command, " "), "--gateway-block-cidr 10.0.0.0/8")
}

func TestNeedyProvisionsTheManagerAsAStaticClient(t *testing.T) {
	t.Parallel()

	harness := newNeedyHarness(t, needyTestConfig(), executorWorkspace())
	harness.reconcile()

	var token corev1.Secret

	require.NoError(t, harness.get(needypod.ClientSecretName, &token))
	value := string(token.Data[needypod.ClientTokenKey])
	assert.True(t, needy.IsSecret(value))

	var files corev1.Secret

	require.NoError(t, harness.get(needypod.FilesSecretName, &files))

	var clients struct {
		Clients []needy.StaticClient `json:"clients"`
	}

	require.NoError(t, yaml.Unmarshal(files.Data[needypod.ClientsFileKey], &clients))
	assert.Equal(t, []needy.StaticClient{
		{
			Name:      needypod.ControllerClientName,
			Access:    needy.AccessAdmin,
			TokenHash: needy.Hash(value),
		},
	}, clients.Clients)
	assert.NotContains(t, string(files.Data[needypod.ClientsFileKey]), value, "the daemon's Secret holds only the hash")

	// The token is stable across reconciles.
	harness.reconcile()
	require.NoError(t, harness.get(needypod.ClientSecretName, &token))
	assert.Equal(t, value, string(token.Data[needypod.ClientTokenKey]))
}

func TestNeedyScalesTheDaemonToZeroWhenUnused(t *testing.T) {
	t.Parallel()

	harness := newNeedyHarness(t, needyTestConfig(), executorWorkspace())
	harness.reconcile()

	var workspace workspacesv1alpha1.Workspace

	require.NoError(t, harness.get(testExecutorName, &workspace))
	workspace.Spec.Needy = nil
	require.NoError(t, harness.client.Update(context.Background(), &workspace))
	harness.reconcile()

	var deployment appsv1.Deployment

	require.NoError(t, harness.get(needypod.DaemonName, &deployment))
	assert.Equal(t, int32(0), *deployment.Spec.Replicas)

	// A live Actor needs the daemon.
	require.NoError(t, harness.client.Create(context.Background(), testActor()))
	harness.reconcile()
	require.NoError(t, harness.get(needypod.DaemonName, &deployment))
	assert.Equal(t, int32(1), *deployment.Spec.Replicas)

	// An ended Actor keeps it until its credential is revoked, then for a
	// grace in which its run can still be read.
	var actor workspacesv1alpha1.Actor

	require.NoError(t, harness.get(testActorName, &actor))

	completed := metav1.NewTime(harness.now)
	actor.Status.Phase = workspacesv1alpha1.ActorPhaseSucceeded
	actor.Status.RunnerName = testActorRunner
	actor.Status.CompletedAt = &completed
	require.NoError(t, harness.client.Update(context.Background(), &actor))
	harness.reconcile()
	require.NoError(t, harness.get(needypod.DaemonName, &deployment))
	assert.Equal(t, int32(1), *deployment.Spec.Replicas, "the credential is not revoked yet")

	require.NoError(t, harness.get(testActorName, &actor))
	actor.Annotations = map[string]string{needypod.AnnotationCredentialRevoked: testTrueValue}
	require.NoError(t, harness.client.Update(context.Background(), &actor))
	result := harness.reconcile()
	require.NoError(t, harness.get(needypod.DaemonName, &deployment))
	assert.Equal(t, int32(1), *deployment.Spec.Replicas, "the run can still be read")
	assert.Equal(t, needypod.DaemonGrace+time.Second, result.RequeueAfter)

	harness.now = harness.now.Add(needypod.DaemonGrace)

	harness.reconcile()
	require.NoError(t, harness.get(needypod.DaemonName, &deployment))
	assert.Equal(t, int32(0), *deployment.Spec.Replicas)
}

func TestNeedyRunnerNamesAreDNSLabels(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "ws-"+testExecutorName, needypod.WorkspaceRunnerName(testExecutorName))
	long := needypod.WorkspaceRunnerName(strings.Repeat("a", 80))
	assert.Len(t, long, validation.DNS1123LabelMaxLength)
	assert.Empty(t, validation.IsDNS1123Label(long))
	assert.Equal(t, long, needypod.WorkspaceRunnerName(strings.Repeat("a", 80)), "the name is stable")
	assert.NotEqual(t, long, needypod.WorkspaceRunnerName(strings.Repeat("a", 79)))
}

func TestNeedyReplacesPrefixedSecrets(t *testing.T) {
	t.Parallel()

	prefixed := "needy-runner.ws-" + testExecutorName + "." + strings.Repeat("a", 64)
	old := &corev1.Secret{
		Name: needypod.ExecutorSecretName(testExecutorName), Namespace: testNamespace,
		Data: map[string][]byte{needypod.CredentialKey: []byte(prefixed)},
	}
	harness := newNeedyHarness(t, needyTestConfig(), executorWorkspace(), old)
	harness.reconcile()

	var credential corev1.Secret

	require.NoError(t, harness.get(needypod.ExecutorSecretName(testExecutorName), &credential))
	value := string(credential.Data[needypod.CredentialKey])
	assert.NotEqual(t, prefixed, value)
	assert.True(t, needy.IsSecret(value))
}

func TestNeedyPodSecurityContextSetsFSGroupChangePolicy(t *testing.T) {
	t.Parallel()

	sc := needypod.PodSecurityContext()
	require.NotNil(t, sc.FSGroup)
	require.NotNil(t, sc.FSGroupChangePolicy)
	assert.Equal(t, needypod.DaemonUser, *sc.FSGroup)
	assert.Equal(t, corev1.FSGroupChangeOnRootMismatch, *sc.FSGroupChangePolicy)
}

// ROOT CAUSE:
// Only Workspaces consumed ConfigMap configuration; the namespace controller
// retained disabled CLI defaults. All consumers now read the same Store.
func TestNeedyManagerConfig(t *testing.T) {
	t.Parallel()

	store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, []byte("needy:\n  image: example.com/needy:1\n  kvmResource: example.com/kvm\n"), "1")
	require.NoError(t, err)
	harness := newNeedyHarness(t, needypod.Config{}, executorWorkspace())
	harness.reconciler.managerConfig = store
	harness.reconcile()

	var deployment appsv1.Deployment
	require.NoError(t, harness.get(needypod.DaemonName, &deployment))
	assert.Equal(t, testNeedyImage, deployment.Spec.Template.Spec.Containers[0].Image)
}

func TestNeedyRemovesWhatConfigurationNoLongerAsks(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// apply skipped the patch when equality.Semantic.DeepDerivative held.
	// DeepDerivative treats a shorter slice that is a prefix of a longer one
	// as equal, and a []byte is a slice. Removing the last executor
	// Workspace shortened the sorted runners file to a prefix of the old
	// one, so the files Secret was never patched and the removed executor's
	// credential hash stayed authorized in the daemon.
	//
	// apply now records a digest of the desired fields on the object
	// (workspaces.rc.ayaka.io/needy-desired-hash) and patches whenever the
	// digest changes, so a shorter or removed desired value is written.
	t.Run("drops a removed executor from the runners file", func(t *testing.T) {
		t.Parallel()

		alpha := executorWorkspace()
		alpha.Name = "alpha"
		alpha.UID = "alpha-uid"
		beta := executorWorkspace()
		beta.Name = "beta"
		beta.UID = "beta-uid"
		harness := newNeedyHarness(t, needyTestConfig(), alpha, beta)
		harness.reconcile()

		var files corev1.Secret
		require.NoError(t, harness.get(needypod.FilesSecretName, &files))
		require.Contains(t, string(files.Data[needypod.RunnersFileKey]), "ws-beta")

		require.NoError(t, harness.client.Delete(context.Background(), beta))
		harness.reconcile()

		require.NoError(t, harness.get(needypod.FilesSecretName, &files))
		assert.NotContains(t, string(files.Data[needypod.RunnersFileKey]), "ws-beta")
		assert.Contains(t, string(files.Data[needypod.RunnersFileKey]), "ws-alpha")
	})

	// ROOT CAUSE:
	//
	// DeepDerivative ignores a desired field that is empty, so removing the
	// KVM node selector from the configuration left the old selector on the
	// daemon Deployment, and replacement daemon Pods stayed constrained.
	//
	// The desired digest changes when the selector is removed, so apply
	// patches the Deployment and the merge patch clears the selector.
	t.Run("drops a removed daemon node selector", func(t *testing.T) {
		t.Parallel()

		config := needyTestConfig()
		config.DaemonKVM = true
		harness := newNeedyHarness(t, config, executorWorkspace())
		harness.reconcile()

		config.KVMNodeSelector = nil
		harness.reconciler.Config = config
		harness.reconcile()

		var deployment appsv1.Deployment
		require.NoError(t, harness.get(needypod.DaemonName, &deployment))
		assert.Empty(t, deployment.Spec.Template.Spec.NodeSelector)
	})
}
