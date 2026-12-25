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
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/yaml"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	needyobj "github.com/nekomeowww/rc/internal/objects/workspaces/needy"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/needy"
)

type needyHarness struct {
	t          *testing.T
	client     client.Client
	reconciler *Reconciler
	now        time.Time
}

func newNeedyHarness(t *testing.T, config needyobj.Config, objects ...client.Object) *needyHarness {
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
	result, err := harness.reconciler.Reconcile(context.Background(), reconcile.Request{Namespace: testNamespace, Name: needyobj.DaemonName})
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

	assert.True(t, apierrors.IsNotFound(harness.get(needyobj.DaemonName, &appsv1.Deployment{})))
	assert.True(t, apierrors.IsNotFound(harness.get(needyobj.FilesSecretName, &corev1.Secret{})))
}

func TestNeedyRunsADaemonForAnExecutorWorkspace(t *testing.T) {
	t.Parallel()

	workspace := executorWorkspace()
	workspace.Spec.Needy.Executor.Labels = map[string]string{"tier": "build"}
	harness := newNeedyHarness(t, needyTestConfig(), workspace)
	harness.reconcile()

	var credential corev1.Secret

	require.NoError(t, harness.get(testExecutorName+"-needy-runner", &credential))
	value := string(credential.Data[needyobj.CredentialKey])
	assert.True(t, needy.IsSecret(value))
	assert.Equal(t, testExecutorName, credential.OwnerReferences[0].Name)

	var runners corev1.Secret

	require.NoError(t, harness.get(needyobj.FilesSecretName, &runners))

	var file struct {
		Runners []needy.StaticRunner `json:"runners"`
	}

	require.NoError(t, yaml.Unmarshal(runners.Data[needyobj.RunnersFileKey], &file))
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

	require.NoError(t, harness.get(needyobj.DaemonName, &deployment))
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
		return volume.Name == needyobj.FilesVolume
	})]
	assert.Equal(t, needyobj.FilesSecretName, filesVolume.Secret.SecretName)
	assert.Empty(t, filesVolume.Secret.Items)
	require.NoError(t, harness.get(needyobj.DaemonName, &corev1.Service{}))

	// The credential is stable across reconciles, and a prefixed credential
	// from before plain secrets is replaced.
	harness.reconcile()
	require.NoError(t, harness.get(testExecutorName+"-needy-runner", &credential))
	assert.Equal(t, value, string(credential.Data[needyobj.CredentialKey]))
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

	require.NoError(t, harness.get(needyobj.StateClaimName, &claim))
	assert.Equal(t, "fast", *claim.Spec.StorageClassName)

	var deployment appsv1.Deployment

	require.NoError(t, harness.get(needyobj.DaemonName, &deployment))
	spec := deployment.Spec.Template.Spec
	assert.Equal(t, needyobj.StateClaimName, spec.Volumes[0].PersistentVolumeClaim.ClaimName)
	assert.Contains(t, spec.Containers[0].VolumeMounts, corev1.VolumeMount{
		Name:      needyobj.StateVolume,
		MountPath: needyobj.DataDirectory + "/files",
		SubPath:   "data-files",
	})
	assert.Contains(t, spec.Containers[0].VolumeMounts, corev1.VolumeMount{
		Name:      needyobj.StateVolume,
		MountPath: needyobj.DataDirectory + "/sync",
		SubPath:   "data-sync",
	})
	assert.Contains(t, spec.Containers[0].VolumeMounts, corev1.VolumeMount{
		Name:      needyobj.StateVolume,
		MountPath: needyobj.DataDirectory + "/conflicts",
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

	require.NoError(t, harness.get(needyobj.ClientSecretName, &token))
	value := string(token.Data[needyobj.ClientTokenKey])
	assert.True(t, needy.IsSecret(value))

	var files corev1.Secret

	require.NoError(t, harness.get(needyobj.FilesSecretName, &files))

	var clients struct {
		Clients []needy.StaticClient `json:"clients"`
	}

	require.NoError(t, yaml.Unmarshal(files.Data[needyobj.ClientsFileKey], &clients))
	assert.Equal(t, []needy.StaticClient{
		{
			Name:      needyobj.ControllerClientName,
			Access:    needy.AccessAdmin,
			TokenHash: needy.Hash(value),
		},
	}, clients.Clients)
	assert.NotContains(t, string(files.Data[needyobj.ClientsFileKey]), value, "the daemon's Secret holds only the hash")

	// The token is stable across reconciles.
	harness.reconcile()
	require.NoError(t, harness.get(needyobj.ClientSecretName, &token))
	assert.Equal(t, value, string(token.Data[needyobj.ClientTokenKey]))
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

	require.NoError(t, harness.get(needyobj.DaemonName, &deployment))
	assert.Equal(t, int32(0), *deployment.Spec.Replicas)

	// A live Actor needs the daemon.
	require.NoError(t, harness.client.Create(context.Background(), testActor()))
	harness.reconcile()
	require.NoError(t, harness.get(needyobj.DaemonName, &deployment))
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
	require.NoError(t, harness.get(needyobj.DaemonName, &deployment))
	assert.Equal(t, int32(1), *deployment.Spec.Replicas, "the credential is not revoked yet")

	require.NoError(t, harness.get(testActorName, &actor))
	actor.Annotations = map[string]string{needyobj.AnnotationCredentialRevoked: testTrueValue}
	require.NoError(t, harness.client.Update(context.Background(), &actor))
	result := harness.reconcile()
	require.NoError(t, harness.get(needyobj.DaemonName, &deployment))
	assert.Equal(t, int32(1), *deployment.Spec.Replicas, "the run can still be read")
	assert.Equal(t, needyobj.DaemonGrace+time.Second, result.RequeueAfter)

	harness.now = harness.now.Add(needyobj.DaemonGrace)

	harness.reconcile()
	require.NoError(t, harness.get(needyobj.DaemonName, &deployment))
	assert.Equal(t, int32(0), *deployment.Spec.Replicas)
}

func TestNeedyRunnerNamesAreDNSLabels(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "ws-"+testExecutorName, needyobj.WorkspaceRunnerName(testExecutorName))
	long := needyobj.WorkspaceRunnerName(strings.Repeat("a", 80))
	assert.Len(t, long, validation.DNS1123LabelMaxLength)
	assert.Empty(t, validation.IsDNS1123Label(long))
	assert.Equal(t, long, needyobj.WorkspaceRunnerName(strings.Repeat("a", 80)), "the name is stable")
	assert.NotEqual(t, long, needyobj.WorkspaceRunnerName(strings.Repeat("a", 79)))
}

