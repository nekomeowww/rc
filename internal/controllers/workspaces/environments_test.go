package workspaces

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/lifecycle"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	testEnvironmentNode      = "node"
	testEnvironmentNodeMount = "/opt/rc/envs/node"
	testEnvironmentNodeSub   = "opt/rc/envs/node"
	testEnvironmentPyBin     = "/opt/rc/envs/py/bin"
	testEnvironmentTools     = "tools"
	testEnvironmentFedora    = "fedora-dev"
	testEnvironmentVolume    = "rc-env-0"
	testPrefixRevision       = "py-rev-3"
	testPrefixEarlier        = "py-rev-2"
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

// environmentsFixture reconciles one Workspace against a fake API server.
type environmentsFixture struct {
	t          *testing.T
	client     client.Client
	reconciler *WorkspaceReconciler
	key        types.NamespacedName
}

func newEnvironmentsFixture(t *testing.T, workspace *workspacesv1alpha1.Workspace, objects ...client.Object) *environmentsFixture {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
	require.NoError(t, coordinationv1.AddToScheme(scheme))
	require.NoError(t, rbacv1.AddToScheme(scheme))

	for _, obj := range objects {
		env, ok := obj.(*workspacesv1alpha1.WorkspaceEnvironment)
		if !ok {
			continue
		}

		for _, rev := range env.Status.Revisions {
			if rev.VolumeClaimName != "" {
				objects = append(objects, revisionPVC(t, scheme, env, rev.VolumeClaimName))
			}
		}
	}

	objects = append(objects, workspace)
	kubeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
		WithStatusSubresource(objects...).
		WithStatusSubresource(&corev1.PersistentVolumeClaim{}, &corev1.Pod{}).
		WithObjects(objects...).
		Build()

	return &environmentsFixture{
		t:      t,
		client: kubeClient,
		reconciler: &WorkspaceReconciler{
			Client:        kubeClient,
			APIReader:     kubeClient,
			Scheme:        scheme,
			RunnerImage:   testRunnerImage,
			RCKubeImage:   testRCKubeImage,
			EnvToolsImage: testEnvToolsImage,
		},
		key: client.ObjectKeyFromObject(workspace),
	}
}

func (f *environmentsFixture) reconcile() {
	f.t.Helper()
	_, err := f.reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: f.key})
	require.NoError(f.t, err)
}

func (f *environmentsFixture) reconcileResult() reconcile.Result {
	f.t.Helper()
	result, err := f.reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: f.key})
	require.NoError(f.t, err)

	return result
}

func (f *environmentsFixture) markPodReady() {
	f.t.Helper()

	pod := new(corev1.Pod)
	require.NoError(f.t, f.client.Get(context.Background(), f.key, pod))
	pod.Status.Phase = corev1.PodRunning
	pod.Status.Conditions = []corev1.PodCondition{
		{
			Type:   corev1.PodReady,
			Status: corev1.ConditionTrue,
		},
	}
	require.NoError(f.t, f.client.Status().Update(context.Background(), pod))
}

func (f *environmentsFixture) workspace() *workspacesv1alpha1.Workspace {
	f.t.Helper()

	workspace := new(workspacesv1alpha1.Workspace)
	require.NoError(f.t, f.client.Get(context.Background(), f.key, workspace))

	return workspace
}

func (f *environmentsFixture) ready() *metav1.Condition {
	f.t.Helper()
	ready := meta.FindStatusCondition(f.workspace().Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
	require.NotNil(f.t, ready)

	return ready
}

func (f *environmentsFixture) claim(name string) *corev1.PersistentVolumeClaim {
	f.t.Helper()

	claim := new(corev1.PersistentVolumeClaim)
	require.NoError(f.t, f.client.Get(context.Background(), types.NamespacedName{Name: name, Namespace: f.key.Namespace}, claim))

	return claim
}

// start creates the home, binds it as a provisioner would, and creates
// the runtime Pod.
func (f *environmentsFixture) start() *corev1.Pod {
	f.t.Helper()
	f.reconcile()
	home := f.claim(f.workspace().Status.HomeVolumeClaimName)
	home.Status.Phase = corev1.ClaimBound
	require.NoError(f.t, f.client.Status().Update(context.Background(), home))
	f.reconcile()

	pod := new(corev1.Pod)
	require.NoError(f.t, f.client.Get(context.Background(), f.key, pod), "create the runtime Pod")

	return pod
}

func (f *environmentsFixture) configMap() *corev1.ConfigMap {
	f.t.Helper()

	configMap := new(corev1.ConfigMap)
	require.NoError(f.t, f.client.Get(context.Background(), types.NamespacedName{Name: f.key.Name + "-environments", Namespace: f.key.Namespace}, configMap))

	return configMap
}

func environmentsWorkspace(entries ...workspacesv1alpha1.WorkspaceEnvironmentReference) *workspacesv1alpha1.Workspace {
	return &workspacesv1alpha1.Workspace{
		Name: testWorkspaceName, Namespace: testNamespace, UID: types.UID("workspace-uid"),
		Spec: workspacesv1alpha1.WorkspaceSpec{
			Environments: entries,
			Storage:      &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
		},
	}
}

func testPrefixEnvironment(name string, revision workspacesv1alpha1.EnvironmentRevision) *workspacesv1alpha1.WorkspaceEnvironment {
	return &workspacesv1alpha1.WorkspaceEnvironment{
		Name: name, Namespace: testNamespace,
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			Scope:   workspacesv1alpha1.EnvironmentScopePrefix,
			Image:   testLinuxImage,
			Storage: workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("2Gi")},
		},
		Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
			CurrentRevision: revision.Revision,
			Revisions:       []workspacesv1alpha1.EnvironmentRevision{revision},
		},
	}
}

func testHomeEnvironmentWith(revision workspacesv1alpha1.EnvironmentRevision) *workspacesv1alpha1.WorkspaceEnvironment {
	environment := testPrefixEnvironment(testHomeEnvironment, revision)
	environment.Spec.Scope = workspacesv1alpha1.EnvironmentScopeHome
	environment.Status.CurrentImage = testLinuxImage
	environment.Status.Conditions = []metav1.Condition{{
		Type:   workspacesv1alpha1.WorkspaceEnvironmentConditionReady,
		Status: metav1.ConditionTrue,
		Reason: testEnvironmentReadyReason,
	}}

	return environment
}

func envSpecConfigMap(name, spec string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		Name: name, Namespace: testNamespace,
		Data: map[string]string{workspacesv1alpha1.EnvironmentEnvSpecKey: spec},
	}
}

func findPodVolume(pod *corev1.Pod, name string) *corev1.Volume {
	for index := range pod.Spec.Volumes {
		if pod.Spec.Volumes[index].Name == name {
			return &pod.Spec.Volumes[index]
		}
	}

	return nil
}

func findInitContainer(pod *corev1.Pod, name string) *corev1.Container {
	for index := range pod.Spec.InitContainers {
		if pod.Spec.InitContainers[index].Name == name {
			return &pod.Spec.InitContainers[index]
		}
	}

	return nil
}