func TestNeedyReplacesPrefixedSecrets(t *testing.T) {
	t.Parallel()

	prefixed := "needy-runner.ws-" + testExecutorName + "." + strings.Repeat("a", 64)
	old := &corev1.Secret{
		Name: needyobj.ExecutorSecretName(testExecutorName), Namespace: testNamespace,
		Data: map[string][]byte{needyobj.CredentialKey: []byte(prefixed)},
	}
	harness := newNeedyHarness(t, needyTestConfig(), executorWorkspace(), old)
	harness.reconcile()

	var credential corev1.Secret

	require.NoError(t, harness.get(needyobj.ExecutorSecretName(testExecutorName), &credential))
	value := string(credential.Data[needyobj.CredentialKey])
	assert.NotEqual(t, prefixed, value)
	assert.True(t, needy.IsSecret(value))
}

func TestNeedyPodSecurityContextSetsFSGroupChangePolicy(t *testing.T) {
	t.Parallel()

	sc := needyobj.PodSecurityContext()
	require.NotNil(t, sc.FSGroup)
	require.NotNil(t, sc.FSGroupChangePolicy)
	assert.Equal(t, needyobj.DaemonUser, *sc.FSGroup)
	assert.Equal(t, corev1.FSGroupChangeOnRootMismatch, *sc.FSGroupChangePolicy)
}