func TestWorkspaceMountsPrefixEnvironmentsByMaterialization(t *testing.T) {
	t.Parallel()

	cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
		Revision:        3,
		VolumeClaimName: testPrefixRevision,
		Activation: &workspacesv1alpha1.EnvironmentActivation{
			PathPrepend: []string{"/opt/rc/envs/py/bin"},
		},
	})
	captured := testPrefixEnvironment(testEnvironmentNode, workspacesv1alpha1.EnvironmentRevision{
		Revision: 2,
		Image:    testCapturedImage,
	})
	replayed := testPrefixEnvironment(testEnvironmentTools, workspacesv1alpha1.EnvironmentRevision{
		Revision:   1,
		EnvSpecRef: &workspacesv1alpha1.LocalReference{Name: "tools-rev-1"},
	})
	fixture := newEnvironmentsFixture(t,
		environmentsWorkspace(
			workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name, Default: true},
			workspacesv1alpha1.WorkspaceEnvironmentReference{Name: captured.Name},
			workspacesv1alpha1.WorkspaceEnvironmentReference{Name: replayed.Name},
		),
		cloned,
		captured,
		replayed,
		envSpecConfigMap("tools-rev-1", testReplayEnvSpec),
	)

	pod := fixture.start()

	container := pod.Spec.Containers[0]
	assert.Contains(t, container.VolumeMounts, corev1.VolumeMount{
		Name:      testEnvironmentVolume,
		MountPath: "/opt/rc/envs/py",
		ReadOnly:  true,
	})
	assert.Contains(t, container.VolumeMounts, corev1.VolumeMount{
		Name:      "rc-env-1",
		MountPath: "/opt/rc/envs/node",
		ReadOnly:  true,
		SubPath:   "opt/rc/envs/node",
	}, "the captured image holds the environment at its own path")
	assert.Contains(t, container.VolumeMounts, corev1.VolumeMount{
		Name:      "rc-env-2",
		MountPath: "/opt/rc/envs/tools",
	}, "the replay initializer writes the volume")
	assert.Contains(t, container.VolumeMounts, corev1.VolumeMount{
		Name:      workspaceobj.EnvironmentConfigVolumeName,
		MountPath: "/run/rc/environments",
		ReadOnly:  true,
	})

	clonedClaimName := volumeclaim.WorkspaceEnvironmentName(testWorkspaceName, "py")
	replayClaimName := volumeclaim.WorkspaceEnvironmentName(testWorkspaceName, "tools")

	assert.Equal(t, &corev1.PersistentVolumeClaimVolumeSource{ClaimName: clonedClaimName, ReadOnly: true}, findPodVolume(pod, testEnvironmentVolume).PersistentVolumeClaim)
	assert.Equal(t, &corev1.ImageVolumeSource{Reference: testCapturedImage, PullPolicy: corev1.PullIfNotPresent}, findPodVolume(pod, "rc-env-1").Image)
	assert.Equal(t, &corev1.PersistentVolumeClaimVolumeSource{ClaimName: replayClaimName}, findPodVolume(pod, "rc-env-2").PersistentVolumeClaim)
	assert.Equal(t, fixture.key.Name+"-environments", findPodVolume(pod, workspaceobj.EnvironmentConfigVolumeName).ConfigMap.Name)

	clone := fixture.claim(clonedClaimName)
	assert.Equal(t, []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, clone.Spec.AccessModes, "a clone belongs to one Workspace, which mounts it read-only; block CSI drivers cannot provision ReadOnlyMany file systems")
	require.NotNil(t, clone.Spec.DataSource)
	assert.Equal(t, testPrefixRevision, clone.Spec.DataSource.Name)
	assert.Equal(t, resource.MustParse("2Gi"), clone.Spec.Resources.Requests[corev1.ResourceStorage])

	replay := fixture.claim(replayClaimName)
	assert.Nil(t, replay.Spec.DataSource, "a replay starts from an empty volume")
	assert.Equal(t, "1", replay.Annotations[workspaceobj.WorkspaceRevisionAnnotation])

	initializer := findInitContainer(pod, "rc-env-replay-2")
	require.NotNil(t, initializer, "replay the environment before the runtime starts")
	assert.Equal(t, testRunnerImage, initializer.Image, "replay in the runtime image")
	require.Len(t, initializer.Command, 4)
	actions, err := lifecycle.Decode(initializer.Command[3])
	require.NoError(t, err)
	assert.Equal(t, []lifecycle.Action{{Command: []string{
		rcplatform.RCKubeExecutable,
		"env",
		"apply",
		"--config",
		"/run/rc/environments/replay-tools.json",
		"--result",
		"/opt/rc/envs/tools/.rc/apply-result.json",
		"--marker",
		"/opt/rc/envs/tools/.rc/applied",
		"--prefix",
		"/opt/rc/envs/tools",
	}}}, actions, "the replay's steps find the prefix in RC_ENV_PREFIX")
	assert.Nil(t, findInitContainer(pod, rcplatform.SeedHomeContainerName), "a blank home needs no seed")
	assert.Equal(t, &corev1.ImageVolumeSource{Reference: testEnvToolsImage, PullPolicy: corev1.PullIfNotPresent}, findPodVolume(pod, workspaceobj.EnvironmentToolsVolumeName).Image)
	assert.Contains(t, container.VolumeMounts, corev1.VolumeMount{
		Name:      workspaceobj.EnvironmentToolsVolumeName,
		MountPath: rcplatform.EnvToolsDirectory,
		SubPath:   "opt/rc/env-tools",
		ReadOnly:  true,
	}, "replay with the overlay tools of the env-tools image")

	args := container.Args
	require.Contains(t, args, "--activation-file")
	assert.Equal(t, "/run/rc/environments/activation.json", args[len(args)-1])

	configMap := fixture.configMap()

	var activation processruntime.RuntimeActivation

	require.NoError(t, json.Unmarshal([]byte(configMap.Data[workspaceobj.EnvironmentActivationKey]), &activation))
	assert.Equal(t, "py", activation.Default)
	require.Len(t, activation.Environments, 3)
	assert.Equal(t, []string{"/opt/rc/envs/py/bin"}, activation.Environments[0].Activation.PathPrepend, "activate the pinned revision")
	assert.Equal(t, "/opt/rc/envs/py", activation.Environments[0].Prefix, "activating exports where the environment is mounted")

	var config builder.Config

	require.NoError(t, json.Unmarshal([]byte(configMap.Data["replay-tools.json"]), &config))
	assert.Equal(t, builder.ApplyPartUser, config.Only, "a Workspace user cannot replay system")
	assert.Equal(t, envspec.OSLinux, config.Platform.OS)
	assert.Equal(t, envspec.ArchAMD64, config.Platform.Arch)
	assert.Equal(t, "/tmp/rc-env/tools", config.HomeDir)
	assert.Equal(t, "/opt/rc/envs/tools/.tools", config.ToolDataDir, "replay installs the tools into the prefix")
	require.NotNil(t, config.EnvSpec)
	require.NoError(t, config.Validate())
	assert.Equal(t, "/opt/rc/envs/tools/tools", config.EnvSpec.Overlays[0].MountPath, "replay the overlay where the build placed it")

	assert.Equal(t, []workspacesv1alpha1.PinnedEnvironment{
		{
			Name:            "py",
			Revision:        3,
			VolumeClaimName: clonedClaimName,
			Materialization: workspacesv1alpha1.EnvironmentMaterializationClone,
		},
		{
			Name:            testEnvironmentNode,
			Revision:        2,
			Image:           testCapturedImage,
			Materialization: workspacesv1alpha1.EnvironmentMaterializationImage,
		},
		{
			Name:            testEnvironmentTools,
			Revision:        1,
			VolumeClaimName: replayClaimName,
			Materialization: workspacesv1alpha1.EnvironmentMaterializationReplay,
		},
	}, fixture.workspace().Status.Environments)
}