// ROOT CAUSE:
// Only Workspaces consumed ConfigMap configuration; the namespace controller
// retained disabled CLI defaults. All consumers now read the same Store.
func TestNeedyManagerConfig(t *testing.T) {
	t.Parallel()

	store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, []byte("needy:\n  image: example.com/needy:1\n  kvmResource: example.com/kvm\n"), "1")
	require.NoError(t, err)
	harness := newNeedyHarness(t, needyobj.Config{}, executorWorkspace())
	harness.reconciler.managerConfig = store
	harness.reconcile()

	var deployment appsv1.Deployment
	require.NoError(t, harness.get(needyobj.DaemonName, &deployment))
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
		require.NoError(t, harness.get(needyobj.FilesSecretName, &files))
		require.Contains(t, string(files.Data[needyobj.RunnersFileKey]), "ws-beta")

		require.NoError(t, harness.client.Delete(context.Background(), beta))
		harness.reconcile()

		require.NoError(t, harness.get(needyobj.FilesSecretName, &files))
		assert.NotContains(t, string(files.Data[needyobj.RunnersFileKey]), "ws-beta")
		assert.Contains(t, string(files.Data[needyobj.RunnersFileKey]), "ws-alpha")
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
		require.NoError(t, harness.get(needyobj.DaemonName, &deployment))
		assert.Empty(t, deployment.Spec.Template.Spec.NodeSelector)
	})
}

func countingNeedyHarness(t *testing.T, config needyobj.Config, objects ...client.Object) (*needyHarness, *k8stest.CallCounter) {
	t.Helper()

	scheme := needyTestScheme(t)
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
	counter := k8stest.NewCallCounter()
	harness := &needyHarness{
		t:      t,
		client: kube,
		now:    time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC),
	}
	harness.reconciler = NewReconciler(
		counter.Wrap(kube),
		scheme,
		config,
		WithClock(func() time.Time { return harness.now }),
	)

	return harness, counter
}

func TestNeedyCallBudget(t *testing.T) {
	t.Parallel()

	t.Run("writes nothing once the namespace holds what it needs", func(t *testing.T) {
		t.Parallel()

		config := needyTestConfig()
		config.DaemonStorageClass = "fast"
		config.NetworkPolicies = true
		harness, counter := countingNeedyHarness(t, config, executorWorkspace())
		harness.reconcile()

		counter.Reset()

		result := harness.reconcile()
		counts := counter.Snapshot()
		assert.Zero(t, counts.ObjectWrites(), "a steady-state pass creates or patches nothing")
		assert.Zero(t, counts.StatusWrites())
		assert.Zero(t, result.RequeueAfter, "watch events start the next pass")
	})

	// ROOT CAUSE:
	//
	// Kube.Ensure ran controllerutil.CreateOrPatch, which replaced the
	// Deployment's Pod template with one that lacks the fields the API server
	// defaults. The merge patch then cleared those fields, so every pass
	// patched the Deployment and the API server defaulted them again.
	//
	// The pass now compares with equality.Semantic.DeepDerivative, which
	// ignores fields rc leaves unset, and patches only when a field rc sets
	// differs.
	t.Run("does not patch fields the API server defaulted", func(t *testing.T) {
		t.Parallel()

		harness, counter := countingNeedyHarness(t, needyTestConfig(), executorWorkspace())
		harness.reconcile()

		var deployment appsv1.Deployment
		require.NoError(t, harness.get(needyobj.DaemonName, &deployment))
		deployment.Spec.RevisionHistoryLimit = ptr.To[int32](10)
		deployment.Spec.ProgressDeadlineSeconds = ptr.To[int32](600)
		deployment.Spec.Template.Spec.RestartPolicy = corev1.RestartPolicyAlways
		deployment.Spec.Template.Spec.DNSPolicy = corev1.DNSClusterFirst

		for i := range deployment.Spec.Template.Spec.Containers {
			deployment.Spec.Template.Spec.Containers[i].TerminationMessagePath = corev1.TerminationMessagePathDefault
			deployment.Spec.Template.Spec.Containers[i].TerminationMessagePolicy = corev1.TerminationMessageReadFile
		}

		require.NoError(t, harness.client.Update(context.Background(), &deployment))

		counter.Reset()
		harness.reconcile()
		assert.Zero(t, counter.Snapshot().ObjectWrites())
	})

	t.Run("patches the Deployment when its replicas differ", func(t *testing.T) {
		t.Parallel()

		harness, counter := countingNeedyHarness(t, needyTestConfig(), executorWorkspace())
		harness.reconcile()

		var deployment appsv1.Deployment
		require.NoError(t, harness.get(needyobj.DaemonName, &deployment))
		deployment.Spec.Replicas = ptr.To[int32](0)
		require.NoError(t, harness.client.Update(context.Background(), &deployment))

		counter.Reset()
		harness.reconcile()
		assert.Equal(t, int64(1), counter.Snapshot().ObjectWrites())

		require.NoError(t, harness.get(needyobj.DaemonName, &deployment))
		assert.Equal(t, int32(1), *deployment.Spec.Replicas)
	})
}