func TestWorkspaceReportsEnvironmentVolumesThatDoNotBind(t *testing.T) {
	t.Parallel()

	cloned := func() *workspacesv1alpha1.WorkspaceEnvironment {
		return testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
			Revision:        3,
			VolumeClaimName: testPrefixRevision,
		})
	}
	claimName := volumeclaim.WorkspaceEnvironmentName(testWorkspaceName, "py")

	t.Run("a provisioning failure", func(t *testing.T) {
		t.Parallel()
		fixture := newEnvironmentsFixture(t, environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: "py"}), cloned())
		fixture.start()
		assert.Equal(t, workspaceobj.ReasonStarting, fixture.ready().Reason)
		require.NoError(t, fixture.client.Create(context.Background(), &corev1.Event{
			Name: claimName + ".provisioning", Namespace: testNamespace,
			InvolvedObject: corev1.ObjectReference{
				Kind:      workspaceobj.PersistentVolumeClaimKind,
				Name:      claimName,
				Namespace: testNamespace,
			},
			Type:    corev1.EventTypeWarning,
			Reason:  "ProvisioningFailed",
			Message: "multi-node access mode is not supported",
		}))

		fixture.reconcile()

		ready := fixture.ready()
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, "StorageProvisioningFailed", ready.Reason)
		assert.Equal(t, "Volume "+claimName+" of WorkspaceEnvironment py: PersistentVolumeClaim provisioning failed: ProvisioningFailed: multi-node access mode is not supported", ready.Message)
	})

	t.Run("a volume Pending for too long", func(t *testing.T) {
		t.Parallel()

		workspace := environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: "py"})
		controller := true
		stale := &corev1.PersistentVolumeClaim{
			Name:              claimName,
			Namespace:         testNamespace,
			CreationTimestamp: metav1.NewTime(time.Now().Add(-environmentClaimPendingTimeout - time.Minute)),
			Annotations:       map[string]string{workspaceobj.WorkspaceRevisionAnnotation: "3"},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: workspacesv1alpha1.GroupVersion.String(),
				Kind:       "Workspace",
				Name:       workspace.Name,
				UID:        workspace.UID,
				Controller: &controller,
			}},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
		}
		fixture := newEnvironmentsFixture(t, workspace, cloned(), stale)
		fixture.start()

		fixture.reconcile()

		ready := fixture.ready()
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, reasonEnvironmentVolumePending, ready.Reason)
		assert.Contains(t, ready.Message, "Volume "+claimName+" of WorkspaceEnvironment py has been Pending for more than 5m0s")
	})
}

func TestWorkspaceWithoutReplayMountsNoTools(t *testing.T) {
	t.Parallel()

	cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
		Revision:        3,
		VolumeClaimName: testPrefixRevision,
	})
	fixture := newEnvironmentsFixture(t, environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name}), cloned)

	pod := fixture.start()

	assert.Nil(t, findPodVolume(pod, workspaceobj.EnvironmentToolsVolumeName))
}

func TestHomeProvisioning(t *testing.T) {
	t.Parallel()

	t.Run("waits for durable pins before creating the clone and reuses both claims on retry", func(t *testing.T) {
		t.Parallel()

		cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
			Revision:        3,
			VolumeClaimName: testPrefixRevision,
		})
		ws := environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name})
		f := newEnvironmentsFixture(t, ws, cloned)
		base, ok := f.client.(client.WithWatch)
		require.True(t, ok)

		failure := apierrors.NewServiceUnavailable("status unavailable")

		var homeName string

		f.reconciler.Client = interceptor.NewClient(base, interceptor.Funcs{
			SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
				if current, ok := obj.(*workspacesv1alpha1.Workspace); ok && sub == statusSubresource && current.Status.HomeVolumeClaimName != "" {
					homeName = current.Status.HomeVolumeClaimName
					return failure
				}

				return c.SubResource(sub).Update(ctx, obj, opts...)
			},
		})
		_, err := f.reconciler.Reconcile(t.Context(), reconcile.Request{NamespacedName: f.key})
		require.ErrorIs(t, err, failure)
		require.NotEmpty(t, homeName)
		home := f.claim(homeName)
		require.True(t, metav1.IsControlledBy(home, ws))
		require.Empty(t, f.workspace().Status.Environments)

		key := client.ObjectKey{Namespace: ws.Namespace, Name: volumeclaim.WorkspaceEnvironmentName(ws.Name, cloned.Name)}
		require.True(t, apierrors.IsNotFound(base.Get(t.Context(), key, new(corev1.PersistentVolumeClaim))))

		f.reconciler.Client = base
		f.reconcile()
		status := f.workspace().Status
		require.Equal(t, homeName, status.HomeVolumeClaimName)
		require.Len(t, status.Environments, 1)
		pin := status.Environments[0]
		require.Equal(t, key.Name, pin.VolumeClaimName)
		require.Equal(t, int64(3), pin.Revision)

		for _, kind := range []string{workspacesv1alpha1.WorkspaceConditionReady, workspacesv1alpha1.WorkspaceConditionStorageReady} {
			condition := meta.FindStatusCondition(status.Conditions, kind)
			require.NotNil(t, condition)
			assert.Equal(t, "Provisioning", condition.Reason)
			assert.Equal(t, metav1.ConditionFalse, condition.Status)
		}

		claim := f.claim(key.Name)
		require.True(t, metav1.IsControlledBy(claim, ws))
		require.NotNil(t, claim.Spec.DataSource)
		assert.Equal(t, testPrefixRevision, claim.Spec.DataSource.Name)

		f.reconcile()
		assert.Equal(t, home, f.claim(homeName))
		assert.Equal(t, claim, f.claim(key.Name))
		assert.Equal(t, status.Environments, f.workspace().Status.Environments)
	})
}

func TestWorkspaceKeepsPinnedPrefixRevision(t *testing.T) {
	t.Parallel()

	cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
		Revision:        3,
		VolumeClaimName: testPrefixRevision,
	})
	fixture := newEnvironmentsFixture(t, environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name}), cloned)
	fixture.start()

	require.NoError(t, fixture.client.Get(context.Background(), client.ObjectKeyFromObject(cloned), cloned))
	cloned.Status.CurrentRevision = 4
	cloned.Status.Revisions = append([]workspacesv1alpha1.EnvironmentRevision{{
		Revision:        4,
		VolumeClaimName: "py-rev-4",
	}}, cloned.Status.Revisions...)
	require.NoError(t, fixture.client.Status().Update(context.Background(), cloned))
	fixture.reconcile()

	pins := fixture.workspace().Status.Environments
	require.Len(t, pins, 1)
	assert.Equal(t, int64(3), pins[0].Revision, "a later revision does not change the pin")
	assert.Equal(t, testPrefixRevision, fixture.claim(pins[0].VolumeClaimName).Spec.DataSource.Name)
}

func TestWorkspaceSeedsHomeFromHomeEnvironmentImage(t *testing.T) {
	t.Parallel()

	home := testHomeEnvironmentWith(workspacesv1alpha1.EnvironmentRevision{
		Revision: 5,
		Image:    testCapturedImage,
	})
	fixture := newEnvironmentsFixture(t, environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: home.Name}), home)

	pod := fixture.start()

	workspace := fixture.workspace()
	assert.Nil(t, fixture.claim(workspace.Status.HomeVolumeClaimName).Spec.DataSource, "the home is seeded, not cloned")
	assert.Equal(t, testCapturedImage, pod.Spec.Containers[0].Image, "run the captured image, which carries the system changes")
	seed := findInitContainer(pod, rcplatform.SeedHomeContainerName)
	require.NotNil(t, seed)
	assert.Equal(t, testCapturedImage, seed.Image)
	assert.Equal(t, []workspacesv1alpha1.PinnedEnvironment{{
		Name:            home.Name,
		Revision:        5,
		Image:           testCapturedImage,
		VolumeClaimName: workspace.Status.HomeVolumeClaimName,
		Materialization: workspacesv1alpha1.EnvironmentMaterializationImage,
	}}, workspace.Status.Environments)
}

func TestWorkspaceClonesHomeAndRunsItsCapturedImage(t *testing.T) {
	t.Parallel()

	home := testHomeEnvironmentWith(workspacesv1alpha1.EnvironmentRevision{
		Revision:        5,
		VolumeClaimName: "ubuntu-dev-rev-5",
		Image:           testCapturedImage,
	})
	fixture := newEnvironmentsFixture(t, environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: home.Name}), home)

	pod := fixture.start()

	workspace := fixture.workspace()
	assert.Equal(t, "ubuntu-dev-rev-5", fixture.claim(workspace.Status.HomeVolumeClaimName).Spec.DataSource.Name)
	assert.Equal(t, testCapturedImage, pod.Spec.Containers[0].Image)
	assert.Nil(t, findInitContainer(pod, rcplatform.SeedHomeContainerName), "a cloned home is not seeded")
	require.Len(t, workspace.Status.Environments, 1)
	assert.Equal(t, workspacesv1alpha1.EnvironmentMaterializationClone, workspace.Status.Environments[0].Materialization)
	outdated := meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionOutdated)
	require.NotNil(t, outdated)
	assert.Equal(t, metav1.ConditionFalse, outdated.Status, "the captured image is the revision's own")
}

func TestWorkspaceReportsInvalidEnvironments(t *testing.T) {
	t.Parallel()

	home := func(name string) *workspacesv1alpha1.WorkspaceEnvironment {
		environment := testHomeEnvironmentWith(workspacesv1alpha1.EnvironmentRevision{
			Revision:        1,
			VolumeClaimName: name + "-rev-1",
		})
		environment.Name = name

		return environment
	}
	windows := testPrefixEnvironment("winget", workspacesv1alpha1.EnvironmentRevision{
		Revision:        1,
		VolumeClaimName: "winget-rev-1",
	})
	windows.Spec.OS = corev1.Windows
	escaping := testPrefixEnvironment("ml", workspacesv1alpha1.EnvironmentRevision{
		Revision:   1,
		EnvSpecRef: &workspacesv1alpha1.LocalReference{Name: "ml-rev-1"},
	})

	tests := []struct {
		name    string
		entries []workspacesv1alpha1.WorkspaceEnvironmentReference
		reason  string
	}{
		{
			name: "more than one Home environment",
			entries: []workspacesv1alpha1.WorkspaceEnvironmentReference{
				{Name: testHomeEnvironment},
				{Name: testEnvironmentFedora},
			},
			reason: workspaceobj.ReasonMultipleHomeEnvironments,
		},
		{
			name: "a default naming the Home environment",
			entries: []workspacesv1alpha1.WorkspaceEnvironmentReference{
				{Name: testHomeEnvironment, Default: true},
			},
			reason: workspaceobj.ReasonDefaultHomeEnvironment,
		},
		{
			name: "an environment for another OS",
			entries: []workspacesv1alpha1.WorkspaceEnvironmentReference{
				{Name: windows.Name},
			},
			reason: workspaceobj.ReasonEnvironmentOSMismatch,
		},
		{
			name: "an overlay outside its Prefix directory",
			entries: []workspacesv1alpha1.WorkspaceEnvironmentReference{
				{Name: escaping.Name},
			},
			reason: reasonEnvironmentMountPathConflict,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fixture := newEnvironmentsFixture(t, environmentsWorkspace(tt.entries...),
				home(testHomeEnvironment),
				home(testEnvironmentFedora),
				windows.DeepCopy(),
				escaping.DeepCopy(),
				envSpecConfigMap("ml-rev-1", testEscapingEnvSpec),
			)

			fixture.reconcile()
			fixture.reconcile()

			ready := fixture.ready()
			assert.Equal(t, metav1.ConditionFalse, ready.Status)
			assert.Equal(t, tt.reason, ready.Reason)
			assert.NotEmpty(t, ready.Message)
			assert.Empty(t, fixture.workspace().Status.HomeVolumeClaimName, "do not create the home")
			assert.Error(t, fixture.client.Get(context.Background(), fixture.key, new(corev1.Pod)), "do not start the runtime")
		})
	}
}