func TestNeedySecretsCarryTheConsumerLabel(t *testing.T) {
	t.Parallel()

	harness := newNeedyHarness(t, needyTestConfig(), executorWorkspace())
	harness.reconcile()

	for _, name := range []string{
		needyobj.ExecutorSecretName(testExecutorName),
		needyobj.ClientSecretName,
		needyobj.FilesSecretName,
	} {
		var secret corev1.Secret
		require.NoError(t, harness.get(name, &secret))
		assert.Equal(t, secretConsumerNeedy, secret.Labels[metadata.LabelSecretConsumer], name)
	}
}

func TestNeedyRequest(t *testing.T) {
	t.Parallel()

	requests := namespaceRequest(context.Background(), testActor())
	assert.Equal(t, []reconcile.Request{
		{
			Namespace: testNamespace,
			Name:      needyobj.DaemonName,
		},
	}, requests)
}

const (
	testClusterRange    = "10.0.0.0/8"
	testProxySecret     = "proxy-login"
	testProxyCredential = "login"
)

func TestNeedyPoliciesKeepActorsOutOfTheCluster(t *testing.T) {
	t.Parallel()

	config := needyTestConfig()
	config.GatewayBlockCIDRs = []string{testClusterRange}
	config.NetworkPolicies = true
	config.ControllerNamespace = "rc-system"
	harness := newNeedyHarness(t, config, executorWorkspace())
	harness.reconcile()

	var actor networkingv1.NetworkPolicy

	require.NoError(t, harness.get(needyobj.ActorPolicyName, &actor))
	assert.Equal(t, map[string]string{workspacesv1alpha1.NeedyComponentLabel: needyobj.ComponentActor.String()}, actor.Spec.PodSelector.MatchLabels)
	assert.ElementsMatch(t, []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress}, actor.Spec.PolicyTypes)
	assert.Empty(t, actor.Spec.Ingress, "nothing dials an actor runner")
	internet := actor.Spec.Egress[0].To[0].IPBlock
	require.NotNil(t, internet)
	assert.Equal(t, "0.0.0.0/0", internet.CIDR)
	assert.Equal(t, []string{testClusterRange, needyobj.MetadataCIDR}, internet.Except)

	daemon := actor.Spec.Egress[1]
	assert.Equal(t, needyobj.DaemonSelector(), daemon.To[0].PodSelector.MatchLabels)
	assert.Equal(t, int32(needyobj.ControlPort), daemon.Ports[0].Port.IntVal)
	assert.Len(t, actor.Spec.Egress, 3, "the internet, the daemon's control port, and DNS; no gateway port")

	var daemonPolicy networkingv1.NetworkPolicy

	require.NoError(t, harness.get(needyobj.DaemonPolicyName, &daemonPolicy))
	sources := daemonPolicy.Spec.Ingress[0].From
	require.Len(t, sources, 3)
	assert.Equal(t, needyobj.ComponentActor.String(), sources[0].PodSelector.MatchLabels[workspacesv1alpha1.NeedyComponentLabel])
	assert.Equal(t, needyobj.WorkspaceManagedByLabel, sources[1].PodSelector.MatchExpressions[0].Key)
	assert.Equal(t, "rc-system", sources[2].NamespaceSelector.MatchLabels[corev1.LabelMetadataName])
	assert.Equal(t, int32(needyobj.ControlPort), daemonPolicy.Spec.Ingress[0].Ports[0].Port.IntVal)

	// Daemon egress must allow reaching bridge Pods in addition to internet and DNS.
	require.Len(t, daemonPolicy.Spec.Egress, 3)
	bridgeEgress := daemonPolicy.Spec.Egress[1]
	require.Len(t, bridgeEgress.To, 1)
	assert.Equal(t, map[string]string{workspacesv1alpha1.NeedyComponentLabel: needyobj.ComponentBridge.String()}, bridgeEgress.To[0].PodSelector.MatchLabels)
	require.Len(t, bridgeEgress.Ports, 2)
	assert.Equal(t, int32(needyobj.BridgeDefaultPort), bridgeEgress.Ports[0].Port.IntVal)
	assert.Equal(t, needyobj.BridgePortName, bridgeEgress.Ports[1].Port.StrVal)

	// Bridge policy allows ingress ONLY from needy-daemon (blocking Actor Pods)
	// and egress only to the public internet (excluding cluster/metadata CIDRs) and DNS.
	var bridgePolicy networkingv1.NetworkPolicy

	require.NoError(t, harness.get(needyobj.BridgePolicyName, &bridgePolicy))
	assert.Equal(t, map[string]string{workspacesv1alpha1.NeedyComponentLabel: needyobj.ComponentBridge.String()}, bridgePolicy.Spec.PodSelector.MatchLabels)
	assert.ElementsMatch(t, []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress}, bridgePolicy.Spec.PolicyTypes)
	require.Len(t, bridgePolicy.Spec.Ingress, 1)
	require.Len(t, bridgePolicy.Spec.Ingress[0].From, 1)
	assert.Equal(t, needyobj.DaemonSelector(), bridgePolicy.Spec.Ingress[0].From[0].PodSelector.MatchLabels)
	assert.NotEqual(t, needyobj.ComponentActor.String(), bridgePolicy.Spec.Ingress[0].From[0].PodSelector.MatchLabels[workspacesv1alpha1.NeedyComponentLabel])
	require.Len(t, bridgePolicy.Spec.Ingress[0].Ports, 2)
	assert.Equal(t, int32(needyobj.BridgeDefaultPort), bridgePolicy.Spec.Ingress[0].Ports[0].Port.IntVal)
	assert.Equal(t, needyobj.BridgePortName, bridgePolicy.Spec.Ingress[0].Ports[1].Port.StrVal)

	require.Len(t, bridgePolicy.Spec.Egress, 2)
	bridgeInternet := bridgePolicy.Spec.Egress[0].To[0].IPBlock
	require.NotNil(t, bridgeInternet)
	assert.Equal(t, "0.0.0.0/0", bridgeInternet.CIDR)
	assert.Equal(t, []string{testClusterRange, needyobj.MetadataCIDR}, bridgeInternet.Except)
	assert.Equal(t, map[string]string{"k8s-app": "kube-dns"}, bridgePolicy.Spec.Egress[1].To[0].PodSelector.MatchLabels)
}

func TestNeedyKeepsNoPoliciesUnlessAsked(t *testing.T) {
	t.Parallel()

	harness := newNeedyHarness(t, needyTestConfig(), executorWorkspace())
	harness.reconcile()

	var policies networkingv1.NetworkPolicyList

	require.NoError(t, harness.client.List(context.Background(), &policies))
	assert.Empty(t, policies.Items)
}