func TestWorkspaceReportsUnavailableSystemReplay(t *testing.T) {
	t.Parallel()

	withSystem := func(revision workspacesv1alpha1.EnvironmentRevision) *workspacesv1alpha1.WorkspaceEnvironment {
		revision.Revision = 1
		revision.VolumeClaimName = testHomeRevision
		revision.EnvSpecRef = &workspacesv1alpha1.LocalReference{Name: testHomeRevision}

		return testHomeEnvironmentWith(revision)
	}
	legacy := testHomeEnvironmentWith(workspacesv1alpha1.EnvironmentRevision{
		Revision:        1,
		VolumeClaimName: testHomeRevision,
	})
	meta.SetStatusCondition(&legacy.Status.Conditions, metav1.Condition{
		Type:   workspacesv1alpha1.WorkspaceEnvironmentConditionSystemChangesNeedImage,
		Status: metav1.ConditionTrue,
		Reason: "SystemWithoutImage",
	})

	tests := []struct {
		name        string
		environment *workspacesv1alpha1.WorkspaceEnvironment
		unavailable bool
	}{
		{
			name:        "a revision whose EnvSpec changes the system without a captured image",
			environment: withSystem(workspacesv1alpha1.EnvironmentRevision{}),
			unavailable: true,
		},
		{
			name:        "a revision whose captured image carries the system changes",
			environment: withSystem(workspacesv1alpha1.EnvironmentRevision{Image: testCapturedImage}),
		},
		{
			name:        "a revision without an EnvSpec whose Environment reports SystemChangesNeedImage",
			environment: legacy,
			unavailable: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fixture := newEnvironmentsFixture(t,
				environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: testHomeEnvironment}),
				tt.environment.DeepCopy(),
				envSpecConfigMap(testHomeRevision, testAptEnvSpec),
			)

			fixture.reconcile()

			ready := fixture.ready()
			if !tt.unavailable {
				assert.NotEqual(t, reasonSystemReplayUnavailable, ready.Reason)
				assert.NotEmpty(t, fixture.workspace().Status.HomeVolumeClaimName)

				return
			}

			assert.Equal(t, metav1.ConditionFalse, ready.Status)
			assert.Equal(t, reasonSystemReplayUnavailable, ready.Reason)
			assert.Contains(t, ready.Message, "distribution.image")
			assert.Empty(t, fixture.workspace().Status.HomeVolumeClaimName, "do not create the home")
		})
	}
}

// ROOT CAUSE:
//
// workspaceTopologyHash omitted spec.environments and resolved Prefix
// environments, so changing spec.environments on a running Workspace left the
// Pod topology annotation unchanged and never recreated the Pod or updated its
// mounts and activation.
//
// Including spec.environments and resolved Prefix pins in workspaceTopologyHash
// triggers Pod replacement and re-materializes the environments ConfigMap.
func TestWorkspaceEnvironmentsTopologyConvergence(t *testing.T) {
	t.Parallel()

	t.Run("adding a Prefix environment replaces the running Pod and mounts it", func(t *testing.T) {
		t.Parallel()

		cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
			Revision:        3,
			VolumeClaimName: testPrefixRevision,
		})
		captured := testPrefixEnvironment(testEnvironmentNode, workspacesv1alpha1.EnvironmentRevision{
			Revision: 2,
			Image:    testCapturedImage,
		})
		fixture := newEnvironmentsFixture(
			t,
			environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name}),
			cloned,
			captured,
		)
		fixture.start()
		fixture.markPodReady()
		fixture.reconcile()
		assert.Equal(t, metav1.ConditionTrue, fixture.ready().Status)

		ws := fixture.workspace()
		ws.Spec.Environments = append(ws.Spec.Environments, workspacesv1alpha1.WorkspaceEnvironmentReference{Name: captured.Name})
		require.NoError(t, fixture.client.Update(context.Background(), ws))

		fixture.reconcile()
		assert.Equal(t, "Replacing", fixture.ready().Reason)
		assert.True(t, apierrors.IsNotFound(fixture.client.Get(context.Background(), fixture.key, new(corev1.Pod))))

		fixture.reconcile()

		pod := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(context.Background(), fixture.key, pod))
		assert.Contains(t, pod.Spec.Containers[0].VolumeMounts, corev1.VolumeMount{
			Name:      "rc-env-1",
			MountPath: testEnvironmentNodeMount,
			ReadOnly:  true,
			SubPath:   testEnvironmentNodeSub,
		})
	})

	t.Run("changing the default environment replaces the running Pod and updates activation", func(t *testing.T) {
		t.Parallel()

		cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
			Revision:        3,
			VolumeClaimName: testPrefixRevision,
		})
		captured := testPrefixEnvironment(testEnvironmentNode, workspacesv1alpha1.EnvironmentRevision{
			Revision: 2,
			Image:    testCapturedImage,
		})
		fixture := newEnvironmentsFixture(
			t,
			environmentsWorkspace(
				workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name},
				workspacesv1alpha1.WorkspaceEnvironmentReference{Name: captured.Name},
			),
			cloned,
			captured,
		)
		fixture.start()
		fixture.markPodReady()
		fixture.reconcile()

		ws := fixture.workspace()
		ws.Spec.Environments[0].Default = true
		require.NoError(t, fixture.client.Update(context.Background(), ws))

		fixture.reconcile()
		assert.Equal(t, "Replacing", fixture.ready().Reason)

		fixture.reconcile()

		var activation processruntime.RuntimeActivation

		require.NoError(t, json.Unmarshal([]byte(fixture.configMap().Data[workspaceobj.EnvironmentActivationKey]), &activation))
		assert.Equal(t, "py", activation.Default)
	})

	t.Run("removing all environments replaces the running Pod and drops activation", func(t *testing.T) {
		t.Parallel()

		cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
			Revision:        3,
			VolumeClaimName: testPrefixRevision,
		})
		fixture := newEnvironmentsFixture(
			t,
			environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name}),
			cloned,
		)
		fixture.start()
		fixture.markPodReady()
		fixture.reconcile()

		ws := fixture.workspace()
		ws.Spec.Environments = nil
		require.NoError(t, fixture.client.Update(context.Background(), ws))

		fixture.reconcile()
		assert.Equal(t, "Replacing", fixture.ready().Reason)

		fixture.reconcile()

		pod := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(context.Background(), fixture.key, pod))
		assert.Nil(t, findPodVolume(pod, workspaceobj.EnvironmentConfigVolumeName))
		assert.NotContains(t, pod.Spec.Containers[0].Args, "--activation-file")
	})
}

// ROOT CAUSE:
//
// checkEnvironmentClaims treated a NotFound Prefix environment PVC as merely
// pending without recreating it or reporting loss, causing an infinite 2s
// requeue loop while the Pod waited for the deleted PVC.
//
// checkEnvironmentClaims now recreates a missing Prefix PVC when its source
// is still available, or reports VolumeClaimLost without requeuing when a
// cloned revision source PVC is gone.
func TestWorkspaceHandlesDeletedEnvironmentClaim(t *testing.T) {
	t.Parallel()

	t.Run("recreates an out-of-band deleted Prefix environment PVC while Pod is starting", func(t *testing.T) {
		t.Parallel()

		cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
			Revision:        3,
			VolumeClaimName: testPrefixRevision,
		})
		claimName := volumeclaim.WorkspaceEnvironmentName(testWorkspaceName, "py")
		fixture := newEnvironmentsFixture(
			t,
			environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name}),
			cloned,
		)
		fixture.start()

		claim := fixture.claim(claimName)
		require.NoError(t, fixture.client.Delete(context.Background(), claim))

		result := fixture.reconcileResult()
		assert.Equal(t, workspaceDependencyRequeue, result.RequeueAfter)

		recreated := fixture.claim(claimName)
		require.NotNil(t, recreated.Spec.DataSource)
		assert.Equal(t, testPrefixRevision, recreated.Spec.DataSource.Name)
		assert.Equal(t, "3", recreated.Annotations[workspaceobj.WorkspaceRevisionAnnotation])

		recreated.Status.Phase = corev1.ClaimBound
		require.NoError(t, fixture.client.Status().Update(context.Background(), recreated))
		result = fixture.reconcileResult()
		assert.Zero(t, result.RequeueAfter, "stop polling once the recreated PVC binds")
	})

	t.Run("reports VolumeClaimLost without spinning when a cloned Prefix source revision PVC is gone", func(t *testing.T) {
		t.Parallel()

		cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
			Revision:        3,
			VolumeClaimName: testPrefixRevision,
		})
		claimName := volumeclaim.WorkspaceEnvironmentName(testWorkspaceName, "py")
		fixture := newEnvironmentsFixture(
			t,
			environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name}),
			cloned,
		)
		fixture.start()

		// Remove the source revision PVC reference and delete the Workspace's PVC.
		require.NoError(t, fixture.client.Get(context.Background(), client.ObjectKeyFromObject(cloned), cloned))
		cloned.Status.Revisions[0].VolumeClaimName = ""
		require.NoError(t, fixture.client.Status().Update(context.Background(), cloned))
		require.NoError(t, fixture.client.Delete(context.Background(), fixture.claim(claimName)))

		result := fixture.reconcileResult()
		assert.Zero(t, result.RequeueAfter, "do not spin on an unrecoverable missing PVC")

		ready := fixture.ready()
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimLost, ready.Reason)
		assert.Contains(t, ready.Message, claimName)
	})
}

// ROOT CAUSE:
//
// WorkspaceReconciler only rendered <ws>-environments ConfigMap when creating
// a new Pod and did not watch owned ConfigMaps, so deleting or drifting the
// ConfigMap while the Pod existed was never reconciled.
//
// Reconcile now ensures <ws>-environments ConfigMap matches desired data even
// while the Pod exists, and SetupWithManager owns ConfigMaps.
func TestWorkspaceReconcilesEnvironmentConfigMapDrift(t *testing.T) {
	t.Parallel()

	t.Run("recreates a deleted environments ConfigMap while the Pod is running", func(t *testing.T) {
		t.Parallel()

		cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
			Revision:        3,
			VolumeClaimName: testPrefixRevision,
			Activation: &workspacesv1alpha1.EnvironmentActivation{
				PathPrepend: []string{testEnvironmentPyBin},
			},
		})
		fixture := newEnvironmentsFixture(
			t,
			environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name, Default: true}),
			cloned,
		)
		fixture.start()
		fixture.markPodReady()
		fixture.reconcile()

		require.NoError(t, fixture.client.Delete(context.Background(), fixture.configMap()))

		fixture.reconcile()
		recreated := fixture.configMap()

		var activation processruntime.RuntimeActivation

		require.NoError(t, json.Unmarshal([]byte(recreated.Data[workspaceobj.EnvironmentActivationKey]), &activation))
		assert.Equal(t, "py", activation.Default)
		assert.True(t, metav1.IsControlledBy(recreated, fixture.workspace()))
	})

	t.Run("restores drifted environments ConfigMap data while the Pod is running", func(t *testing.T) {
		t.Parallel()

		cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
			Revision:        3,
			VolumeClaimName: testPrefixRevision,
			Activation: &workspacesv1alpha1.EnvironmentActivation{
				PathPrepend: []string{testEnvironmentPyBin},
			},
		})
		fixture := newEnvironmentsFixture(
			t,
			environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name, Default: true}),
			cloned,
		)
		fixture.start()
		fixture.markPodReady()
		fixture.reconcile()

		cm := fixture.configMap()
		cm.Data[workspaceobj.EnvironmentActivationKey] = "corrupted"
		require.NoError(t, fixture.client.Update(context.Background(), cm))

		fixture.reconcile()
		restored := fixture.configMap()

		var activation processruntime.RuntimeActivation

		require.NoError(t, json.Unmarshal([]byte(restored.Data[workspaceobj.EnvironmentActivationKey]), &activation))
		assert.Equal(t, "py", activation.Default)
	})
}

// ROOT CAUSE:
//
// A clone could allocate its destination from cluster defaults without
// establishing the mode and ownership of the revision it was copying.
// Planning must reject conflicting sources before creating the home.
func TestHomeCloneConstraints(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		missing  bool
		lost     bool
		foreign  bool
		explicit *corev1.PersistentVolumeMode
		reason   string
	}{
		{
			name:    "waits for a missing source",
			missing: true,
			reason:  workspaceobj.ReasonEnvironmentNotReady,
		},
		{
			name:   "rejects a lost source",
			lost:   true,
			reason: workspacesv1alpha1.ReasonVolumeClaimLost,
		}, {
			name:    "rejects a foreign source",
			foreign: true,
			reason:  workspacesv1alpha1.ReasonVolumeClaimConflict,
		},
		{
			name:     "rejects explicit Block when the source is Filesystem",
			explicit: new(corev1.PersistentVolumeBlock),
			reason:   workspaceobj.ReasonIncompatibleRuntimeCapabilities,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := testHomeEnvironmentWith(workspacesv1alpha1.EnvironmentRevision{
				Revision:        1,
				VolumeClaimName: testHomeRevision,
			})
			ws := environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: env.Name})
			ws.Spec.Storage.VolumeMode = tc.explicit
			fixture := newEnvironmentsFixture(t, ws, env)
			source := fixture.claim(testHomeRevision)
			if tc.missing {
				require.NoError(t, fixture.client.Delete(t.Context(), source))
			}
			if tc.lost {
				source.Status.Phase = corev1.ClaimLost
				require.NoError(t, fixture.client.Status().Update(t.Context(), source))
			}
			if tc.foreign {
				source.OwnerReferences = nil
				require.NoError(t, fixture.client.Update(t.Context(), source))
			}

			fixture.reconcile()
			assert.Equal(t, tc.reason, fixture.ready().Reason)

			claims := new(corev1.PersistentVolumeClaimList)
			require.NoError(t, fixture.client.List(t.Context(), claims))

			for _, claim := range claims.Items {
				assert.Equal(t, testHomeRevision, claim.Name)
			}
		})
	}
}

func TestMaterializedHome(t *testing.T) {
	t.Parallel()

	env := testHomeEnvironmentWith(workspacesv1alpha1.EnvironmentRevision{
		Revision:        1,
		VolumeClaimName: testHomeRevision,
	})
	ws := environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: env.Name})
	fixture := newEnvironmentsFixture(t, ws, env)
	fixture.start()
	fixture.markPodReady()
	home := fixture.workspace().Status.HomeVolumeClaimName
	require.NoError(t, fixture.client.Delete(t.Context(), fixture.claim(testHomeRevision)))
	fixture.reconcile()
	assert.Equal(t, home, fixture.workspace().Status.HomeVolumeClaimName)
	assert.Equal(t, metav1.ConditionTrue, fixture.ready().Status)

	// Once the destination has been recorded, losing it must not trigger
	// another attempt to clone a possibly different Environment revision.
	require.NoError(t, fixture.client.Delete(t.Context(), fixture.claim(home)))
	fixture.reconcile()
	assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimLost, fixture.ready().Reason)
}
