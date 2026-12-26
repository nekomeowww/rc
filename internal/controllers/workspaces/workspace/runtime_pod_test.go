package workspacectrl

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	testingclock "k8s.io/utils/clock/testing"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/common/lifecycle"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	environmentctrl "github.com/nekomeowww/rc/internal/controllers/workspaces/environment"
	execctrl "github.com/nekomeowww/rc/internal/controllers/workspaces/exec"
	"github.com/nekomeowww/rc/internal/datad/gateway"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/dataplanesecrets"
	"github.com/nekomeowww/rc/internal/models/dockerpvcs"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
	needyobj "github.com/nekomeowww/rc/internal/objects/workspaces/needy"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/internal/version"
	"github.com/nekomeowww/rc/pkg/cliargs"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/podresize"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const (
	testLXCFSDir          = "/var/lib/lxcfs"
	testLXCFSWindowsImage = "example/lxcfs-windows"
)

func lxcfsVolumeNames(pod *corev1.Pod) []string {
	names := make([]string, 0)

	for _, volume := range pod.Spec.Volumes {
		if strings.HasPrefix(volume.Name, "lxcfs-") {
			names = append(names, volume.Name)
		}
	}

	return names
}

func TestLXCFS(t *testing.T) {
	t.Parallel()

	t.Run("applies only to Linux Workspaces", func(t *testing.T) {
		t.Parallel()

		for _, test := range []struct {
			name    string
			os      corev1.OSName
			volumes int
		}{
			{
				name:    "linux",
				os:      corev1.Linux,
				volumes: 8,
			},
			{
				name:    "windows",
				os:      corev1.Windows,
				volumes: 0,
			},
		} {
			t.Run(test.name, func(t *testing.T) {
				t.Parallel()
				requirements := require.New(t)
				scheme := newTestScheme(t)
				kube := fake.NewClientBuilder().WithScheme(scheme).Build()
				reconciler := &WorkspaceReconciler{
					Client:    kube,
					APIReader: kube,
					Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
						cfg.Runtime.RunnerImage = testLinuxImage
						cfg.Runtime.WindowsRunnerImage = testLXCFSWindowsImage
						cfg.Runtime.LXCFSDir = testLXCFSDir
					}),
				}
				ws := &workspacesv1alpha1.Workspace{
					Name: "lxcfs", Namespace: "runtime-test", UID: "lxcfs-uid",
					Spec: workspacesv1alpha1.WorkspaceSpec{
						OS:      test.os,
						Storage: &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
					},
				}
				resolved, err := resolveWorkspaceBase(context.Background(), reconciler, ws)
				requirements.NoError(err)

				pod, err := workspaceobj.BuildRuntimePod(ws, resolved)
				requirements.NoError(err)
				assert.Len(t, lxcfsVolumeNames(pod), test.volumes)
			})
		}
	})

	t.Run("changes the plan fingerprint", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{}
		resolved := &workspaceobj.ResolvedWorkspace{Runtime: testRCPlatform(t), Image: testRunnerImage}

		baseHash, err := workspaceobj.ComputePlanFingerprint(ws, resolved)
		require.NoError(t, err)
		// An empty directory keeps the fingerprint of a runtime without
		// LXCFS, so it does not replace existing runtime Pods.
		assert.Equal(t, testLinuxPlanFingerprint, baseHash)

		resolved.LXCFSDir = testLXCFSDir
		lxcfsHash, err := workspaceobj.ComputePlanFingerprint(ws, resolved)
		require.NoError(t, err)
		assert.NotEqual(t, baseHash, lxcfsHash, "enabling LXCFS changes the Pod volumes and the plan")
	})

	t.Run("rolls an idle runtime when enabled", func(t *testing.T) {
		t.Parallel()
		assertions := assert.New(t)
		requirements := require.New(t)
		ctx := context.Background()
		fixture := newPodMetadataFixture(t, workspacesv1alpha1.WorkspaceSpec{})

		fixture.reconcile(t)

		pod := new(corev1.Pod)
		requirements.NoError(fixture.client.Get(ctx, fixture.key, pod), "create the runtime Pod")
		assertions.Empty(lxcfsVolumeNames(pod))
		fixture.reconcile(t)
		assertions.Zero(fixture.podDeletes.Load(), "keep the runtime Pod while LXCFS is disabled")

		fixture.reconciler.Config = newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
			cfg.Runtime.LXCFSDir = testLXCFSDir
		})
		fixture.reconcile(t)
		assertions.True(apierrors.IsNotFound(fixture.client.Get(ctx, fixture.key, new(corev1.Pod))), "replace the idle runtime Pod")
		assertions.Equal("Replacing", fixture.readyReason(t))

		fixture.reconcile(t)

		replacement := new(corev1.Pod)
		requirements.NoError(fixture.client.Get(ctx, fixture.key, replacement), "create the replacement runtime Pod")
		assertions.Len(lxcfsVolumeNames(replacement), 8, "the replacement mounts the LXCFS files")
	})

	t.Run("reserves the mount name prefix", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Mounts: []workspacesv1alpha1.WorkspaceMount{
					{
						Name: "lxcfs-proc-stat",
						Path: "src",
					},
				},
			},
		}
		reconciler := &WorkspaceReconciler{Config: newTestManagerConfigStore(t)}
		resolved := &workspaceobj.ResolvedWorkspace{
			Runtime:       testRCPlatform(t),
			ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, context.Background(), ws),
		}

		err := (&workspace.Workspace{Raw: ws, Plan: resolved}).ResolveDependencies(context.Background(), reconciler.kube().Client())
		rej, ok := asRejection(err)
		require.True(t, ok)
		assert.NotEqual(t, "ReservedMountName", rej.Reason, "allow the name while LXCFS is disabled")

		resolved.LXCFSDir = testLXCFSDir
		err = (&workspace.Workspace{Raw: ws, Plan: resolved}).ResolveDependencies(context.Background(), reconciler.kube().Client())
		rej, ok = asRejection(err)
		require.True(t, ok)
		assert.Equal(t, "ReservedMountName", rej.Reason, "reject a mount name that collides with an LXCFS volume")
	})
}

func TestWindowsRuntime(t *testing.T) {
	t.Parallel()

	t.Run("builds the runtime Pod", func(t *testing.T) {
		t.Parallel()
		assertions, requirements := assert.New(t), require.New(t)
		ws := &workspacesv1alpha1.Workspace{
			Name: "electron", Namespace: "runtime-test", UID: "workspace-uid",
			Spec: workspacesv1alpha1.WorkspaceSpec{OS: corev1.Windows, NodeSelector: map[string]string{"pool": "desktop"}, Tolerations: []corev1.Toleration{{Key: "os", Value: string(corev1.Windows), Operator: corev1.TolerationOpEqual, Effect: corev1.TaintEffectNoSchedule}}},
		}
		action := lifecycle.Action{Script: `New-Item -ItemType Directory C:\workspace\app`}
		resolved := &workspaceobj.ResolvedWorkspace{Image: "example/runner:windows", Initializers: []workspaceobj.WorkspaceInitializer{{Name: "checkout", Image: "example/runner:windows", Action: action}}, BeforeStop: []lifecycle.Action{{Command: []string{"node.exe", "cleanup.cjs"}}}}
		pod, err := workspaceobj.BuildRuntimePod(ws, resolved)
		requirements.NoError(err)
		assertions.Equal(corev1.Windows, pod.Spec.OS.Name)
		assertions.Equal(string(corev1.Windows), pod.Spec.NodeSelector[corev1.LabelOSStable])
		assertions.Equal("desktop", pod.Spec.NodeSelector["pool"])
		assertions.Equal(ws.Spec.Tolerations, pod.Spec.Tolerations)
		assertions.Nil(pod.Spec.SecurityContext.RunAsUser)
		assertions.Nil(pod.Spec.SecurityContext.FSGroup)
		assertions.Nil(pod.Spec.SecurityContext.SeccompProfile)
		assertions.Empty(pod.Spec.InitContainers, "local checkout must be prepared in the same writable layer as the runtime")
		requirements.Len(pod.Spec.Containers, 1)
		container := pod.Spec.Containers[0]
		assertions.Empty(container.Command, "retain image entrypoint session initialization")
		assertions.Equal([]string{testWindowsExecutable, podmanifest.RunSubcommand, "--container=rc-kube"}, container.Args[:3])
		assertions.True(strings.HasPrefix(container.Args[3], "--manifest="), "the runtime container receives the Pod Manifest")
		requirements.Len(container.Args, 8)
		assertions.Equal([]string{"--socket=" + testWindowsEndpoint, `--state-dir=C:\home\agent\.rc\processes`, "--transcript-scope=workspace/workspace-uid"}, container.Args[4:7])
		encodedActions, ok := strings.CutPrefix(container.Args[7], "--initialize-actions=")
		requirements.True(ok, "the runtime container receives the initialize actions")

		actions, err := lifecycle.Decode(encodedActions)
		requirements.NoError(err)
		assertions.Equal([]lifecycle.Action{action}, actions)
		assertions.Nil(container.SecurityContext)
		assertions.Equal([]string{testWindowsExecutable, "health", "--socket=" + testWindowsEndpoint}, container.ReadinessProbe.Exec.Command)
		assertions.Equal(testWindowsExecutable, container.Lifecycle.PreStop.Exec.Command[0])
		assertions.Equal(`C:\home\agent`, container.VolumeMounts[0].MountPath)

		for _, mount := range container.VolumeMounts {
			assertions.NotEqual(`C:\workspace`, mount.MountPath, "preserve a local filesystem for build caches")
		}
	})

	t.Run("uses linked Worktree mount paths", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)

		worktree := &repositoriesv1alpha1.Worktree{
			Name: "feature", Namespace: testNamespace,
			Status: repositoriesv1alpha1.WorktreeStatus{VolumeClaimName: "child", WorktreePath: "/repository/worktree/feature", Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue}}},
		}
		kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(worktree).Build()
		reconciler := &WorkspaceReconciler{Client: kube, APIReader: kube, Config: newTestManagerConfigStore(t)}
		platform, err := podspec.Resolve(podspec.Target{OS: corev1.Windows})
		require.NoError(t, err)

		ws := &workspacesv1alpha1.Workspace{Namespace: testNamespace, Spec: workspacesv1alpha1.WorkspaceSpec{OS: corev1.Windows, Mounts: []workspacesv1alpha1.WorkspaceMount{{Name: testWindowsMount, Path: testWindowsMount, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: "feature"}}}}}
		winCfg := resolveTestWorkspaceConfig(t, reconciler, context.Background(), ws)
		resolved := &workspaceobj.ResolvedWorkspace{Runtime: platform, ManagerConfig: winCfg}
		err = (&workspace.Workspace{Raw: ws, Plan: resolved}).ResolveDependencies(context.Background(), reconciler.kube().Client())
		require.NoError(t, err)
		// Git for Windows resolves the existing /mnt/... gitdir on drive C.
		// Preserve that hidden volume root instead of rewriting shared Git metadata.
		require.Len(t, resolved.VolumeMounts, 2)
		assert.Equal(t, `C:\workspace\code`, resolved.VolumeMounts[0].MountPath)
		assert.Equal(t, "worktree/feature", resolved.VolumeMounts[0].SubPath)
		assert.Equal(t, `C:\mnt\rc\worktrees\feature`, resolved.VolumeMounts[1].MountPath)
		require.Len(t, resolved.WriteClaims, 1, "Windows retains the same exclusive Worktree lease")

		ws.Spec.Mounts[0].ReadOnly = true
		resolved = &workspaceobj.ResolvedWorkspace{Runtime: platform, ManagerConfig: winCfg}
		err = (&workspace.Workspace{Raw: ws, Plan: resolved}).ResolveDependencies(context.Background(), reconciler.kube().Client())
		require.NoError(t, err)
		assert.Empty(t, resolved.WriteClaims)

		for _, mount := range resolved.VolumeMounts {
			assert.True(t, mount.ReadOnly, "the hidden metadata mount must also remain read-only")
		}

		for _, invalidPath := range []string{`..\escape`, `C:\escape`, "../escape"} {
			ws.Spec.Mounts[0].Path = invalidPath
			err = (&workspace.Workspace{Raw: ws, Plan: &workspaceobj.ResolvedWorkspace{Runtime: platform, ManagerConfig: winCfg}}).ResolveDependencies(context.Background(), reconciler.kube().Client())
			rej, ok := asRejection(err)
			require.True(t, ok)
			assert.Equal(t, "InvalidMountPath", rej.Reason)
		}
	})

	t.Run("runs deferred mounts in the main runtime image", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)

		worktree := &repositoriesv1alpha1.Worktree{
			Name: "generated", Namespace: testNamespace, Labels: map[string]string{"workspaces.rc.ayaka.io/generated-for": string(corev1.Windows)},
			Spec:   repositoriesv1alpha1.WorktreeSpec{Branch: "rc/generated"},
			Status: repositoriesv1alpha1.WorktreeStatus{VolumeClaimName: "generated", WorktreePath: "/repository", Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.WorktreeConditionVolumeReady, Status: metav1.ConditionTrue}}},
		}
		kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(worktree).Build()
		reconciler := &WorkspaceReconciler{
			Client:    kube,
			APIReader: kube,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.Runtime.RunnerImage = testLinuxImage
			}),
		}
		platform, err := podspec.Resolve(podspec.Target{OS: corev1.Windows})
		require.NoError(t, err)

		ws := &workspacesv1alpha1.Workspace{Name: string(corev1.Windows), Namespace: testNamespace, Spec: workspacesv1alpha1.WorkspaceSpec{OS: corev1.Windows, Mounts: []workspacesv1alpha1.WorkspaceMount{{Name: testWindowsMount, Path: testWindowsMount, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name}}}}}
		winCfg := resolveTestWorkspaceConfig(t, reconciler, context.Background(), ws)
		resolved := &workspaceobj.ResolvedWorkspace{Runtime: platform, Image: "custom/windows", ManagerConfig: winCfg}
		err = (&workspace.Workspace{Raw: ws, Plan: resolved}).ResolveDependencies(context.Background(), reconciler.kube().Client())
		require.NoError(t, err)
		require.Len(t, resolved.Initializers, 1)
		assert.Equal(t, "custom/windows", resolved.Initializers[0].Image)
		assert.Empty(t, resolved.Initializers[0].Action.Command)
		assert.Contains(t, resolved.Initializers[0].Action.Script, "$LASTEXITCODE")
		assert.Equal(t, `C:\workspace\code`, resolved.Initializers[0].Action.WorkingDirectory)
		_, err = workspaceobj.BuildRuntimePod(ws, resolved)
		require.NoError(t, err, "a custom Windows image must not require a Linux initializer image")

		ws.Spec.Mounts[0].ReadOnly = true
		err = (&workspace.Workspace{Raw: ws, Plan: &workspaceobj.ResolvedWorkspace{Runtime: platform, ManagerConfig: winCfg}}).ResolveDependencies(context.Background(), reconciler.kube().Client())
		rej, ok := asRejection(err)
		require.True(t, ok)
		assert.Equal(t, "WorktreeNotReady", rej.Reason)
		assert.Zero(t, rej.RetryAfter, "the Worktree watch starts the next pass")
	})

	t.Run("builds the environment editor", func(t *testing.T) {
		t.Parallel()

		environment := &workspacesv1alpha1.WorkspaceEnvironment{Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{OS: corev1.Windows, Image: "example/windows"}}
		pod, err := environmentEditorPod(environment, "draft")
		require.NoError(t, err)
		assert.Equal(t, corev1.Windows, pod.Spec.OS.Name)
		assert.Empty(t, pod.Spec.InitContainers, "Windows has no sudoers initialization")
		assert.Nil(t, pod.Spec.SecurityContext.FSGroup)
		assert.Equal(t, `C:\home\agent`, pod.Spec.Containers[0].VolumeMounts[0].MountPath)
		assert.Equal(t, "draft", pod.Spec.Volumes[0].PersistentVolumeClaim.ClaimName)
	})

	t.Run("keeps process requests logical", func(t *testing.T) {
		t.Parallel()

		process := &workspacesv1alpha1.WorkspaceExec{Name: "electron", Spec: workspacesv1alpha1.WorkspaceExecSpec{Command: []string{"electron.exe", "main.cjs"}}}
		platform, err := podspec.Resolve(podspec.Target{OS: corev1.Windows})
		require.NoError(t, err)

		target := &execctrl.Target{Platform: platform, Runtime: processwire.Target{Executable: testWindowsExecutable, Endpoint: testWindowsEndpoint}, DefaultDirectory: podspec.WorkspaceDirectory}
		request, err := execctrl.BuildStartRequest(context.Background(), process, target)
		require.NoError(t, err)
		assert.Empty(t, request.WorkingDirectory)
		assert.Equal(t, processwire.DefaultDirectoryWorkspace, request.DefaultDirectory)
	})
}

func TestDarwinRuntimeUsesConfiguredHostStorage(t *testing.T) {
	t.Parallel()

	kube := fake.NewClientBuilder().Build()
	reconciler := &WorkspaceReconciler{
		Client:    kube,
		APIReader: kube,
		Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
			cfg.Runtime.RunnerImage = testLinuxImage
			cfg.Runtime.DarwinRunnerImage = "example/macos:26.3"
			cfg.Runtime.DarwinWorkspaceRoot = "/Users/user/.local/share/rc"
		}),
	}
	ws := &workspacesv1alpha1.Workspace{
		Name: "xcode", Namespace: "development",
		Spec: workspacesv1alpha1.WorkspaceSpec{OS: podspec.Darwin},
	}
	resolved, err := resolveWorkspaceBase(context.Background(), reconciler, ws)
	require.NoError(t, err)
	assert.Equal(t, "example/macos:26.3", resolved.Image)
	assert.Equal(t, "/Users/user/.local/share/rc/development/xcode", resolved.HomeHostPath)
	pod, err := workspaceobj.BuildRuntimePod(ws, resolved)
	require.NoError(t, err)
	assert.Nil(t, pod.Spec.OS)
	assert.Equal(t, "darwin", pod.Spec.NodeSelector[corev1.LabelOSStable])
	assert.Equal(t, resolved.HomeHostPath, pod.Spec.Volumes[0].HostPath.Path)
}

func TestHyperVVMRuntimeSkipsHomePVC(t *testing.T) {
	t.Parallel()

	kube := fake.NewClientBuilder().Build()
	reconciler := &WorkspaceReconciler{
		Client:    kube,
		APIReader: kube,
		Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
			cfg.Runtime.RunnerImage = testLinuxImage
			cfg.Runtime.WindowsRunnerImage = "hyperv/win11:base"
		}),
	}
	ws := &workspacesv1alpha1.Workspace{
		Name:      "win-desktop",
		Namespace: "rc-dev",
		Spec: workspacesv1alpha1.WorkspaceSpec{
			OS: corev1.Windows,
			NodeSelector: map[string]string{
				podspec.VirtualKubeletProviderKey: podspec.HyperVVirtualKubeletProvider,
			},
			Tolerations: []corev1.Toleration{
				{
					Key:      podspec.VirtualKubeletProviderKey,
					Value:    podspec.HyperVVirtualKubeletProvider,
					Operator: corev1.TolerationOpEqual,
					Effect:   corev1.TaintEffectNoSchedule,
				},
			},
		},
	}

	resolved, err := resolveWorkspaceBase(context.Background(), reconciler, ws)
	require.NoError(t, err)
	assert.Equal(t, "hyperv/win11:base", resolved.Image)
	assert.Empty(t, resolved.HomeClaimName)

	pod, err := workspaceobj.BuildRuntimePod(ws, resolved)
	require.NoError(t, err)
	require.NotNil(t, pod.Spec.OS)
	assert.Equal(t, corev1.Windows, pod.Spec.OS.Name)
	assert.Empty(t, pod.Spec.Volumes)
	assert.Empty(t, pod.Spec.Containers[0].VolumeMounts)
}

func TestPrefixEnvironmentEditorSetsToolDataDirEnv(t *testing.T) {
	t.Parallel()

	environment := &workspacesv1alpha1.WorkspaceEnvironment{
		Name:      "rust-env",
		Namespace: "default",
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			OS:    corev1.Linux,
			Image: "example/linux",
			Scope: workspacesv1alpha1.EnvironmentScopePrefix,
		},
	}
	pod, err := environmentEditorPod(environment, "draft")
	require.NoError(t, err)

	env := pod.Spec.Containers[0].Env
	assert.Contains(t, env, corev1.EnvVar{
		Name:  "RC_ENV_PREFIX",
		Value: "/opt/rc/envs/rust-env",
	})
	assert.Contains(t, env, corev1.EnvVar{
		Name:  "MISE_DATA_DIR",
		Value: "/opt/rc/envs/rust-env/.tools",
	})
	assert.Contains(t, env, corev1.EnvVar{
		Name:  "CARGO_HOME",
		Value: "/opt/rc/envs/rust-env/.tools/cargo",
	})
	assert.Contains(t, env, corev1.EnvVar{
		Name:  "RUSTUP_HOME",
		Value: "/opt/rc/envs/rust-env/.tools/rustup",
	})
}

func TestRCKubeInjection(t *testing.T) {
	t.Parallel()

	t.Run("keeps the plan fingerprint", func(t *testing.T) {
		t.Parallel()

		for _, test := range []struct {
			name string
			os   corev1.OSName
			hash string
		}{
			{
				name: "Linux",
				os:   corev1.Linux,
				hash: testLinuxPlanFingerprint,
			},
			{
				name: "Windows",
				os:   corev1.Windows,
				hash: "0acc7165b7ddaab8ed969eb6659bdc5e3f548fdceec9e24efd8e5d1fd9def09d",
			},
			{
				name: "Darwin",
				os:   podspec.Darwin,
				hash: "09d2a5ca6821768caccf991ef3104925b15157e1bfbe22095c47cfd84bf6ab77",
			},
		} {
			t.Run(test.name, func(t *testing.T) {
				t.Parallel()

				platform, err := podspec.Resolve(podspec.Target{OS: test.os})
				require.NoError(t, err)

				ws := &workspacesv1alpha1.Workspace{}
				resolved := &workspaceobj.ResolvedWorkspace{Runtime: platform, Image: testRunnerImage}

				hash, err := workspaceobj.ComputePlanFingerprint(ws, resolved)
				require.NoError(t, err)
				assert.Equal(t, test.hash, hash)

				resolved.RCKubeImage = "registry.example.com/rc/rc-kube:9.9.9"
				changed, err := workspaceobj.ComputePlanFingerprint(ws, resolved)
				require.NoError(t, err)
				assert.Equal(t, hash, changed, "a new controller version does not replace running Pods")
			})
		}
	})

	t.Run("installs the rc-kube of the controller", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		fixture := newPodMetadataFixture(t, workspacesv1alpha1.WorkspaceSpec{})

		fixture.reconcile(t)

		pod := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(ctx, fixture.key, pod))
		assert.Equal(t, version.DefaultRCKubeImage(), installImage(t, pod), "without a configured image, use the image of the controller version")
		assert.Equal(t, testRunnerImage, pod.Spec.Containers[0].Image, "the Workspace image still provides the userland")
		assert.Equal(t, podspec.RCKubeExecutable, pod.Spec.Containers[0].Command[0])
	})

	t.Run("keeps a running runtime on an image change", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		fixture := newPodMetadataFixture(t, workspacesv1alpha1.WorkspaceSpec{})
		fixture.reconciler.Config = newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
			cfg.Runtime.RCKubeImage = testRCKubeImage
		})

		fixture.reconcile(t)

		pod := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(ctx, fixture.key, pod))
		assert.Equal(t, testRCKubeImage, installImage(t, pod), "use the configured image")

		fixture.reconciler.Config = newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
			cfg.Runtime.RCKubeImage = "registry.example.com/rc/rc-kube:9.9.9"
		})
		fixture.reconcile(t)
		assert.Zero(t, fixture.podDeletes.Load(), "a controller upgrade does not replace the running runtime")
		require.NoError(t, fixture.client.Get(ctx, fixture.key, pod))
		assert.Equal(t, testRCKubeImage, installImage(t, pod), "the running runtime keeps the rc-kube it started with")
	})
}

func installImage(t *testing.T, pod *corev1.Pod) string {
	t.Helper()

	for _, volume := range pod.Spec.Volumes {
		if volume.Name == "rc-kube-bin" {
			require.NotNil(t, volume.Image)

			return volume.Image.Reference
		}
	}

	t.Fatal("rc-kube-bin volume not found on Pod")

	return ""
}

func TestWorkspaceDevicesMountRebuildAndWatch(t *testing.T) {
	t.Parallel()

	prepareLegacyPod := func(t *testing.T, fixture podMetadataFixture) {
		t.Helper()

		fixture.reconcile(t)

		pod := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(t.Context(), fixture.key, pod))

		filtered := make([]corev1.Volume, 0, len(pod.Spec.Volumes))
		for _, volume := range pod.Spec.Volumes {
			if volume.Name != podspec.DevicesVolumeName {
				filtered = append(filtered, volume)
			}
		}

		pod.Spec.Volumes = filtered
		require.NoError(t, fixture.client.Update(t.Context(), pod))

		pod.Status.Phase = corev1.PodRunning
		pod.Status.Conditions = []corev1.PodCondition{
			{
				Type:   corev1.PodReady,
				Status: corev1.ConditionTrue,
			},
		}
		require.NoError(t, fixture.client.Status().Update(t.Context(), pod))

		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:      deviceobj.WorkspaceDevicesSecretName(fixture.workspace.Name),
				Namespace: fixture.workspace.Namespace,
				Labels: map[string]string{
					metadata.LabelDeviceWorkspace: fixture.workspace.Name,
				},
			},
			Data: map[string][]byte{
				deviceobj.WorkspaceDevicesManifestKey: []byte(`{"devices":[{"name":"ios-dev"}]}`),
			},
		}
		require.NoError(t, fixture.client.Create(t.Context(), secret))
	}

	// ROOT CAUSE:
	//
	// Pod creation and replacement assumed every Windows runtime could mount
	// the devices Secret. Hyper-V cannot project it, so a missing volume must
	// never trigger replacement, even when the Secret lists attached devices.
	// Reference: ADR 0015, PR #610.
	t.Run("keeps a Hyper-V Pod when the devices Secret has entries", func(t *testing.T) {
		t.Parallel()

		fixture := newPodMetadataFixture(t, workspacesv1alpha1.WorkspaceSpec{
			OS: corev1.Windows,
			NodeSelector: map[string]string{
				podspec.VirtualKubeletProviderKey: podspec.HyperVVirtualKubeletProvider,
			},
		})
		prepareLegacyPod(t, fixture)

		fixture.reconcile(t)
		assert.Zero(t, fixture.podDeletes.Load())
		assert.Equal(t, workspaceobj.ReasonWorkspaceReady, fixture.readyReason(t))
	})

	t.Run("replaces a native Windows Pod missing the devices mount", func(t *testing.T) {
		t.Parallel()

		fixture := newPodMetadataFixture(t, workspacesv1alpha1.WorkspaceSpec{OS: corev1.Windows})
		prepareLegacyPod(t, fixture)

		fixture.reconcile(t)
		assert.Equal(t, int32(1), fixture.podDeletes.Load())
		assert.Equal(t, workspaceobj.ReasonReplacing, fixture.readyReason(t))
	})

	t.Run("replaces idle Pod lacking rc-devices when devices Secret has entries", func(t *testing.T) {
		t.Parallel()

		fixture := newPodMetadataFixture(t, workspacesv1alpha1.WorkspaceSpec{})
		prepareLegacyPod(t, fixture)

		fixture.reconcile(t)
		assert.Equal(t, int32(1), fixture.podDeletes.Load())
		assert.Equal(t, workspaceobj.ReasonReplacing, fixture.readyReason(t))

		current := new(workspacesv1alpha1.Workspace)
		require.NoError(t, fixture.client.Get(t.Context(), fixture.key, current))
		ready := meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Contains(t, ready.Message, "devices mount")
	})

	t.Run("defers devices mount replacement while processes are active without blocking sync", func(t *testing.T) {
		t.Parallel()

		fixture := newPodMetadataFixture(t, workspacesv1alpha1.WorkspaceSpec{})
		prepareLegacyPod(t, fixture)

		execObj := &workspacesv1alpha1.WorkspaceExec{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:      "active-exec",
				Namespace: fixture.workspace.Namespace,
			},
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
					Name: fixture.workspace.Name,
				},
			},
			Status: workspacesv1alpha1.WorkspaceExecStatus{
				Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning,
			},
		}
		require.NoError(t, fixture.client.Create(t.Context(), execObj))

		fixture.reconcile(t)
		assert.Zero(t, fixture.podDeletes.Load())
		assert.Equal(t, workspaceobj.ReasonWorkspaceReady, fixture.readyReason(t))
	})

	t.Run("enqueues Workspaces from a referenced or labeled devices Secret only", func(t *testing.T) {
		t.Parallel()

		referencing := &workspacesv1alpha1.Workspace{
			Name:      "referencing",
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				SecretRefs: []workspacesv1alpha1.LocalReference{
					{Name: "referenced-secret"},
				},
			},
		}
		kube := k8stest.NewFakeClientBuilder(t, referencing).
			WithIndex(&workspacesv1alpha1.Workspace{}, workspaceObjectRefIndex.Field, func(obj client.Object) []string {
				return referencedObjects(obj.(*workspacesv1alpha1.Workspace))
			}).
			Build()
		r := &WorkspaceReconciler{Client: kube}

		unlabeled := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:      "other-secret",
				Namespace: testNamespace,
			},
		}
		assert.Empty(t, r.workspacesForSecret(t.Context(), unlabeled))

		referenced := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:      "referenced-secret",
				Namespace: testNamespace,
			},
		}
		assert.Equal(t, []reconcile.Request{
			{
				Namespace: testNamespace,
				Name:      referencing.Name,
			},
		}, r.workspacesForSecret(t.Context(), referenced))

		labeled := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:      deviceobj.WorkspaceDevicesSecretName(testWorkspaceName),
				Namespace: testNamespace,
				Labels: map[string]string{
					metadata.LabelDeviceWorkspace: testWorkspaceName,
				},
			},
		}
		assert.Equal(t, []reconcile.Request{
			{
				Namespace: testNamespace,
				Name:      testWorkspaceName,
			},
		}, r.workspacesForSecret(t.Context(), labeled))
	})
}

func TestWorkspaceNeedyExecutorService(t *testing.T) {
	t.Parallel()

	ws := serviceWorkspace()
	ws.Spec.Needy = &workspacesv1alpha1.WorkspaceNeedy{Executor: &workspacesv1alpha1.WorkspaceNeedyExecutor{}}
	services, environment, reason, _ := workspaceobj.CompileWorkspaceServices(ws)
	require.Empty(t, reason)
	require.Len(t, services, 2)
	service := services[1]
	assert.Equal(t, workspaceobj.NeedyExecutorServiceName, service.Name)
	assert.Equal(t, "/opt/needy/bin/needy runner serve --address tcp://needy-daemon."+testNamespace+".svc:7400 "+
		"--name ws-"+ws.Name+" "+
		"--credential-env "+workspaceobj.NeedyCredentialVariable+" --roles executor --activity-hook /opt/rc/bin/rc-kube process touch",
		strings.Join(service.Command, " "))

	var credential *corev1.EnvVar

	for i := range environment {
		if source := environment[i].ValueFrom; source != nil && source.SecretKeyRef != nil && source.SecretKeyRef.Name == ws.Name+"-needy-runner" {
			credential = &environment[i]
		}
	}

	require.NotNil(t, credential)
	assert.Equal(t, needyobj.CredentialKey, credential.ValueFrom.SecretKeyRef.Key)

	ws.Spec.Services[0].Name = workspaceobj.NeedyExecutorServiceName
	_, _, reason, _ = workspaceobj.CompileWorkspaceServices(ws) //nolint:dogsled // test only inspects failure reason
	assert.Equal(t, workspaceobj.ReasonInvalidServiceEnvironment, reason)
}

func TestStorageArchiveWake(t *testing.T) {
	t.Parallel()

	t.Run("cancels an in-flight Job on wake", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)

		mode := storagev1.VolumeBindingWaitForFirstConsumer
		sc := &storagev1.StorageClass{
			Name:              testArchiveStorageClass,
			Provisioner:       testArchiveProvisioner,
			VolumeBindingMode: &mode,
		}

		wsObj := &workspacesv1alpha1.Workspace{
			Name:      "wake-race-ws",
			Namespace: testNamespace,
			UID:       types.UID("wake-race-uid"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image:        "alpine:3.20",
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testArchiveStorageClass,
					Size:             resource.MustParse("1Gi"),
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						Enabled: true,
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "workspace-wake-race-ws-home",
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
				},
			},
		}

		homePVC := &corev1.PersistentVolumeClaim{
			Name:      "workspace-wake-race-ws-home",
			Namespace: testNamespace,
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       testArchiveKind,
					Name:       wsObj.Name,
					UID:        wsObj.UID,
					Controller: new(true),
				},
			},
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: &sc.Name,
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceStorage: resource.MustParse("1Gi"),
					},
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}

		inFlightJob := &batchv1.Job{
			Name:      archiveobj.PushJobName(wsObj),
			Namespace: testNamespace,
			UID:       "in-flight-job",
			Status: batchv1.JobStatus{
				Succeeded: 1,
			},
		}

		require.NoError(t, controllerutil.SetControllerReference(wsObj, inFlightJob, scheme))

		credsSecret := &corev1.Secret{
			Name:      archiveobj.CredsSecretName(wsObj),
			Namespace: testNamespace,
		}
		require.NoError(t, controllerutil.SetControllerReference(wsObj, credsSecret, scheme))

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(wsObj, homePVC, &batchv1.Job{}).
			WithObjects(sc, wsObj, homePVC, inFlightJob, credsSecret).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Clock:     clk,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.StorageArchive.ClusterName = testArchiveCluster
				cfg.StorageArchive.Bucket = testArchiveBucket
				cfg.StorageArchive.Region = testArchiveRegion
			}),
			StorageArchive: archiveobj.Config{
				RepoPasswordSecret: testArchiveHMACSecret,
			},
			StorageArchiveClient: &fakeStorageArchiveClient{},
		}

		key := client.ObjectKeyFromObject(wsObj)

		// First reconcile cancels the in-flight/stale archive Job and deletes the temp Secret before creating the runtime Pod.
		res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter, "the Job watch starts the next pass")

		err = kubeClient.Get(ctx, client.ObjectKeyFromObject(inFlightJob), new(batchv1.Job))
		assert.True(t, apierrors.IsNotFound(err), "stale archive Job must be deleted on wake")

		err = kubeClient.Get(ctx, client.ObjectKeyFromObject(credsSecret), new(corev1.Secret))
		assert.True(t, apierrors.IsNotFound(err), "archive creds Secret must be deleted when cancelling archive Job")

		err = kubeClient.Get(ctx, key, new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "runtime Pod must wait until archive Job is gone")

		// Second reconcile now proceeds to create the runtime Pod cleanly.
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		pod := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, key, pod))
		assert.Equal(t, wsObj.Name, pod.Name)
	})

	t.Run("refreshes restore credentials", func(t *testing.T) {
		t.Parallel()

		newRestoreFixture := func(t *testing.T, now time.Time) (
			*testingclock.FakeClock,
			*workspacesv1alpha1.Workspace,
			*fakeStorageArchiveClient,
			client.Client,
			*WorkspaceReconciler,
		) {
			t.Helper()

			scheme := newArchiveTestScheme(t)
			clk := testingclock.NewFakeClock(now)

			mode := storagev1.VolumeBindingWaitForFirstConsumer
			sc := &storagev1.StorageClass{
				Name:              testArchiveStorageClass,
				Provisioner:       testArchiveProvisioner,
				VolumeBindingMode: &mode,
			}

			wsObj := &workspacesv1alpha1.Workspace{
				Name:      "restore-sts-ws",
				Namespace: testNamespace,
				UID:       types.UID("restore-sts-uid"),
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image:        testRuntimeImage,
					DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						StorageClassName: sc.Name,
						Size:             resource.MustParse("20Gi"),
						Archive: &workspacesv1alpha1.StorageArchiveSpec{
							Enabled: true,
						},
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: "workspace-restore-sts-ws-home",
					StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
						State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
						SnapshotID: "snap-restore-1",
					},
				},
			}

			homePVC := &corev1.PersistentVolumeClaim{
				Name:      "workspace-restore-sts-ws-home",
				Namespace: testNamespace,
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       testArchiveKind,
						Name:       wsObj.Name,
						UID:        wsObj.UID,
						Controller: new(true),
					},
				},
				Spec: corev1.PersistentVolumeClaimSpec{
					StorageClassName: &sc.Name,
					Resources: corev1.VolumeResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceStorage: resource.MustParse("20Gi"),
						},
					},
				},
				Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
			}

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(wsObj, homePVC, &batchv1.Job{}).
				WithObjects(sc, wsObj, homePVC).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				Build()

			archiveClient := &fakeStorageArchiveClient{
				mintFunc: func(_ string, call int) (*archiveobj.Credentials, error) {
					return &archiveobj.Credentials{
						AccessKeyID:     fmt.Sprintf("ASIATEST%d", call),
						SecretAccessKey: fmt.Sprintf("secret-%d", call),
						SessionToken:    fmt.Sprintf("token-%d", call),
						Expiration:      clk.Now().UTC().Add(time.Hour),
					}, nil
				},
			}

			reconciler := &WorkspaceReconciler{
				Client:    kubeClient,
				APIReader: kubeClient,
				Scheme:    scheme,
				Clock:     clk,
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.StorageArchive.ClusterName = testArchiveCluster
					cfg.StorageArchive.Bucket = testArchiveBucket
					cfg.StorageArchive.Region = testArchiveRegion
				}),
				StorageArchive: archiveobj.Config{
					RepoPasswordSecret: testArchiveHMACSecret,
				},
				StorageArchiveClient: archiveClient,
			}

			return clk, wsObj, archiveClient, kubeClient, reconciler
		}

		t.Run("RefreshesWhenExpiringWithinMarginAndOnCrashLoopBackOff", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			start := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
			clk, wsObj, archiveClient, kubeClient, reconciler := newRestoreFixture(t, start)
			key := client.ObjectKeyFromObject(wsObj)

			// Initial reconcile creates the runtime Pod with restore-home and mints STS token #1 (expires 13:00).
			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.Len(t, archiveClient.mintedPrefixes, 1)

			secret := new(corev1.Secret)
			secretKey := client.ObjectKey{Namespace: testNamespace, Name: archiveobj.CredsSecretName(wsObj)}
			require.NoError(t, kubeClient.Get(ctx, secretKey, secret))
			assert.Equal(t, "token-1", string(secret.Data[archiveobj.SecretKeySessionToken]))
			assert.Equal(t, start.Add(time.Hour).Format(time.RFC3339), secret.Annotations[archiveobj.CredsExpiresAtAnnotation])

			// 10 minutes later (50m left > 10m margin): must NOT re-mint, and should requeue at refresh margin (40m).
			clk.Step(10 * time.Minute)

			res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Len(t, archiveClient.mintedPrefixes, 1, "fresh STS token should not be re-minted")
			assert.Equal(t, 40*time.Minute, res.RequeueAfter)

			// Advance to 52 minutes (8m left <= 10m margin) while restore-home is still waiting.
			clk.Step(42 * time.Minute)

			pod := new(corev1.Pod)
			require.NoError(t, kubeClient.Get(ctx, key, pod))
			pod.Status.Phase = corev1.PodPending
			pod.Status.InitContainerStatuses = []corev1.ContainerStatus{
				{
					Name: archiveobj.RestoreInitName,
					State: corev1.ContainerState{
						Waiting: &corev1.ContainerStateWaiting{Reason: "PodInitializing"},
					},
				},
			}
			require.NoError(t, kubeClient.Status().Update(ctx, pod))

			res, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.Len(t, archiveClient.mintedPrefixes, 2, "expiring STS token must be refreshed")
			assert.Equal(t, 50*time.Minute, res.RequeueAfter)

			require.NoError(t, kubeClient.Get(ctx, secretKey, secret))
			assert.Equal(t, "token-2", string(secret.Data[archiveobj.SecretKeySessionToken]))
			assert.Equal(t, clk.Now().UTC().Add(time.Hour).Format(time.RFC3339), secret.Annotations[archiveobj.CredsExpiresAtAnnotation])

			// Advance past token #2 expiry and put restore-home into CrashLoopBackOff (exit code 1).
			clk.Step(65 * time.Minute)

			require.NoError(t, kubeClient.Get(ctx, key, pod))
			pod.Status.InitContainerStatuses = []corev1.ContainerStatus{
				{
					Name: archiveobj.RestoreInitName,
					State: corev1.ContainerState{
						Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"},
					},
					LastTerminationState: corev1.ContainerState{
						Terminated: &corev1.ContainerStateTerminated{ExitCode: 1},
					},
				},
			}
			require.NoError(t, kubeClient.Status().Update(ctx, pod))

			res, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.Len(t, archiveClient.mintedPrefixes, 3, "expired STS token must be refreshed during CrashLoopBackOff")
			assert.Equal(t, 50*time.Minute, res.RequeueAfter)

			require.NoError(t, kubeClient.Get(ctx, secretKey, secret))
			assert.Equal(t, "token-3", string(secret.Data[archiveobj.SecretKeySessionToken]))
		})

		t.Run("RecreatesMissingCredsSecretWhileRestoring", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			start := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
			_, wsObj, archiveClient, kubeClient, reconciler := newRestoreFixture(t, start)
			key := client.ObjectKeyFromObject(wsObj)

			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.Len(t, archiveClient.mintedPrefixes, 1)

			secretKey := client.ObjectKey{Namespace: testNamespace, Name: archiveobj.CredsSecretName(wsObj)}
			secret := new(corev1.Secret)
			require.NoError(t, kubeClient.Get(ctx, secretKey, secret))
			require.NoError(t, kubeClient.Delete(ctx, secret))

			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.Len(t, archiveClient.mintedPrefixes, 2)

			recreated := new(corev1.Secret)
			require.NoError(t, kubeClient.Get(ctx, secretKey, recreated))
			assert.Equal(t, "token-2", string(recreated.Data[archiveobj.SecretKeySessionToken]))
		})

		// ROOT CAUSE:
		//
		// ensureCredsSecret read the creds Secret by its deterministic name and
		// updated it with freshly minted STS credentials and the repository
		// password without checking who controlled it. A Secret of that name
		// owned by another controller received the credentials, so its
		// consumers could read them.
		//
		// The fix checks the controller owner before the update and fails the
		// pass, leaving the foreign Secret unchanged.
		t.Run("does not write credentials into a foreign Secret", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			start := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
			_, wsObj, _, kubeClient, reconciler := newRestoreFixture(t, start)
			key := client.ObjectKeyFromObject(wsObj)

			foreign := &corev1.Secret{
				Name:      archiveobj.CredsSecretName(wsObj),
				Namespace: testNamespace,
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: testForeignOwnerAPIVersion,
						Kind:       "Deployment",
						Name:       testForeignOwnerName,
						UID:        types.UID("other-app-uid"),
						Controller: new(true),
					},
				},
				Data: map[string][]byte{
					"config": []byte("foreign"),
				},
			}
			require.NoError(t, kubeClient.Create(ctx, foreign))

			_, _ = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})

			got := new(corev1.Secret)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(foreign), got))
			assert.Equal(t, map[string][]byte{"config": []byte("foreign")}, got.Data, "a foreign Secret must not receive archive credentials")
		})

		t.Run("SkipsRefreshAfterRestoreInitSucceeded", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			start := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
			clk, wsObj, archiveClient, kubeClient, reconciler := newRestoreFixture(t, start)
			key := client.ObjectKeyFromObject(wsObj)

			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.Len(t, archiveClient.mintedPrefixes, 1)

			clk.Step(2 * time.Hour)

			pod := new(corev1.Pod)
			require.NoError(t, kubeClient.Get(ctx, key, pod))
			pod.Status.InitContainerStatuses = []corev1.ContainerStatus{
				{
					Name: archiveobj.RestoreInitName,
					State: corev1.ContainerState{
						Terminated: &corev1.ContainerStateTerminated{ExitCode: 0},
					},
				},
			}
			require.NoError(t, kubeClient.Status().Update(ctx, pod))

			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Len(t, archiveClient.mintedPrefixes, 1, "completed restore-home must not trigger STS refresh")
		})

		t.Run("SkipsRefreshForStaticCredentials", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			start := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
			clk, wsObj, archiveClient, kubeClient, reconciler := newRestoreFixture(t, start)
			archiveClient.mintFunc = func(_ string, _ int) (*archiveobj.Credentials, error) {
				return &archiveobj.Credentials{
					AccessKeyID:     "AKIASTATIC",
					SecretAccessKey: "static-secret",
				}, nil
			}

			key := client.ObjectKeyFromObject(wsObj)

			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.Len(t, archiveClient.mintedPrefixes, 1)

			secret := new(corev1.Secret)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.CredsSecretName(wsObj)}, secret))
			assert.Empty(t, secret.Annotations[archiveobj.CredsExpiresAtAnnotation])

			clk.Step(2 * time.Hour)

			res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Len(t, archiveClient.mintedPrefixes, 1, "static credentials must never be refreshed")
			assert.Zero(t, res.RequeueAfter)
		})

		t.Run("HotReloadedManagerConfigUpdatesMintSessionDuration", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			start := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
			clk, wsObj, archiveClient, kubeClient, reconciler := newRestoreFixture(t, start)

			initialYAML := "storageArchive:\n  clusterName: example-cluster\n  bucket: workspace-archives-bucket\n  region: us-east-2\n"
			store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, []byte(initialYAML), "rv-1")
			require.NoError(t, err)

			reconciler.Config = store
			key := client.ObjectKeyFromObject(wsObj)

			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.Equal(t, []time.Duration{time.Hour}, archiveClient.mintedDurations)

			// Hot-reload sessionDuration to 2h and advance past refresh margin.
			_, err = store.ReloadFromYAML([]byte(initialYAML+"  sessionDuration: 2h\n"), "rv-2")
			require.NoError(t, err)

			clk.Step(55 * time.Minute)

			pod := new(corev1.Pod)
			require.NoError(t, kubeClient.Get(ctx, key, pod))
			pod.Status.Phase = corev1.PodPending
			require.NoError(t, kubeClient.Status().Update(ctx, pod))

			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Equal(t, []time.Duration{time.Hour, 2 * time.Hour}, archiveClient.mintedDurations)
		})
	})

	t.Run("runs the restore Job of a standalone runc Workspace", func(t *testing.T) {
		t.Parallel()

		newArchivedWorkspaceFixture := func(
			t *testing.T,
			name string,
			runtimeClass string,
			volumeMode corev1.PersistentVolumeMode,
			configYAML string,
		) (*testingclock.FakeClock, *workspacesv1alpha1.Workspace, *fakeStorageArchiveClient, client.Client, *WorkspaceReconciler) {
			t.Helper()

			scheme := newArchiveTestScheme(t)
			now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
			clk := testingclock.NewFakeClock(now)
			archivedAt := metav1.NewTime(now.Add(-2 * time.Hour))

			var rcPtr *string
			if runtimeClass != "" {
				rcPtr = new(runtimeClass)
			}

			wsObj := &workspacesv1alpha1.Workspace{
				Name:       name,
				Namespace:  testNamespace,
				UID:        types.UID("uid-" + name),
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					RuntimeClassName: rcPtr,
					NodeSelector:     map[string]string{"topology.kubernetes.io/zone": "us-east-2a"},
					Tolerations: []corev1.Toleration{
						{Key: "workload", Operator: corev1.TolerationOpEqual, Value: "devices", Effect: corev1.TaintEffectNoSchedule},
					},
					DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size:       resource.MustParse("10Gi"),
						VolumeMode: &volumeMode,
						Archive:    &workspacesv1alpha1.StorageArchiveSpec{Enabled: true},
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: name + "-home",
					StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
						State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
						SnapshotID: "snap-abc123",
						ArchivedAt: &archivedAt,
					},
				},
			}

			pvc := &corev1.PersistentVolumeClaim{
				UID:       testArchiveHomeUID,
				Name:      name + "-home",
				Namespace: testNamespace,
				Spec: corev1.PersistentVolumeClaimSpec{
					AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
					VolumeMode:  &volumeMode,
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
			require.NoError(t, controllerutil.SetControllerReference(wsObj, pvc, scheme))

			archiveClient := &fakeStorageArchiveClient{
				mintFunc: func(_ string, attempt int) (*archiveobj.Credentials, error) {
					return &archiveobj.Credentials{
						AccessKeyID:     fmt.Sprintf("ASIA%d", attempt),
						SecretAccessKey: fmt.Sprintf("secret-%d", attempt),
						SessionToken:    fmt.Sprintf("token-%d", attempt),
						Expiration:      clk.Now().Add(time.Hour),
					}, nil
				},
			}

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(&workspacesv1alpha1.Workspace{}, &batchv1.Job{}, &corev1.Pod{}, &corev1.PersistentVolumeClaim{}).
				WithObjects(wsObj, pvc).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				Build()

			store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, []byte(configYAML), "rv-1")
			require.NoError(t, err)

			reconciler := &WorkspaceReconciler{
				Client:               kubeClient,
				APIReader:            kubeClient,
				Scheme:               scheme,
				Clock:                clk,
				Config:               store,
				StorageArchive:       archiveobj.Config{RepoPasswordSecret: "test-repo-pass"},
				StorageArchiveClient: archiveClient,
			}

			return clk, wsObj, archiveClient, kubeClient, reconciler
		}

		const standaloneJobRolloutYAML = `
apiVersion: config.rc.ayaka.io/v1alpha1
storageArchive:
  clusterName: example-cluster
  bucket: example-bucket
  region: us-east-2
  restoreMode: pod
rollouts:
  archiveRestoreMode:
    rules:
      - name: standalone-restore
        matchRuntimeClasses: ["gvisor", "kata-block-job"]
        value: job
`

		t.Run("FilesystemHomePVCFullLifecycle", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			clk, wsObj, archiveClient, kubeClient, reconciler := newArchivedWorkspaceFixture(
				t,
				"ws-job-fs",
				"gvisor",
				corev1.PersistentVolumeFilesystem,
				standaloneJobRolloutYAML,
			)
			key := client.ObjectKeyFromObject(wsObj)

			// 1. Wake from Archived -> creates standalone runc Job, no runtime Pod yet.
			res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Zero(t, res.RequeueAfter, "the Job watch starts the next pass")

			job := new(batchv1.Job)
			jobKey := client.ObjectKey{Namespace: testNamespace, Name: archiveobj.RestoreJobName(wsObj)}
			require.NoError(t, kubeClient.Get(ctx, jobKey, job))
			assert.Nil(t, job.Spec.Template.Spec.RuntimeClassName, "restore Job must run on native host runc")
			assert.Equal(t, map[string]string{"topology.kubernetes.io/zone": "us-east-2a"}, job.Spec.Template.Spec.NodeSelector)
			require.Len(t, job.Spec.Template.Spec.Tolerations, 1)
			assert.Equal(t, "workload", job.Spec.Template.Spec.Tolerations[0].Key)
			require.NotNil(t, job.Spec.Template.Spec.SecurityContext)
			require.NotNil(t, job.Spec.Template.Spec.SecurityContext.RunAsUser)
			assert.Equal(t, podspec.AgentUserID, *job.Spec.Template.Spec.SecurityContext.RunAsUser)
			assert.Empty(t, job.Spec.Template.Spec.InitContainers)
			require.Len(t, job.Spec.Template.Spec.Containers, 1)
			assert.Equal(t, archiveobj.RestoreInitName, job.Spec.Template.Spec.Containers[0].Name)

			pod := new(corev1.Pod)
			err = kubeClient.Get(ctx, key, pod)
			assert.True(t, apierrors.IsNotFound(err), "runtime Pod must not be created while restore Job is running")

			secret := new(corev1.Secret)
			secretKey := client.ObjectKey{Namespace: testNamespace, Name: archiveobj.CredsSecretName(wsObj)}
			require.NoError(t, kubeClient.Get(ctx, secretKey, secret))
			assert.Len(t, archiveClient.mintedPrefixes, 1)

			// 2. Advance clock past STS refresh margin -> refreshes creds while Job is still running.
			clk.Step(55 * time.Minute)

			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Len(t, archiveClient.mintedPrefixes, 2, "expiring STS creds must be refreshed while restore Job runs")

			// 3. Complete restore Job -> deletes Job + creds Secret, transitions to Active, creates runtime Pod WITHOUT restore-home.
			require.NoError(t, kubeClient.Get(ctx, jobKey, job))
			job.Status.Succeeded = 1
			job.Status.Conditions = []batchv1.JobCondition{
				{Type: batchv1.JobComplete, Status: corev1.ConditionTrue},
			}
			require.NoError(t, kubeClient.Status().Update(ctx, job))

			// One pass records State=Active; the pass its status write starts
			// deletes the restore Job.
			for range 2 {
				_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)
			}

			err = kubeClient.Get(ctx, jobKey, new(batchv1.Job))
			assert.True(t, apierrors.IsNotFound(err), "completed restore Job must be deleted")

			err = kubeClient.Get(ctx, secretKey, new(corev1.Secret))
			assert.True(t, apierrors.IsNotFound(err), "creds Secret must be deleted after restore Job completes")

			// Next reconcile confirms the restore Job is absent and creates the runtime Pod.
			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			require.NoError(t, kubeClient.Get(ctx, key, pod))
			require.NotNil(t, pod.Spec.RuntimeClassName)
			assert.Equal(t, "gvisor", *pod.Spec.RuntimeClassName)
			assert.False(t, archiveobj.PodHasRestoreInitContainer(pod), "runtime Pod must NOT have restore-home initContainer after restore Job completed")

			updatedWS := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kubeClient.Get(ctx, key, updatedWS))
			require.NotNil(t, updatedWS.Status.StorageArchive)
			assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateActive, updatedWS.Status.StorageArchive.State)
			assert.Equal(t, "snap-abc123", updatedWS.Status.StorageArchive.SnapshotID)
		})

		t.Run("BlockHomePVCFullLifecycle", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			_, wsObj, _, kubeClient, reconciler := newArchivedWorkspaceFixture(
				t,
				"ws-job-block",
				"kata-block-job",
				corev1.PersistentVolumeBlock,
				standaloneJobRolloutYAML,
			)
			key := client.ObjectKeyFromObject(wsObj)

			// 1. Wake creates standalone runc Job with RW mount-home sidecar.
			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			job := new(batchv1.Job)
			jobKey := client.ObjectKey{Namespace: testNamespace, Name: archiveobj.RestoreJobName(wsObj)}
			require.NoError(t, kubeClient.Get(ctx, jobKey, job))
			assert.Nil(t, job.Spec.Template.Spec.RuntimeClassName)
			require.Len(t, job.Spec.Template.Spec.InitContainers, 1)
			assert.Equal(t, "mount-home", job.Spec.Template.Spec.InitContainers[0].Name)
			assert.NotContains(t, job.Spec.Template.Spec.InitContainers[0].Args, "--read-only", "restore Job mount-home sidecar must mount RW")

			require.Len(t, job.Spec.Template.Spec.Containers, 1)
			restoreContainer := job.Spec.Template.Spec.Containers[0]
			assert.Equal(t, archiveobj.RestoreInitName, restoreContainer.Name)
			require.Len(t, restoreContainer.VolumeMounts, 2)
			assert.False(t, restoreContainer.VolumeMounts[0].ReadOnly)
			assert.Equal(t, archiveobj.KopiaTmpMountPath, restoreContainer.VolumeMounts[1].MountPath)

			// 2. Complete Job -> runtime Pod created without restore-home.
			job.Status.Succeeded = 1
			job.Status.Conditions = []batchv1.JobCondition{
				{Type: batchv1.JobComplete, Status: corev1.ConditionTrue},
			}
			require.NoError(t, kubeClient.Status().Update(ctx, job))

			// One pass records State=Active; the pass its status write starts
			// deletes the restore Job.
			for range 2 {
				_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)
			}

			// Next reconcile confirms the restore Job is absent and creates the runtime Pod.
			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			pod := new(corev1.Pod)
			require.NoError(t, kubeClient.Get(ctx, key, pod))
			assert.False(t, archiveobj.PodHasRestoreInitContainer(pod))
		})

		t.Run("SuspendMidRestoreCancelsJobDeletesPartialPVCAndReturnsToArchived", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			_, wsObj, _, kubeClient, reconciler := newArchivedWorkspaceFixture(
				t,
				"ws-job-suspend",
				"gvisor",
				corev1.PersistentVolumeFilesystem,
				standaloneJobRolloutYAML,
			)
			key := client.ObjectKeyFromObject(wsObj)

			// Start restore Job.
			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			jobKey := client.ObjectKey{Namespace: testNamespace, Name: archiveobj.RestoreJobName(wsObj)}
			require.NoError(t, kubeClient.Get(ctx, jobKey, new(batchv1.Job)))

			// Suspend mid-restore.
			require.NoError(t, kubeClient.Get(ctx, key, wsObj))
			wsObj.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
			require.NoError(t, kubeClient.Update(ctx, wsObj))

			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, jobKey, new(batchv1.Job))), "restore Job must be deleted on suspend")
			assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.CredsSecretName(wsObj)}, new(corev1.Secret))), "creds Secret must be deleted on suspend")
			assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: wsObj.Name + "-home"}, new(corev1.PersistentVolumeClaim))), "partial PVC must be deleted on suspend")

			require.NoError(t, kubeClient.Get(ctx, key, wsObj))
			require.NotNil(t, wsObj.Status.StorageArchive)
			assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateArchived, wsObj.Status.StorageArchive.State)
			assert.Equal(t, "snap-abc123", wsObj.Status.StorageArchive.SnapshotID)
		})

		t.Run("RestoreJobFailureReportsDegradedAndRecreatesOnRetry", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			clk, wsObj, _, kubeClient, reconciler := newArchivedWorkspaceFixture(
				t,
				"ws-job-fail",
				"gvisor",
				corev1.PersistentVolumeFilesystem,
				standaloneJobRolloutYAML,
			)
			key := client.ObjectKeyFromObject(wsObj)

			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			job := new(batchv1.Job)
			jobKey := client.ObjectKey{Namespace: testNamespace, Name: archiveobj.RestoreJobName(wsObj)}
			require.NoError(t, kubeClient.Get(ctx, jobKey, job))
			job.Status.Conditions = []batchv1.JobCondition{
				{Type: batchv1.JobFailed, Status: corev1.ConditionTrue},
			}
			require.NoError(t, kubeClient.Status().Update(ctx, job))

			// One pass records LastError; the pass its status write starts
			// deletes the failed Job and backs off.
			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.NoError(t, kubeClient.Get(ctx, jobKey, new(batchv1.Job)), "keep the failed restore Job until LastError is persisted")
			res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Equal(t, 30*time.Second, res.RequeueAfter)
			assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, jobKey, new(batchv1.Job))), "failed restore Job must be deleted for retry")

			require.NoError(t, kubeClient.Get(ctx, key, wsObj))
			require.NotNil(t, wsObj.Status.StorageArchive)
			assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring, wsObj.Status.StorageArchive.State)
			assert.Contains(t, wsObj.Status.StorageArchive.LastError, "archive restore Job failed")

			// An immediate watch-triggered reconcile during backoff must wait rather than recreating the Job.
			res, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Equal(t, 30*time.Second, res.RequeueAfter)
			assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, jobKey, new(batchv1.Job))), "restore Job must not be recreated before backoff expires")

			// Advancing past backoff recreates the restore Job.
			clk.Step(30 * time.Second)

			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.NoError(t, kubeClient.Get(ctx, jobKey, job))

			// A second consecutive failure doubles the backoff to 1m.
			job.Status.Conditions = []batchv1.JobCondition{
				{Type: batchv1.JobFailed, Status: corev1.ConditionTrue},
			}
			require.NoError(t, kubeClient.Status().Update(ctx, job))

			for range 2 {
				res, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)
			}

			assert.Equal(t, time.Minute, res.RequeueAfter)
		})

		t.Run("DefaultPodModeRemainsUnchanged", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			_, wsObj, _, kubeClient, reconciler := newArchivedWorkspaceFixture(
				t,
				"ws-pod-mode",
				"kata-clh",
				corev1.PersistentVolumeFilesystem,
				standaloneJobRolloutYAML,
			)
			key := client.ObjectKeyFromObject(wsObj)

			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.RestoreJobName(wsObj)}, new(batchv1.Job))), "pod mode must not create restore Job")

			pod := new(corev1.Pod)
			require.NoError(t, kubeClient.Get(ctx, key, pod))
			assert.True(t, archiveobj.PodHasRestoreInitContainer(pod), "pod mode must inject restore-home initContainer")
		})
	})

	// ROOT CAUSE:
	//
	// completeArchiveRestoreJob deleted the restore Job before persisting
	// Status.StorageArchive.State=Active and discarded the `removed` return value
	// from deleteArchiveRestoreJob. If a subsequent step failed, the next reconcile
	// saw State=Restoring with no restore Job and restarted restore from scratch;
	// if the restore Job was still terminating, the reconciler fell through and
	// created the runtime Pod concurrently with the terminating restore Job.
	//
	// Persist State=Active to Workspace.Status before deleting the restore Job, and
	// wait for deleteArchiveRestoreJob to confirm removed==true before creating the
	// runtime Pod.
	t.Run("completes the restore Job", func(t *testing.T) {
		t.Parallel()

		t.Run("persists active state before deleting restore job and waits for removal before creating runtime pod", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := newArchiveTestScheme(t)
			archivedAt := metav1.NewTime(time.Now().Add(-time.Hour).UTC().Truncate(time.Second))

			ws := &workspacesv1alpha1.Workspace{
				Name:       "restore-order-ws",
				Namespace:  testNamespace,
				UID:        "restore-order-ws-uid",
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
					Image:        testRuntimeImage,
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("10Gi"),
						Archive: &workspacesv1alpha1.StorageArchiveSpec{
							Enabled: true,
						},
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: "workspace-restore-order-ws-home",
					StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
						State:      workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
						SnapshotID: "snap-order-1",
						ArchivedAt: &archivedAt,
					},
				},
			}

			homePVC := &corev1.PersistentVolumeClaim{
				Name:      "workspace-restore-order-ws-home",
				Namespace: testNamespace,
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       testArchiveKind,
						Name:       ws.Name,
						UID:        ws.UID,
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

			restoreJob := &batchv1.Job{
				Name:       archiveobj.RestoreJobName(ws),
				Namespace:  testNamespace,
				Finalizers: []string{"example.com/keep-terminating"},
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       testArchiveKind,
						Name:       ws.Name,
						UID:        ws.UID,
						Controller: new(true),
					},
				},
				Status: batchv1.JobStatus{
					Succeeded: 1,
					Conditions: []batchv1.JobCondition{
						{
							Type:   batchv1.JobComplete,
							Status: corev1.ConditionTrue,
						},
					},
				},
			}

			var stateAtJobDelete workspacesv1alpha1.WorkspaceStorageArchiveState

			baseClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(ws, homePVC, restoreJob).
				WithObjects(ws, homePVC, restoreJob).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				Build()

			wrappedClient := interceptor.NewClient(baseClient, interceptor.Funcs{
				Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					if job, ok := obj.(*batchv1.Job); ok && job.Name == archiveobj.RestoreJobName(ws) {
						latest := new(workspacesv1alpha1.Workspace)
						err := c.Get(ctx, client.ObjectKeyFromObject(ws), latest)
						if err == nil && latest.Status.StorageArchive != nil {
							stateAtJobDelete = latest.Status.StorageArchive.State
						}
					}

					return c.Delete(ctx, obj, opts...)
				},
			})

			reconciler := &WorkspaceReconciler{
				Client:    wrappedClient,
				APIReader: wrappedClient,
				Scheme:    scheme,
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.StorageArchive.ClusterName = testArchiveCluster
					cfg.StorageArchive.Bucket = auditTestArchiveBucket
					cfg.StorageArchive.Region = testArchiveRegion
					cfg.StorageArchive.RestoreMode = auditTestRestoreModeJob
				}),
				StorageArchive: archiveobj.Config{
					RepoPasswordSecret: testArchiveHMACSecret,
				},
				StorageArchiveClient: &fakeStorageArchiveClient{},
			}

			key := client.ObjectKeyFromObject(ws)
			// One pass records State=Active; the pass its status write starts
			// deletes the restore Job.
			res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Zero(t, res.RequeueAfter, "the status write starts the next pass")
			assert.Empty(t, stateAtJobDelete, "the restore Job is not deleted before State=Active is persisted")

			res, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Zero(t, res.RequeueAfter, "the Job watch starts the next pass while the restore Job terminates")
			assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateActive, stateAtJobDelete, "State=Active must be persisted before deleting restore Job")
			assert.True(t, apierrors.IsNotFound(baseClient.Get(ctx, key, new(corev1.Pod))), "runtime Pod must not be created while restore Job still exists")

			// Another reconcile while the restore Job is still terminating (now with State=Active)
			// must still wait for the restore Job to be absent before creating the runtime Pod.
			res, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Zero(t, res.RequeueAfter)
			assert.True(t, apierrors.IsNotFound(baseClient.Get(ctx, key, new(corev1.Pod))), "runtime Pod must still wait until restore Job is confirmed absent")

			// Clear finalizer so the restore Job is fully removed, then reconcile.
			terminatingJob := new(batchv1.Job)
			require.NoError(t, baseClient.Get(ctx, client.ObjectKeyFromObject(restoreJob), terminatingJob))
			terminatingJob.Finalizers = nil
			require.NoError(t, baseClient.Update(ctx, terminatingJob))
			assert.True(t, apierrors.IsNotFound(baseClient.Get(ctx, client.ObjectKeyFromObject(restoreJob), new(batchv1.Job))))

			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.NoError(t, baseClient.Get(ctx, key, new(corev1.Pod)), "runtime Pod must be created once restore Job is absent")
		})
	})

	// ROOT CAUSE:
	//
	// WorkspaceReconciler.Reconcile ran admitWorktreeMounts and Repository
	// gate.Acquire BEFORE deleteArchiveHoldPod, deleteArchivePushJob,
	// reconcileArchiveRestoreJob, and prepareArchiveRestore. Every 2s requeue while
	// waking an archived Workspace acquired and then released (at the top of the
	// next reconcile) Worktree and Repository locks. In addition, when Repository
	// admission failed, the reconciler called releaseRepositoryMounts but forgot
	// to call releaseWorktreeMounts, stranding Worktree holders.
	//
	// Run archive hold-pod cleanup, push-job cancellation, restore-job
	// reconciliation, and restore preparation BEFORE acquiring Worktree/Repository
	// locks, and release Worktree mounts when Repository admission fails.
	t.Run("orders the wake locks", func(t *testing.T) {
		t.Parallel()

		t.Run("does not acquire worktree locks while archive restore job is running", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := newArchiveTestScheme(t)
			archivedAt := metav1.NewTime(time.Now().Add(-time.Hour).UTC().Truncate(time.Second))

			wt := &repositoriesv1alpha1.Worktree{
				Name:      "wake-wt",
				Namespace: testNamespace,
				UID:       "wake-wt-uid",
				Status: repositoriesv1alpha1.WorktreeStatus{
					VolumeClaimName: "wake-wt-pvc",
					WorktreePath:    repositoryRootMountPath,
					Conditions: []metav1.Condition{
						{
							Type:   repositoriesv1alpha1.WorktreeConditionReady,
							Status: metav1.ConditionTrue,
							Reason: auditTestReadyReason,
						},
					},
				},
			}

			ws := &workspacesv1alpha1.Workspace{
				Name:       "wake-lock-ws",
				Namespace:  testNamespace,
				UID:        "wake-lock-ws-uid",
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
					Image:        testRuntimeImage,
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("10Gi"),
						Archive: &workspacesv1alpha1.StorageArchiveSpec{
							Enabled: true,
						},
					},
					Mounts: []workspacesv1alpha1.WorkspaceMount{
						{
							Name: auditTestMountName,
							Path: auditTestMountName,
							WorktreeRef: &workspacesv1alpha1.LocalReference{
								Name: wt.Name,
							},
						},
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: "workspace-wake-lock-ws-home",
					StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
						State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
						SnapshotID: "snap-wake-lock-1",
						ArchivedAt: &archivedAt,
					},
				},
			}

			homePVC := &corev1.PersistentVolumeClaim{
				Name:      "workspace-wake-lock-ws-home",
				Namespace: testNamespace,
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       testArchiveKind,
						Name:       ws.Name,
						UID:        ws.UID,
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

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(ws, homePVC, wt, &batchv1.Job{}).
				WithObjects(ws, homePVC, wt).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				Build()

			reconciler := &WorkspaceReconciler{
				Client:    kubeClient,
				APIReader: kubeClient,
				Scheme:    scheme,
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.StorageArchive.ClusterName = testArchiveCluster
					cfg.StorageArchive.Bucket = auditTestArchiveBucket
					cfg.StorageArchive.Region = testArchiveRegion
					cfg.StorageArchive.RestoreMode = auditTestRestoreModeJob
				}),
				StorageArchive: archiveobj.Config{
					RepoPasswordSecret: testArchiveHMACSecret,
				},
				StorageArchiveClient: &fakeStorageArchiveClient{},
			}

			_, err := reconciler.Reconcile(ctx, reconcile.Request{
				NamespacedName: client.ObjectKeyFromObject(ws),
			})
			require.NoError(t, err)

			// Restore Job must have been created, and the Worktree must NOT have acquired a holder lock.
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.RestoreJobName(ws)}, new(batchv1.Job)))
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(wt), wt))
			state, err := worktreeobj.Decode(wt)
			require.NoError(t, err)
			assert.Empty(t, state.Holders, "Worktree lock must not be acquired while archive restore Job is running")
		})

		t.Run("releases worktree mounts when repository admission fails", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := newArchiveTestScheme(t)

			wt := &repositoriesv1alpha1.Worktree{
				Name:      "repo-fail-wt",
				Namespace: testNamespace,
				UID:       "repo-fail-wt-uid",
				Status: repositoriesv1alpha1.WorktreeStatus{
					VolumeClaimName: "repo-fail-wt-pvc",
					WorktreePath:    repositoryRootMountPath,
					Conditions: []metav1.Condition{
						{
							Type:   repositoriesv1alpha1.WorktreeConditionReady,
							Status: metav1.ConditionTrue,
							Reason: auditTestReadyReason,
						},
					},
				},
			}

			// Repository is Ready, but its deletion fence / exclusive holder is set
			// via a deleting timestamp so gate.Acquire returns not admitted.
			now := metav1.Now()
			repo := &repositoriesv1alpha1.Repository{
				Name:              "busy-repo",
				Namespace:         testNamespace,
				UID:               "busy-repo-uid",
				DeletionTimestamp: &now,
				Finalizers:        []string{"example.com/keep"},
				Status: repositoriesv1alpha1.RepositoryStatus{
					VolumeClaimName: "busy-repo-pvc",
					Conditions: []metav1.Condition{
						{
							Type:   repositoriesv1alpha1.RepositoryConditionStorageReady,
							Status: metav1.ConditionTrue,
							Reason: auditTestReadyReason,
						},
					},
				},
			}

			ws := &workspacesv1alpha1.Workspace{
				Name:       "repo-fail-ws",
				Namespace:  testNamespace,
				UID:        "repo-fail-ws-uid",
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
					Image:        testRuntimeImage,
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("10Gi"),
					},
					Mounts: []workspacesv1alpha1.WorkspaceMount{
						{
							Name: auditTestMountName,
							Path: auditTestMountName,
							WorktreeRef: &workspacesv1alpha1.LocalReference{
								Name: wt.Name,
							},
						},
						{
							Name: "repo",
							Path: "repo",
							RepositoryRef: &workspacesv1alpha1.LocalReference{
								Name: repo.Name,
							},
						},
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: "workspace-repo-fail-ws-home",
				},
			}

			homePVC := &corev1.PersistentVolumeClaim{
				Name:      "workspace-repo-fail-ws-home",
				Namespace: testNamespace,
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       testArchiveKind,
						Name:       ws.Name,
						UID:        ws.UID,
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

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(ws, homePVC, wt, repo).
				WithObjects(ws, homePVC, wt, repo).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				Build()

			reconciler := &WorkspaceReconciler{
				Client:    kubeClient,
				APIReader: kubeClient,
				Scheme:    scheme,
				Config:    newTestManagerConfigStore(t),
			}

			_, err := reconciler.Reconcile(ctx, reconcile.Request{
				NamespacedName: client.ObjectKeyFromObject(ws),
			})
			require.NoError(t, err)

			require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(wt), wt))
			state, err := worktreeobj.Decode(wt)
			require.NoError(t, err)
			assert.Empty(t, state.Holders, "Worktree holders must be released when Repository admission fails")
		})
	})

	t.Run("deletes the hold Pod asynchronously on a block RWO wake", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name               string
			volumeMode         corev1.PersistentVolumeMode
			accessMode         corev1.PersistentVolumeAccessMode
			expectImmediatePod bool
		}{
			{
				name:               "BlockRWOCreatesRuntimePodImmediately",
				volumeMode:         corev1.PersistentVolumeBlock,
				accessMode:         corev1.ReadWriteOnce,
				expectImmediatePod: true,
			},
			{
				name:               "FilesystemRWOWaitsSynchronously",
				volumeMode:         corev1.PersistentVolumeFilesystem,
				accessMode:         corev1.ReadWriteOnce,
				expectImmediatePod: false,
			},
			{
				name:               "BlockRWOPWaitsSynchronously",
				volumeMode:         corev1.PersistentVolumeBlock,
				accessMode:         corev1.ReadWriteOncePod,
				expectImmediatePod: false,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				scheme := newWarmWakeTestScheme(t)
				ws := &workspacesv1alpha1.Workspace{
					Name:       "ws-wake",
					Namespace:  testNamespace,
					UID:        types.UID("uid-ws-wake"),
					Finalizers: []string{workspaceFinalizer},
					Spec: workspacesv1alpha1.WorkspaceSpec{
						DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
						Storage: &workspacesv1alpha1.PersistentStorageSpec{
							Archive: &workspacesv1alpha1.StorageArchiveSpec{Enabled: true},
						},
					},
					Status: workspacesv1alpha1.WorkspaceStatus{
						HomeVolumeClaimName: "ws-wake-home",
						StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
							State: workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
						},
					},
				}

				homePVC := &corev1.PersistentVolumeClaim{
					Name:      "ws-wake-home",
					Namespace: testNamespace,
					Spec: corev1.PersistentVolumeClaimSpec{
						AccessModes: []corev1.PersistentVolumeAccessMode{tc.accessMode},
						VolumeMode:  ptr.To(tc.volumeMode),
						Resources: corev1.VolumeResourceRequirements{
							Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
						},
					},
					Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
				}
				require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

				holdPod := &corev1.Pod{
					Name:       archiveobj.HoldPodName(ws),
					Namespace:  testNamespace,
					Finalizers: []string{"test.example.com/hold"},
				}
				require.NoError(t, controllerutil.SetControllerReference(ws, holdPod, scheme))

				fc := fake.NewClientBuilder().
					WithScheme(scheme).
					WithStatusSubresource(ws, homePVC).
					WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
					WithObjects(ws, homePVC, holdPod).
					Build()

				r := &WorkspaceReconciler{
					Client:    fc,
					APIReader: fc,
					Scheme:    scheme,
					Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
						cfg.Runtime.RunnerImage = testWarmWakeRunnerImage
						cfg.Runtime.RCKubeImage = testWarmWakeRCKubeImage
					}),
				}

				res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
				require.NoError(t, err)

				// In all cases, delete must have been requested on the hold Pod.
				gotHold := new(corev1.Pod)
				require.NoError(t, fc.Get(context.Background(), client.ObjectKeyFromObject(holdPod), gotHold))
				assert.False(t, gotHold.DeletionTimestamp.IsZero(), "archive-hold Pod deletion must be triggered")

				runtimePod := new(corev1.Pod)
				podErr := fc.Get(context.Background(), client.ObjectKeyFromObject(ws), runtimePod)

				if tc.expectImmediatePod {
					require.NoError(t, podErr, "Block RWO wake should create runtime Pod in the same Reconcile")
					assert.Zero(t, res.RequeueAfter)
				} else {
					assert.True(t, apierrors.IsNotFound(podErr), "non-Block or RWOP wake must wait for hold Pod removal")
					assert.Zero(t, res.RequeueAfter, "the hold Pod watch starts the next pass")
				}
			})
		}
	})

	t.Run("skips deleting the credentials Secret on a ready warm wake", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name         string
			archiveState workspacesv1alpha1.WorkspaceStorageArchiveState
			expectDelete bool
		}{
			{
				name:         "WarmSuspendedSkipsDelete",
				archiveState: workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
				expectDelete: false,
			},
			{
				name:         "ActiveSkipsDelete",
				archiveState: workspacesv1alpha1.WorkspaceStorageArchiveStateActive,
				expectDelete: false,
			},
			{
				name:         "RestoringDeletesCredsSecret",
				archiveState: workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
				expectDelete: true,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				scheme := newWarmWakeTestScheme(t)
				ws := &workspacesv1alpha1.Workspace{
					Name:       "ws-ready",
					Namespace:  testNamespace,
					UID:        types.UID("uid-ws-ready"),
					Finalizers: []string{workspaceFinalizer},
					Spec: workspacesv1alpha1.WorkspaceSpec{
						DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
						Storage: &workspacesv1alpha1.PersistentStorageSpec{
							Archive: &workspacesv1alpha1.StorageArchiveSpec{Enabled: true},
						},
					},
					Status: workspacesv1alpha1.WorkspaceStatus{
						HomeVolumeClaimName: "ws-ready-home",
					},
				}

				homePVC := &corev1.PersistentVolumeClaim{
					Name:      "ws-ready-home",
					Namespace: testNamespace,
					Status:    corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
				}
				require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

				credsSecret := &corev1.Secret{
					Name:      archiveobj.CredsSecretName(ws),
					Namespace: testNamespace,
				}
				require.NoError(t, controllerutil.SetControllerReference(ws, credsSecret, scheme))

				secretDeletes := 0
				baseClient := fake.NewClientBuilder().
					WithScheme(scheme).
					WithStatusSubresource(ws, homePVC).
					WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
					WithObjects(ws, homePVC, credsSecret).
					WithInterceptorFuncs(interceptor.Funcs{
						Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
							if _, ok := obj.(*corev1.Secret); ok && obj.GetName() == archiveobj.CredsSecretName(ws) {
								secretDeletes++
							}

							return c.Delete(ctx, obj, opts...)
						},
					}).
					Build()

				r := &WorkspaceReconciler{
					Client:    baseClient,
					APIReader: baseClient,
					Scheme:    scheme,
					Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
						cfg.Runtime.RunnerImage = testWarmWakeRunnerImage
						cfg.Runtime.RCKubeImage = testWarmWakeRCKubeImage
					}),
				}

				// First reconcile creates the runtime Pod.
				_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
				require.NoError(t, err)

				// Mark runtime Pod Ready and reset Workspace archive state to tc.archiveState.
				pod := new(corev1.Pod)
				require.NoError(t, baseClient.Get(context.Background(), client.ObjectKeyFromObject(ws), pod))
				pod.Status.Phase = corev1.PodRunning
				pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
				require.NoError(t, baseClient.Status().Update(context.Background(), pod))

				wsLatest := new(workspacesv1alpha1.Workspace)
				require.NoError(t, baseClient.Get(context.Background(), client.ObjectKeyFromObject(ws), wsLatest))
				wsLatest.Status.StorageArchive = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{State: tc.archiveState}
				require.NoError(t, baseClient.Status().Update(context.Background(), wsLatest))

				secretDeletes = 0
				_, err = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
				require.NoError(t, err)

				if tc.expectDelete {
					assert.Equal(t, 1, secretDeletes, "Restoring transition must delete archive creds Secret")
				} else {
					assert.Zero(t, secretDeletes, "warm wake should not fire blind DELETE on archive creds Secret")
				}
			})
		}
	})
}

func TestReconcileWorkspaceDocker(t *testing.T) {
	t.Parallel()

	scheme := newTestScheme(t)

	newBaseResolved := func(t *testing.T, r *WorkspaceReconciler, ws *workspacesv1alpha1.Workspace) *workspaceobj.ResolvedWorkspace {
		t.Helper()

		cfg := resolveTestWorkspaceConfig(t, r, context.Background(), ws)
		resolved, err := workspaceobj.PlanPlatform(ws, cfg)
		require.NoError(t, err)

		resolved.LXCFSDir = "/var/lib/lxcfs"

		return resolved
	}

	t.Run("rejects Docker on the default runtime without the unsafe Feature Gate", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name: "ws-1", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
			},
		}
		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws).Build()
		r := &WorkspaceReconciler{
			Client:    fakeClient,
			APIReader: fakeClient,
			Scheme:    scheme,
			Config:    newTestManagerConfigStore(t),
		}

		resolved := newBaseResolved(t, r, ws)

		err := resolved.ResolveRuntime(ws, nil, nil, false)
		rej, ok := asRejection(err)
		require.True(t, ok)
		assert.Equal(t, runtimedefinition.ReasonFeatureGateRefused, rej.Reason)
		assert.Equal(t, `spec.docker: Feature Gate docker.allowUnsafeDefaultRuntime does not allow docker mode UnsafePrivileged, the mode RuntimeClass "" provides`, rej.Message)
	})

	t.Run("rejects incompatible spec.runtimeClassName", func(t *testing.T) {
		t.Parallel()

		gvisor := "gvisor"
		ws := &workspacesv1alpha1.Workspace{
			Name: "ws-2", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				RuntimeClassName: &gvisor,
				Docker:           &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
			},
		}
		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws).Build()
		r := &WorkspaceReconciler{
			Client:    fakeClient,
			APIReader: fakeClient,
			Scheme:    scheme,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.Docker.RuntimeClass = "kata-runtime"
			}),
		}

		resolved := newBaseResolved(t, r, ws)
		err := resolved.ResolveRuntime(ws, nil, nil, false)
		rej, ok := asRejection(err)
		require.True(t, ok)
		assert.Equal(t, workspaceobj.ReasonIncompatibleRuntimeCapabilities, rej.Reason)
	})

	t.Run("merges placement, skips LXCFS, and provisions persistent Docker PVC", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name: "ws-3", Namespace: testNamespace, UID: types.UID("uid-3"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
					Enabled: true,
					Volume: &workspacesv1alpha1.PersistentStorageSpec{
						StorageClassName: "gp3",
						Size:             resource.MustParse("30Gi"),
					},
				},
			},
		}
		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws).Build()

		r := &WorkspaceReconciler{
			Client:    fakeClient,
			APIReader: fakeClient,
			Scheme:    scheme,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.Docker.RuntimeClass = "kata-runtime"
			}),
		}

		resolved := newBaseResolved(t, r, ws)
		require.NoError(t, resolved.ResolveRuntime(ws, nil, nil, false))
		err := (&workspace.Workspace{
			Raw:  ws,
			Plan: resolved,
		}).SyncDocker(context.Background(), r.kube().Client())
		rej, ok := asRejection(err)
		require.True(t, ok)
		assert.Equal(t, reasonDockerVolumeProvisioning, rej.Reason)
		assert.Empty(t, resolved.LXCFSDir, "skips LXCFS on Kata/KVM nodes")

		// Bind the PVC and reconcile again.
		pvc := new(corev1.PersistentVolumeClaim)
		require.NoError(t, fakeClient.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: "ws-3-docker"}, pvc))
		assert.True(t, metav1.IsControlledBy(pvc, ws))
		pvc.Status.Phase = corev1.ClaimBound
		require.NoError(t, fakeClient.Status().Update(context.Background(), pvc))

		resolved = newBaseResolved(t, r, ws)
		require.NoError(t, resolved.ResolveRuntime(ws, nil, nil, false))
		require.NoError(t, (&workspace.Workspace{
			Raw:  ws,
			Plan: resolved,
		}).SyncDocker(context.Background(), r.kube().Client()))
		require.NotNil(t, resolved.Docker)
		assert.Equal(t, "ws-3-docker", resolved.Docker.DataClaimName)
		assert.Equal(t, "ws-3-docker", resolved.DockerClaimName)
		assert.Empty(t, resolved.LXCFSDir)
	})

	t.Run("ArchivePlacementKeepsWorkspacePlacementWithoutRuntimeClass", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "ws-4",
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				NodeSelector: map[string]string{
					"example.com/pool": "standard",
					"example.com/zone": "zone-a",
				},
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
			},
		}

		mgrCfg := newTestWorkspaceManagerConfig(t, ws, func(cfg *managerconfig.ManagerConfig) {
			cfg.Docker.RuntimeClass = "kata-clh-runtime-rs"
		})
		placement := mgrCfg.ArchivePlacement(ws, nil)
		assert.Nil(t, placement.RuntimeClassName)
		assert.Equal(t, ws.Spec.NodeSelector, placement.NodeSelector)
		assert.Empty(t, placement.Tolerations)

		hold := archiveobj.BuildHoldPod(ws, "ws-4-home", false, archiveobj.Config{}, placement)
		assert.Equal(t, "standard", hold.Spec.NodeSelector["example.com/pool"])
		assert.Nil(t, hold.Spec.RuntimeClassName, "Hold Pod stays on default container runtime")
	})
}

func TestDockerVolumeClaim(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// adoptedWarmDockerClaimName and deleteEphemeralDockerPVC derived the adopted
	// warm Docker PVC name from workspace.Status.RuntimePodName + "-docker". When
	// a Workspace suspended, setWorkspaceStatus cleared Status.RuntimePodName, so
	// deleteEphemeralDockerPVC missed the adopted PVC (leaking it permanently) and
	// a warm wake could not rediscover or reuse it.
	//
	// Label ephemeral/warm Docker PVCs with workspaceManagedByLabel and a
	// dedicated ephemeral-docker role label on creation and WarmPool claim, and
	// discover/delete them via label selector rather than Status.RuntimePodName.
	t.Run("tracks the ephemeral docker PVC", func(t *testing.T) {
		t.Parallel()

		const (
			roleLabel = "workspaces.rc.ayaka.io/volume-role"
			roleValue = "ephemeral-docker"
		)

		t.Run("deletes adopted warm docker PVC after suspend clears RuntimePodName", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := newArchiveTestScheme(t)

			ws := &workspacesv1alpha1.Workspace{
				Name:      "docker-leak-ws",
				Namespace: testNamespace,
				UID:       "docker-leak-ws-uid",
				Status: workspacesv1alpha1.WorkspaceStatus{
					// Cleared by suspend.
					PodName: "",
				},
			}

			warmDockerPVC := &corev1.PersistentVolumeClaim{
				Name:      "warmpool-xyz-docker",
				Namespace: testNamespace,
				Labels: map[string]string{
					archiveobj.WorkspaceManagedByLabel: ws.Name,
					roleLabel:                          roleValue,
				},
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       testArchiveKind,
						Name:       ws.Name,
						UID:        ws.UID,
						Controller: new(true),
					},
				},
			}

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(ws, warmDockerPVC).
				Build()

			reconciler := &WorkspaceReconciler{
				Client:    kubeClient,
				APIReader: kubeClient,
				Scheme:    scheme,
			}

			require.NoError(t, dockerpvcs.DeleteEphemeralOf(ctx, reconciler.kube().Client(), ws))

			err := kubeClient.Get(ctx, client.ObjectKeyFromObject(warmDockerPVC), new(corev1.PersistentVolumeClaim))
			assert.True(t, apierrors.IsNotFound(err), "adopted warm docker PVC must be deleted even after RuntimePodName is cleared")
		})

		t.Run("reuses adopted warm docker PVC on warm wake when RuntimePodName is empty", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := newArchiveTestScheme(t)

			ws := &workspacesv1alpha1.Workspace{
				Name:      "docker-wake-ws",
				Namespace: testNamespace,
				UID:       "docker-wake-ws-uid",
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
						Enabled: true,
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					PodName: "",
				},
			}

			warmDockerPVC := &corev1.PersistentVolumeClaim{
				Name:      "warmpool-abc-docker",
				Namespace: testNamespace,
				Labels: map[string]string{
					archiveobj.WorkspaceManagedByLabel: ws.Name,
					roleLabel:                          roleValue,
				},
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       testArchiveKind,
						Name:       ws.Name,
						UID:        ws.UID,
						Controller: new(true),
					},
				},
				Status: corev1.PersistentVolumeClaimStatus{
					Phase: corev1.ClaimBound,
				},
			}

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(ws, warmDockerPVC).
				Build()

			reconciler := &WorkspaceReconciler{
				Client:    kubeClient,
				APIReader: kubeClient,
				Scheme:    scheme,
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.Docker.RuntimeClass = testResizeNonKataRuntimeClass
					cfg.Docker.StorageClass = auditTestStorageClass
				}),
			}

			linuxRuntime, err := podspec.Resolve(podspec.Target{OS: corev1.Linux})
			require.NoError(t, err)

			resolved := &workspaceobj.ResolvedWorkspace{
				Runtime:       linuxRuntime,
				RuntimeDef:    new(workspaceobj.PlannedRuntimeDefinition),
				ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, ctx, ws),
			}
			require.NoError(t, (&workspace.Workspace{
				Raw:  ws,
				Plan: resolved,
			}).SyncDocker(ctx, reconciler.kube().Client()))
			require.NotNil(t, resolved.Docker)
			assert.Equal(t, warmDockerPVC.Name, resolved.Docker.DataClaimName, "warm wake must reuse adopted warm docker PVC by label")
		})

		t.Run("labels warm pool docker PVC with ephemeral-docker role on creation", func(t *testing.T) {
			t.Parallel()

			pool := &workspacesv1alpha1.WorkspaceWarmPool{
				Name:      "pool-a",
				Namespace: testNamespace,
			}
			_, pvc := workspaceobj.BuildWarmPoolDockerResources(
				pool,
				"pool-a-001",
				workspaceobj.DockerConfig{
					RuntimeClass: testResizeNonKataRuntimeClass,
					StorageClass: auditTestStorageClass,
				},
				true,
				&workspaceobj.PlannedRuntimeDefinition{},
			)
			require.NotNil(t, pvc)
			assert.Equal(t, roleValue, pvc.Labels[roleLabel])
		})
	})

	// ROOT CAUSE:
	//
	// reconcileWorkspaceDocker set podCfg.BlockVolume from the desired
	// useBlockVolume flag even when reusing an existing ephemeral or adopted warm
	// Docker PVC whose immutable Spec.VolumeMode differed (for example after a
	// cluster config change from Filesystem to Block or vice versa). Mounting a
	// Filesystem PVC as a raw block device (or vice versa) fails Pod startup.
	//
	// Return the actual blockVolume boolean from reconciled/adopted Docker PVCs
	// based on claim.Spec.VolumeMode and assign it to podCfg.BlockVolume.
	t.Run("follows the docker volume mode", func(t *testing.T) {
		t.Parallel()

		t.Run("uses actual VolumeMode of reused ephemeral docker PVC instead of desired config", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := newArchiveTestScheme(t)
			fsMode := corev1.PersistentVolumeFilesystem

			ws := &workspacesv1alpha1.Workspace{
				Name:      "docker-mode-ephemeral-ws",
				Namespace: testNamespace,
				UID:       "docker-mode-ephemeral-ws-uid",
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
						Enabled: true,
					},
				},
			}

			ephemeralPVC := &corev1.PersistentVolumeClaim{
				Name:      workspaceobj.WorkspaceDockerEphemeralClaimName(ws.Name),
				Namespace: testNamespace,
				Labels: map[string]string{
					archiveobj.WorkspaceManagedByLabel:    ws.Name,
					workspaceobj.WorkspaceVolumeRoleLabel: workspaceobj.WorkspaceVolumeRoleEphemeralDocker,
				},
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       testArchiveKind,
						Name:       ws.Name,
						UID:        ws.UID,
						Controller: new(true),
					},
				},
				Spec: corev1.PersistentVolumeClaimSpec{
					VolumeMode: &fsMode,
				},
				Status: corev1.PersistentVolumeClaimStatus{
					Phase: corev1.ClaimBound,
				},
			}

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(ws, ephemeralPVC).
				Build()

			reconciler := &WorkspaceReconciler{
				Client:    kubeClient,
				APIReader: kubeClient,
				Scheme:    scheme,
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.Docker.RuntimeClass = testResizeNonKataRuntimeClass
					cfg.Docker.StorageClass = auditTestStorageClass
				}),
			}

			linuxRuntime, err := podspec.Resolve(podspec.Target{OS: corev1.Linux})
			require.NoError(t, err)

			resolved := &workspaceobj.ResolvedWorkspace{
				Runtime: linuxRuntime,
				RuntimeDef: &workspaceobj.PlannedRuntimeDefinition{
					UseBlockDocker: true,
				},
				ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, ctx, ws),
			}

			require.NoError(t, (&workspace.Workspace{
				Raw:  ws,
				Plan: resolved,
			}).SyncDocker(ctx, reconciler.kube().Client()))
			require.NotNil(t, resolved.Docker)
			assert.False(t, resolved.Docker.BlockVolume, "must match existing Filesystem PVC instead of desired Block mode")
		})

		t.Run("uses actual VolumeMode of adopted warm docker PVC instead of desired config", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := newArchiveTestScheme(t)
			blockMode := corev1.PersistentVolumeBlock

			ws := &workspacesv1alpha1.Workspace{
				Name:      "docker-mode-warm-ws",
				Namespace: testNamespace,
				UID:       "docker-mode-warm-ws-uid",
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
						Enabled: true,
					},
				},
			}

			warmPVC := &corev1.PersistentVolumeClaim{
				Name:      "warmpool-block-docker",
				Namespace: testNamespace,
				Labels: map[string]string{
					archiveobj.WorkspaceManagedByLabel:    ws.Name,
					workspaceobj.WorkspaceVolumeRoleLabel: workspaceobj.WorkspaceVolumeRoleEphemeralDocker,
				},
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       testArchiveKind,
						Name:       ws.Name,
						UID:        ws.UID,
						Controller: new(true),
					},
				},
				Spec: corev1.PersistentVolumeClaimSpec{
					VolumeMode: &blockMode,
				},
				Status: corev1.PersistentVolumeClaimStatus{
					Phase: corev1.ClaimBound,
				},
			}

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(ws, warmPVC).
				Build()

			reconciler := &WorkspaceReconciler{
				Client:    kubeClient,
				APIReader: kubeClient,
				Scheme:    scheme,
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.Docker.RuntimeClass = testResizeNonKataRuntimeClass
					cfg.Docker.StorageClass = auditTestStorageClass
				}),
			}

			linuxRuntime, err := podspec.Resolve(podspec.Target{OS: corev1.Linux})
			require.NoError(t, err)

			resolved := &workspaceobj.ResolvedWorkspace{
				Runtime: linuxRuntime,
				RuntimeDef: &workspaceobj.PlannedRuntimeDefinition{
					UseBlockDocker: false,
				},
				ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, ctx, ws),
			}

			require.NoError(t, (&workspace.Workspace{
				Raw:  ws,
				Plan: resolved,
			}).SyncDocker(ctx, reconciler.kube().Client()))
			require.NotNil(t, resolved.Docker)
			assert.True(t, resolved.Docker.BlockVolume, "must match existing Block PVC instead of desired Filesystem mode")
		})
	})

	// ROOT CAUSE:
	//
	// reconcileDockerPVC previously stamped workspaceVolumeRoleEphemeralDocker on
	// explicit persistent spec.docker.volume PVCs. Because deleteEphemeralDockerPVC
	// deletes every Workspace-owned PVC with that label on suspend/archive,
	// suspending a Workspace destroyed persistent Docker data.
	//
	// Only ephemeral and WarmPool Docker PVCs carry the ephemeral-docker role
	// label, so persistent spec.docker.volume PVCs survive suspension.
	t.Run("keeps a persistent docker PVC across suspension", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)

		ws := &workspacesv1alpha1.Workspace{
			Name:      "ws-persist-docker",
			Namespace: testNamespace,
			UID:       "ws-persist-docker-uid",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
					Enabled: true,
					Volume: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("5Gi"),
					},
				},
			},
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(ws).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.Docker.AllowUnsafeDefaultRuntime = new(true)
			}),
		}

		resolved := &workspaceobj.ResolvedWorkspace{
			Runtime:       testRCPlatform(t),
			ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, ctx, ws),
			RuntimeDef:    &workspaceobj.PlannedRuntimeDefinition{},
		}

		err := (&workspace.Workspace{
			Raw:  ws,
			Plan: resolved,
		}).SyncDocker(ctx, reconciler.kube().Client())
		rej, ok := asRejection(err)
		require.True(t, ok)
		assert.Equal(t, reasonDockerVolumeProvisioning, rej.Reason)
		assert.Zero(t, rej.RetryAfter, "provisioning Docker PVC waits on Owned PVC watch without polling")
		assert.NotEmpty(t, rej.Message)

		claimName := workspaceobj.WorkspaceDockerClaimName(ws.Name)

		require.NoError(t, dockerpvcs.DeleteEphemeralOf(ctx, reconciler.kube().Client(), ws))

		claim := new(corev1.PersistentVolumeClaim)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{
			Namespace: ws.Namespace,
			Name:      claimName,
		}, claim))
		assert.NotEqual(t, workspaceobj.WorkspaceVolumeRoleEphemeralDocker, claim.Labels[workspaceobj.WorkspaceVolumeRoleLabel])
	})

	t.Run("keeps an ephemeral docker PVC during warm suspend and deletes it otherwise", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)

		t.Run("RetainedOnWarmSuspendAndDeletedOnArchiveComplete", func(t *testing.T) {
			t.Parallel()

			scheme := newWarmWakeTestScheme(t)
			ws := &workspacesv1alpha1.Workspace{
				Name:       "ws-warm",
				Namespace:  testNamespace,
				UID:        types.UID("uid-ws-warm"),
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
					Docker:       &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Archive: &workspacesv1alpha1.StorageArchiveSpec{
							Enabled:        true,
							AfterSuspended: &metav1.Duration{Duration: time.Hour},
						},
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: "ws-warm-home",
					SuspendedAt:         ptr.To(metav1.NewTime(now)),
				},
			}

			homePVC := &corev1.PersistentVolumeClaim{
				Name:      "ws-warm-home",
				UID:       "warm-home-uid",
				Namespace: testNamespace,
				Status:    corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
			}
			require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

			dockerPVC := &corev1.PersistentVolumeClaim{
				Name:      workspaceobj.WorkspaceDockerEphemeralClaimName(ws.Name),
				Namespace: testNamespace,
				Status:    corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
			}
			require.NoError(t, controllerutil.SetControllerReference(ws, dockerPVC, scheme))

			fc := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(ws, homePVC, dockerPVC).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				WithObjects(ws, homePVC, dockerPVC).
				Build()

			r := &WorkspaceReconciler{
				Client:    fc,
				APIReader: fc,
				Scheme:    scheme,
				Clock:     testingclock.NewFakeClock(now),
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.Runtime.RunnerImage = testWarmWakeRunnerImage
					cfg.Runtime.RCKubeImage = testWarmWakeRCKubeImage
					cfg.Docker.RuntimeClass = "kata-clh"
					cfg.Docker.StorageClass = "local-lvm"
					cfg.StorageArchive.Bucket = "archive-bucket"
					cfg.StorageArchive.Region = "us-east-1"
				}),
				StorageArchive: archiveobj.Config{
					RepoPasswordSecret: "test-secret",
				},
			}

			// 1. Warm suspend retains <ws>-docker-ephemeral.
			res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
			require.NoError(t, err)
			assert.Equal(t, time.Hour, res.RequeueAfter)

			gotDockerPVC := new(corev1.PersistentVolumeClaim)
			require.NoError(t, fc.Get(context.Background(), client.ObjectKeyFromObject(dockerPVC), gotDockerPVC), "ephemeral docker PVC must be retained during WarmSuspended")

			// 2. Completing archive Job deletes both home PVC and <ws>-docker-ephemeral.
			job := &batchv1.Job{
				Name:      archiveobj.PushJobName(ws),
				Namespace: testNamespace,
				UID:       "archive-push-job-uid",
				OwnerReferences: []metav1.OwnerReference{
					*metav1.NewControllerRef(ws, workspacesv1alpha1.GroupVersion.WithKind(testArchiveKind)),
				},
				Status: batchv1.JobStatus{
					Succeeded: 1,
					Conditions: []batchv1.JobCondition{
						{Type: batchv1.JobComplete, Status: corev1.ConditionTrue},
					},
				},
			}
			require.NoError(t, fc.Create(context.Background(), job))

			wsLatest := new(workspacesv1alpha1.Workspace)
			require.NoError(t, fc.Get(context.Background(), client.ObjectKeyFromObject(ws), wsLatest))
			wsLatest.Status.StorageArchive = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
				State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
			}
			require.NoError(t, fc.Status().Update(context.Background(), wsLatest))

			// Remove hold pod so reconcileArchiveJob reaches completeArchiveJob.
			holdPod := &corev1.Pod{Name: archiveobj.HoldPodName(ws), Namespace: testNamespace}
			require.NoError(t, fc.Delete(context.Background(), holdPod))

			r.Clock = testingclock.NewFakeClock(now.Add(2 * time.Hour))
			// One pass records Archived; the pass its status write starts
			// deletes the volumes.
			for range 2 {
				_, err = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
				require.NoError(t, err)
			}

			err = fc.Get(context.Background(), client.ObjectKeyFromObject(dockerPVC), new(corev1.PersistentVolumeClaim))
			assert.True(t, apierrors.IsNotFound(err), "ephemeral docker PVC must be deleted when archiving completes")
		})

		t.Run("DeletedOnSuspendWhenArchiveDisabled", func(t *testing.T) {
			t.Parallel()

			scheme := newWarmWakeTestScheme(t)
			ws := &workspacesv1alpha1.Workspace{
				Name:       "ws-noarchive",
				Namespace:  testNamespace,
				UID:        types.UID("uid-ws-noarchive"),
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
					Docker:       &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("10Gi"),
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: "ws-noarchive-home",
				},
			}

			homePVC := &corev1.PersistentVolumeClaim{
				Name:      "ws-noarchive-home",
				Namespace: testNamespace,
				Status:    corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
			}
			require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

			dockerPVC := &corev1.PersistentVolumeClaim{
				Name:      workspaceobj.WorkspaceDockerEphemeralClaimName(ws.Name),
				Namespace: testNamespace,
				Status:    corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
			}
			require.NoError(t, controllerutil.SetControllerReference(ws, dockerPVC, scheme))

			fc := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(ws, homePVC, dockerPVC).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				WithObjects(ws, homePVC, dockerPVC).
				Build()

			r := &WorkspaceReconciler{
				Client:    fc,
				APIReader: fc,
				Scheme:    scheme,
				Clock:     testingclock.NewFakeClock(now),
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.Runtime.RunnerImage = testWarmWakeRunnerImage
					cfg.Runtime.RCKubeImage = testWarmWakeRCKubeImage
					cfg.Docker.RuntimeClass = "kata-clh"
					cfg.Docker.StorageClass = "local-lvm"
				}),
			}

			_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
			require.NoError(t, err)

			err = fc.Get(context.Background(), client.ObjectKeyFromObject(dockerPVC), new(corev1.PersistentVolumeClaim))
			assert.True(t, apierrors.IsNotFound(err), "ephemeral docker PVC must be deleted on suspend when archive is disabled")
		})
	})
}

// testGPUResources stands in for a HAMi install configured with its own
// resource-name prefix.
var testGPUResources = workspaceobj.GPUResourceNames{
	Count:  "gpu.example.com/gpu",
	Memory: "gpu.example.com/gpumem",
	Cores:  "gpu.example.com/gpucores",
}

func TestWorkspaceGPU(t *testing.T) {
	t.Parallel()

	t.Run("requests GPUs through the configured resource names", func(t *testing.T) {
		t.Parallel()
		fixture := newAdmissionFixture(t, true)
		fixture.reconciler.Config = newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
			cfg.GPU.Resource = string(testGPUResources.Count)
			cfg.GPU.MemoryResource = string(testGPUResources.Memory)
			cfg.GPU.CoresResource = string(testGPUResources.Cores)
		})
		fixture.workspace.Spec.GPU = &workspacesv1alpha1.WorkspaceGPU{
			Count:  1,
			Memory: new(resource.MustParse("1500Mi")),
			Cores:  ptr.To(int32(10)),
		}
		fixture.workspace.Spec.Resources = corev1.ResourceRequirements{
			Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("8Gi")},
		}
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))

		fixture.reconcile(t)

		pod := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), pod))

		var resources corev1.ResourceRequirements

		for _, container := range pod.Spec.Containers {
			if container.Name == workspaceobj.RuntimeContainerName {
				resources = container.Resources
			}
		}

		want := corev1.ResourceList{
			testGPUResources.Count:  resource.MustParse("1"),
			testGPUResources.Memory: resource.MustParse("1500"),
			testGPUResources.Cores:  resource.MustParse("10"),
		}
		for name, quantity := range want {
			assert.Zero(t, quantity.Cmp(resources.Limits[name]), "limit %s", name)
			assert.Zero(t, quantity.Cmp(resources.Requests[name]), "request %s", name)
		}

		memory := resource.MustParse("8Gi")
		assert.Zero(t, memory.Cmp(resources.Limits[corev1.ResourceMemory]), "keep spec.resources")
		assert.NotContains(t, resources.Limits, corev1.ResourceName("nvidia.com/gpu"), "use only the configured names")
	})

	t.Run("keeps the plan fingerprint without a GPU", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{Spec: workspacesv1alpha1.WorkspaceSpec{Resources: corev1.ResourceRequirements{
			Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2")},
		}}}
		before, err := workspaceobj.ComputePlanFingerprint(ws, &workspaceobj.ResolvedWorkspace{})
		require.NoError(t, err)

		after, err := workspaceobj.ComputePlanFingerprint(ws, &workspaceobj.ResolvedWorkspace{GPUResources: testGPUResources})
		require.NoError(t, err)

		assert.Equal(t, before, after, "configuring GPU resource names does not replace Pods without spec.gpu")
	})
}

// ROOT CAUSE:
// A runtime Pod that no node can fit, for example one asking for a GPU
// resource name no node advertises, stayed Pending while the Workspace said
// Starting, so a waiting caller never learned why.
func TestUnschedulableRuntimePodIsReported(t *testing.T) {
	t.Parallel()
	fixture := newAdmissionFixture(t, true)
	fixture.reconcile(t)

	pod := new(corev1.Pod)
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), pod))

	const schedulerMessage = "0/15 nodes are available: 4 Insufficient nvidia.com/gpu, 11 node(s) had untolerated taint(s)."

	pod.Status.Phase = corev1.PodPending
	pod.Status.Conditions = []corev1.PodCondition{{
		Type:    corev1.PodScheduled,
		Status:  corev1.ConditionFalse,
		Reason:  corev1.PodReasonUnschedulable,
		Message: schedulerMessage,
	}}
	require.NoError(t, fixture.client.Status().Update(fixture.ctx, pod))

	fixture.reconcile(t)

	ready := fixture.ready(t)
	assert.Equal(t, metav1.ConditionFalse, ready.Status)
	assert.Equal(t, workspacesv1alpha1.WorkspaceReasonUnschedulable, ready.Reason)
	assert.Contains(t, ready.Message, schedulerMessage, "carry the scheduler's explanation")
	assert.Equal(t, pod.Name, fixture.workspace.Status.PodName, "the Pod exists while it waits for a node")

	pod.Status.Conditions[0].Status = corev1.ConditionTrue
	pod.Status.Conditions[0].Reason = ""
	pod.Status.Conditions[0].Message = ""
	require.NoError(t, fixture.client.Status().Update(fixture.ctx, pod))
	fixture.reconcile(t)
	assert.Equal(t, workspaceobj.ReasonStarting, fixture.ready(t).Reason, "a scheduled Pod is starting again")
}

const (
	testDRADeviceClass = "gpu.example.com"
	testDRANamespace   = "dra-ns"
)

func TestReconcileWorkspaceDRA(t *testing.T) {
	t.Parallel()

	extendedCfg := managerconfig.DefaultConfig().GPU
	extendedCfg.Mode = managerconfig.GPUModeExtended

	scheme := newTestScheme(t)

	// ROOT CAUSE:
	//
	// SyncGPUClaims read the runtime Pod live whenever the cache showed none,
	// to make sure no Pod used a superseded template before it deleted one. It
	// did so also when there was no superseded template to delete, so every
	// Workspace start, GPU or not, cost one uncached Pod GET.
	//
	// The superseded templates are now looked up in the cache first; without
	// one there is nothing to delete and no live read.
	t.Run("reads nothing live without a superseded template", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{Namespace: testDRANamespace, Name: "ws-no-gpu", UID: types.UID("uid-no-gpu")}
		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws).Build()
		live := k8stest.NewCallCounter()
		reconciler := &WorkspaceReconciler{Client: fakeClient, APIReader: live.Wrap(fakeClient), Scheme: scheme}

		require.NoError(t, (&workspace.Workspace{
			Raw:  ws,
			Plan: &workspaceobj.ResolvedWorkspace{},
		}).SyncGPUClaims(context.Background(), reconciler.kube().Client(), reconciler.kube().LiveReader()))
		assert.Zero(t, live.Snapshot().Reads())
	})

	t.Run("creates template, fans claims to runtime and docker containers, and GCs owned stale templates only", func(t *testing.T) {
		t.Parallel()

		mem := resource.MustParse("2048Mi")
		ws := &workspacesv1alpha1.Workspace{
			Namespace: testDRANamespace,
			Name:      "ws-sysbox",
			UID:       types.UID("uid-sysbox"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				RuntimeClassName: ptr.To("sysbox-runc"),
				Docker:           &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
				GPU: &workspacesv1alpha1.WorkspaceGPU{
					Count:  1,
					Memory: &mem,
				},
			},
		}

		ownedStale := &resourcev1.ResourceClaimTemplate{
			Namespace:       testDRANamespace,
			Name:            "ws-sysbox-gpu-00000000",
			Labels:          map[string]string{archiveobj.WorkspaceManagedByLabel: ws.Name},
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ws, workspacesv1alpha1.SchemeGroupVersion.WithKind("Workspace"))},
		}
		foreignLabeled := &resourcev1.ResourceClaimTemplate{
			Namespace: testDRANamespace,
			Name:      "foreign-template",
			Labels:    map[string]string{archiveobj.WorkspaceManagedByLabel: ws.Name},
		}

		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, ownedStale, foreignLabeled).Build()
		reconciler := &WorkspaceReconciler{Client: fakeClient, Scheme: scheme}

		cfg := managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA: &managerconfig.GPUDRAConfig{
				DeviceClassName: testDRADeviceClass,
			},
		}

		gpuPlan, err := workspaceobj.PlanGPU(ws, runtimedef.GPUModeHostDevice, cfg)
		require.NoError(t, err)

		require.NoError(t, (&workspace.Workspace{
			Raw: ws,
			Plan: &workspaceobj.ResolvedWorkspace{
				GPUPlan: gpuPlan,
			},
		}).SyncGPUClaims(context.Background(), reconciler.kube().Client(), reconciler.kube().LiveReader()))

		var list resourcev1.ResourceClaimTemplateList
		require.NoError(t, fakeClient.List(context.Background(), &list))

		names := make([]string, 0, len(list.Items))
		for i := range list.Items {
			names = append(names, list.Items[i].Name)
		}

		assert.Contains(t, names, gpuPlan.DesiredTemplate.Name)
		assert.NotContains(t, names, ownedStale.Name, "owned stale template must be GC'd")
		assert.Contains(t, names, foreignLabeled.Name, "foreign template with matching label must never be deleted")

		// Verify single-pass Pod rendering attaches claims to both runtime and docker containers.
		platform, err := podspec.Resolve(podspec.Target{
			OS:        corev1.Linux,
			Placement: podspec.Placement{RuntimeClassName: ptr.To("sysbox-runc")},
		})
		require.NoError(t, err)

		pod, err := platform.WorkspacePod(podspec.WorkspacePodIntent{
			Metadata:                metav1.ObjectMeta{Name: ws.Name, Namespace: ws.Namespace},
			Image:                   "registry.example.com/runner:v1",
			HomeClaim:               "ws-home",
			RCKubeImage:             "registry.example.com/rc-kube:v1",
			HostUsers:               ptr.To(false),
			PodResourceClaims:       gpuPlan.PodClaims,
			ContainerResourceClaims: gpuPlan.ContainerClaims,
			Features:                []runtimedef.EnabledFeature{{Name: runtimedef.FeatureDocker, Mode: string(runtimedef.DockerModeUnprivileged)}},
			Docker: &podspec.WorkspaceDockerPodConfig{
				Image: "docker:29-dind",
			},
		})
		require.NoError(t, err)
		require.NotNil(t, pod.Spec.HostUsers)
		assert.False(t, *pod.Spec.HostUsers)
		require.Len(t, pod.Spec.ResourceClaims, 1)
		assert.Equal(t, gpuPlan.ContainerClaims, pod.Spec.Containers[0].Resources.Claims)

		var dockerSidecar *corev1.Container

		for i := range pod.Spec.InitContainers {
			if pod.Spec.InitContainers[i].Name == podspec.DockerContainerName {
				dockerSidecar = &pod.Spec.InitContainers[i]
				break
			}
		}

		require.NotNil(t, dockerSidecar)
		assert.Nil(t, dockerSidecar.SecurityContext.Privileged)
		assert.Equal(t, gpuPlan.ContainerClaims, dockerSidecar.Resources.Claims)
	})

	t.Run("collects owned template when switching from DRA back to Extended", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Namespace: testDRANamespace,
			Name:      "ws-mode-flip",
			UID:       types.UID("uid-mode-flip"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{Count: 1},
			},
		}

		ownedStale := &resourcev1.ResourceClaimTemplate{
			Namespace:       testDRANamespace,
			Name:            "ws-mode-flip-gpu-12345678",
			Labels:          map[string]string{archiveobj.WorkspaceManagedByLabel: ws.Name},
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ws, workspacesv1alpha1.SchemeGroupVersion.WithKind("Workspace"))},
		}

		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, ownedStale).Build()
		reconciler := &WorkspaceReconciler{Client: fakeClient, Scheme: scheme}

		gpuPlan, err := workspaceobj.PlanGPU(ws, runtimedef.GPUModeHostDevice, extendedCfg)
		require.NoError(t, err)
		assert.Nil(t, gpuPlan.DesiredTemplate)

		require.NoError(t, (&workspace.Workspace{
			Raw: ws,
			Plan: &workspaceobj.ResolvedWorkspace{
				GPUPlan: gpuPlan,
			},
		}).SyncGPUClaims(context.Background(), reconciler.kube().Client(), reconciler.kube().LiveReader()))

		var list resourcev1.ResourceClaimTemplateList
		require.NoError(t, fakeClient.List(context.Background(), &list))
		assert.Empty(t, list.Items, "owned template must be collected after switching from DRA to Extended")
	})

	t.Run("rejects foreign-owned template with matching name", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Namespace: testDRANamespace,
			Name:      "ws-conflict",
			UID:       types.UID("uid-conflict"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{Count: 1},
			},
		}

		cfg := managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA: &managerconfig.GPUDRAConfig{
				DeviceClassName: testDRADeviceClass,
			},
		}

		gpuPlan, err := workspaceobj.PlanGPU(ws, runtimedef.GPUModeHostDevice, cfg)
		require.NoError(t, err)

		foreign := &resourcev1.ResourceClaimTemplate{
			Namespace: testDRANamespace,
			Name:      gpuPlan.DesiredTemplate.Name,
		}

		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, foreign).Build()
		reconciler := &WorkspaceReconciler{Client: fakeClient, Scheme: scheme}

		err = (&workspace.Workspace{
			Raw: ws,
			Plan: &workspaceobj.ResolvedWorkspace{
				GPUPlan: gpuPlan,
			},
		}).SyncGPUClaims(context.Background(), reconciler.kube().Client(), reconciler.kube().LiveReader())
		rej, ok := asRejection(err)
		require.True(t, ok)
		assert.Equal(t, workspaceobj.ReasonDRATemplateFailed, rej.Reason)
	})

	t.Run("defers GC while live runtime Pod still exists even if status RuntimePodName is empty", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Namespace: testDRANamespace,
			Name:      "ws-pod-alive",
			UID:       types.UID("uid-pod-alive"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{Count: 1},
			},
		}
		livePod := &corev1.Pod{
			Namespace: testDRANamespace,
			Name:      ws.Name,
		}
		ownedStale := &resourcev1.ResourceClaimTemplate{
			Namespace:       testDRANamespace,
			Name:            "ws-pod-alive-gpu-oldhash1",
			Labels:          map[string]string{archiveobj.WorkspaceManagedByLabel: ws.Name},
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ws, workspacesv1alpha1.SchemeGroupVersion.WithKind("Workspace"))},
		}

		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, livePod, ownedStale).Build()
		reconciler := &WorkspaceReconciler{Client: fakeClient, APIReader: fakeClient, Scheme: scheme}

		gpuPlan, err := workspaceobj.PlanGPU(ws, runtimedef.GPUModeHostDevice, extendedCfg)
		require.NoError(t, err)

		require.NoError(t, (&workspace.Workspace{
			Raw: ws,
			Plan: &workspaceobj.ResolvedWorkspace{
				GPUPlan: gpuPlan,
			},
		}).SyncGPUClaims(context.Background(), reconciler.kube().Client(), reconciler.kube().LiveReader()))

		var stillThere resourcev1.ResourceClaimTemplate
		require.NoError(t, fakeClient.Get(context.Background(), types.NamespacedName{
			Namespace: ownedStale.Namespace,
			Name:      ownedStale.Name,
		}, &stillThere))
	})

	t.Run("blocks while the owned template is terminating", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Namespace: testDRANamespace,
			Name:      "ws-term",
			UID:       types.UID("uid-term"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{
					Count:           1,
					DeviceClassName: "custom.gpu.example.io",
				},
			},
		}

		cfg := managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA:  &managerconfig.GPUDRAConfig{DeviceClassName: testDRADeviceClass},
		}

		gpuPlan, err := workspaceobj.PlanGPU(ws, runtimedef.GPUModeHostDevice, cfg)
		require.NoError(t, err)
		assert.Equal(t, "custom.gpu.example.io", gpuPlan.DesiredTemplate.Spec.Spec.Devices.Requests[0].Exactly.DeviceClassName)

		now := metav1.Now()
		terminating := gpuPlan.DesiredTemplate.DeepCopy()
		terminating.DeletionTimestamp = &now
		terminating.Finalizers = []string{"test.rc.ayaka.io/hold"}

		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, terminating).Build()
		reconciler := &WorkspaceReconciler{Client: fakeClient, APIReader: fakeClient, Scheme: scheme}

		err = (&workspace.Workspace{
			Raw: ws,
			Plan: &workspaceobj.ResolvedWorkspace{
				GPUPlan: gpuPlan,
			},
		}).SyncGPUClaims(context.Background(), reconciler.kube().Client(), reconciler.kube().LiveReader())
		rej, ok := asRejection(err)
		require.True(t, ok)
		assert.Zero(t, rej.RetryAfter, "the ResourceClaimTemplate watch wakes the Workspace")
		assert.Equal(t, workspaceobj.ReasonDRATemplateFailed, rej.Reason)
	})

	t.Run("rejects DRA GPU plan when deviceClassName is unset or user claim collides with rc-gpu", func(t *testing.T) {
		t.Parallel()

		wsMissingClass := &workspacesv1alpha1.Workspace{
			Namespace: testDRANamespace,
			Name:      "ws-no-class",
			UID:       types.UID("uid-no-class"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{Count: 1},
			},
		}
		_, err := workspaceobj.PlanGPU(wsMissingClass, runtimedef.GPUModeHostDevice, managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
		})
		rej, ok := asRejection(err)
		require.True(t, ok)
		assert.Zero(t, rej.RetryAfter)
		assert.Equal(t, workspaceobj.ReasonDRAPlanInvalid, rej.Reason)

		wsCollide := &workspacesv1alpha1.Workspace{
			Namespace: testDRANamespace,
			Name:      "ws-collide",
			UID:       types.UID("uid-collide"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{Count: 1},
				ResourceClaims: []corev1.PodResourceClaim{
					{Name: workspaceobj.WorkspaceGPUClaimName, ResourceClaimName: ptr.To("user-claim")},
				},
			},
		}
		_, err = workspaceobj.PlanGPU(wsCollide, runtimedef.GPUModeHostDevice, managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA:  &managerconfig.GPUDRAConfig{DeviceClassName: testDRADeviceClass},
		})
		rej, ok = asRejection(err)
		require.True(t, ok)
		assert.Equal(t, workspaceobj.ReasonDRAPlanInvalid, rej.Reason)
		assert.Contains(t, rej.Message, "conflicts with synthesized claim")
	})

	t.Run("rounds sub-MiB GPU memory up in Extended mode and handles nil reader in runtimePodAbsent", func(t *testing.T) {
		t.Parallel()

		subMiB := resource.MustParse("1500Ki")
		ws := &workspacesv1alpha1.Workspace{
			Namespace: testDRANamespace,
			Name:      "ws-extended-roundup",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{
					Count:  1,
					Memory: &subMiB,
					Cores:  ptr.To(int32(25)),
				},
			},
		}
		names := workspaceobj.DefaultGPUResourceNames()
		gpuPlan, err := workspaceobj.PlanGPU(ws, runtimedef.GPUModeHostDevice, managerconfig.GPUConfig{
			Mode:           managerconfig.GPUModeExtended,
			Resource:       string(names.Count),
			MemoryResource: string(names.Memory),
			CoresResource:  string(names.Cores),
		})
		require.NoError(t, err)
		assert.Nil(t, gpuPlan.DesiredTemplate)
		memQty := gpuPlan.Resources.Requests[names.Memory]
		coresQty := gpuPlan.Resources.Limits[names.Cores]

		assert.Equal(t, int64(2), memQty.Value())
		assert.Equal(t, int64(25), coresQty.Value())
	})
}

const (
	testUpgradedImage       = "ghcr.io/example/rc/runner:upgraded"
	testUpgradedRunnerImage = "ghcr.io/example/rc/runner:next"
)

// runtimeContainerImage returns the image of the rc-kube container of the
// Workspace runtime Pod.
func (fixture *admissionFixture) runtimeContainerImage(t *testing.T) string {
	t.Helper()

	pod := new(corev1.Pod)
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), pod))

	for _, container := range pod.Spec.Containers {
		if container.Name == workspaceobj.RuntimeContainerName {
			return container.Image
		}
	}

	require.Fail(t, "the runtime Pod has no rc-kube container")

	return ""
}

func (fixture *admissionFixture) outdated(t *testing.T) *metav1.Condition {
	t.Helper()

	condition := meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionOutdated)
	require.NotNil(t, condition)

	return condition
}

func (fixture *admissionFixture) update(t *testing.T, change func(*workspacesv1alpha1.Workspace)) {
	t.Helper()
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), fixture.workspace))
	change(fixture.workspace)

	fixture.workspace.Generation++ // The fake client does not advance generation.
	require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))
}

// suspend stops the runtime Pod and confirms the suspension.
func (fixture *admissionFixture) suspend(t *testing.T) {
	t.Helper()
	fixture.update(t, func(workspace *workspacesv1alpha1.Workspace) {
		workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
	})
	fixture.reconcile(t)
	fixture.reconcile(t)
	err := fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), new(corev1.Pod))
	require.True(t, apierrors.IsNotFound(err), "the suspended Workspace has no runtime Pod")
	require.Equal(t, workspaceobj.ReasonSuspended, fixture.ready(t).Reason)
}

func (fixture *admissionFixture) start(t *testing.T) {
	t.Helper()
	fixture.update(t, func(workspace *workspacesv1alpha1.Workspace) {
		workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
	})
	fixture.reconcile(t)
}

func TestWorkspaceImage(t *testing.T) {
	t.Parallel()

	t.Run("waits for the next start to apply a change", func(t *testing.T) {
		t.Parallel()
		fixture := newAdmissionFixture(t, true)
		fixture.reconcile(t)
		require.Equal(t, testRuntimeImage, fixture.runtimeContainerImage(t))
		require.Equal(t, testRuntimeImage, fixture.workspace.Status.RuntimeImage)

		pod := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), pod))

		fixture.update(t, func(workspace *workspacesv1alpha1.Workspace) {
			workspace.Spec.Image = testUpgradedImage
		})
		fixture.reconcile(t)

		running := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), running), "an image change does not replace the running Pod")
		assert.Equal(t, pod.UID, running.UID)
		assert.Equal(t, testRuntimeImage, fixture.runtimeContainerImage(t))
		assert.Equal(t, testRuntimeImage, fixture.workspace.Status.RuntimeImage, "status keeps the image of the running Pod")
		outdated := fixture.outdated(t)
		assert.Equal(t, metav1.ConditionTrue, outdated.Status)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonImageChangePending, outdated.Reason)
		assert.Contains(t, outdated.Message, testUpgradedImage)

		fixture.suspend(t)
		assert.Equal(t, testRuntimeImage, fixture.workspace.Status.RuntimeImage, "a suspended Workspace records the change only when it starts")
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonImageChangePending, fixture.outdated(t).Reason)

		fixture.start(t)
		assert.Equal(t, testUpgradedImage, fixture.runtimeContainerImage(t), "the next runtime Pod uses the new image")
		assert.Equal(t, testUpgradedImage, fixture.workspace.Status.RuntimeImage)
		outdated = fixture.outdated(t)
		assert.Equal(t, metav1.ConditionFalse, outdated.Status)
		assert.Equal(t, "Current", outdated.Reason)

		// Rollback is the same operation in the other direction.
		fixture.suspend(t)
		fixture.update(t, func(workspace *workspacesv1alpha1.Workspace) {
			workspace.Spec.Image = testRuntimeImage
		})
		fixture.start(t)
		assert.Equal(t, testRuntimeImage, fixture.runtimeContainerImage(t))
		assert.Equal(t, testRuntimeImage, fixture.workspace.Status.RuntimeImage)
	})

	t.Run("follows the base runner image without spec.image", func(t *testing.T) {
		t.Parallel()
		fixture := newAdmissionFixture(t, true)
		fixture.update(t, func(workspace *workspacesv1alpha1.Workspace) {
			workspace.Spec.Image = ""
		})
		fixture.reconcile(t)
		require.Equal(t, testRunnerImage, fixture.runtimeContainerImage(t))
		require.Equal(t, testRunnerImage, fixture.workspace.Status.RuntimeImage)

		// A controller upgrade changes --runner-image.
		fixture.reconciler.Config = newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
			cfg.Runtime.RunnerImage = testUpgradedRunnerImage
		})
		fixture.reconcile(t)
		assert.Equal(t, testRunnerImage, fixture.runtimeContainerImage(t), "a new base image does not replace the running Pod")
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonImageChangePending, fixture.outdated(t).Reason)

		fixture.suspend(t)
		fixture.start(t)
		assert.Equal(t, testUpgradedRunnerImage, fixture.runtimeContainerImage(t))
		assert.Equal(t, testUpgradedRunnerImage, fixture.workspace.Status.RuntimeImage)
		assert.Equal(t, metav1.ConditionFalse, fixture.outdated(t).Status)
	})

	t.Run("applies a change to a replacement Pod", func(t *testing.T) {
		t.Parallel()
		fixture := newAdmissionFixture(t, true)
		fixture.reconcile(t)
		fixture.update(t, func(workspace *workspacesv1alpha1.Workspace) {
			workspace.Spec.Image = testUpgradedImage
		})
		fixture.reconcile(t)
		require.Equal(t, testRuntimeImage, fixture.runtimeContainerImage(t))

		// A Pod that is gone for another reason, such as an eviction, is
		// replaced on the desired image.
		pod := &corev1.Pod{Name: fixture.workspace.Name, Namespace: fixture.workspace.Namespace}
		require.NoError(t, fixture.client.Delete(fixture.ctx, pod))
		fixture.reconcile(t)
		assert.Equal(t, testUpgradedImage, fixture.runtimeContainerImage(t))
		assert.Equal(t, testUpgradedImage, fixture.workspace.Status.RuntimeImage)
	})

	t.Run("keeps the captured image of an Environment clone", func(t *testing.T) {
		t.Parallel()
		requirements := require.New(t)
		scheme := newTestScheme(t)

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name: "prepared", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image: testUpgradedImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass,
					Size:             resource.MustParse("1Gi"),
				},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				CurrentRevision:        2,
				CurrentImage:           testUpgradedImage,
				CurrentVolumeClaimName: "prepared-2",
				Conditions: []metav1.Condition{
					{
						Type:   workspacesv1alpha1.WorkspaceEnvironmentConditionReady,
						Status: metav1.ConditionTrue,
						Reason: testWorkspaceReadyReason,
					},
				},
			},
		}
		workspace := &workspacesv1alpha1.Workspace{
			Name: "cloned", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Environments: []workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: environment.Name}},
				Image:        testUpgradedImage,
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				RuntimeImage: testRuntimeImage,
				Environments: []workspacesv1alpha1.PinnedEnvironment{{
					Name:     environment.Name,
					Revision: 1,
				}},
			},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(environment, workspace).Build()
		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.Runtime.RunnerImage = testUpgradedRunnerImage
			}),
		}

		resolved, err := resolveWorkspaceBase(context.Background(), reconciler, workspace)
		requirements.NoError(err)
		assert.Equal(t, testRuntimeImage, resolved.Image, "an Environment clone keeps the image captured at creation")
		assert.Empty(t, resolved.DesiredImage, "spec.image and the base image do not apply to an Environment clone")
		assert.False(t, resolved.ImageChangePending())
		assert.True(t, resolved.Outdated, "the newer Environment image is reported as Outdated")
	})
}

func TestWorkspaceImagePullOptions(t *testing.T) {
	t.Parallel()

	ws := &workspacesv1alpha1.Workspace{
		Name:      "pull-options-ws",
		Namespace: testNamespace,
		UID:       types.UID("uid-pull-options"),
		Spec: workspacesv1alpha1.WorkspaceSpec{
			Image:           "registry.example.com/workspace:v1",
			ImagePullPolicy: corev1.PullIfNotPresent,
			ImagePullSecrets: []corev1.LocalObjectReference{
				{Name: "regcred"},
			},
		},
	}
	resolved := &workspaceobj.ResolvedWorkspace{
		Image:         ws.Spec.Image,
		HomeClaimName: "workspace-pull-options-ws-home",
		RCKubeImage:   "registry.example.com/rc-kube:v1",
	}

	pod, err := workspaceobj.BuildRuntimePod(ws, resolved)
	require.NoError(t, err)
	require.Len(t, pod.Spec.Containers, 1)
	assert.Equal(t, corev1.PullIfNotPresent, pod.Spec.Containers[0].ImagePullPolicy)
	assert.Equal(t, []corev1.LocalObjectReference{{Name: "regcred"}}, pod.Spec.ImagePullSecrets)

	hashWithPullOpts := pod.Annotations[workspaceobj.WorkspacePlanFingerprintAnnotation]
	require.NotEmpty(t, hashWithPullOpts)

	workspaceDefault := ws.DeepCopy()
	workspaceDefault.Spec.ImagePullPolicy = ""
	workspaceDefault.Spec.ImagePullSecrets = nil

	defaultPod, err := workspaceobj.BuildRuntimePod(workspaceDefault, resolved)
	require.NoError(t, err)
	assert.Empty(t, defaultPod.Spec.Containers[0].ImagePullPolicy)
	assert.Empty(t, defaultPod.Spec.ImagePullSecrets)
	assert.NotEqual(t, hashWithPullOpts, defaultPod.Annotations[workspaceobj.WorkspacePlanFingerprintAnnotation], "plan fingerprint should reflect pull policy/secret changes")
}

func TestApplyWorkspacePodMetadata(t *testing.T) {
	t.Parallel()

	t.Run("keeps managed keys and removes stale keys", func(t *testing.T) {
		t.Parallel()
		assertions := assert.New(t)
		pod := &corev1.Pod{
			Labels: map[string]string{
				archiveobj.WorkspaceManagedByLabel: testWorkspaceName,
			},
			Annotations: map[string]string{
				workspaceobj.WorkspacePlanFingerprintAnnotation: "topology",
				testForeignAnnotation:                           "keep",
			}}

		changed := workspaceobj.ApplyWorkspacePodMetadata(pod, &workspacesv1alpha1.WorkspacePodMetadata{
			Labels: map[string]string{
				testTenantLabel:                    testTenantA,
				archiveobj.WorkspaceManagedByLabel: testForgedValue,
			},
			Annotations: map[string]string{
				testDoNotDisrupt: testTrueValue,
				workspaceobj.WorkspacePlanFingerprintAnnotation: testForgedValue,
			},
		})

		assertions.True(changed, "apply new keys")
		assertions.Equal(testWorkspaceName, pod.Labels[archiveobj.WorkspaceManagedByLabel], "rc label wins over a reserved user key")
		assertions.Equal("topology", pod.Annotations[workspaceobj.WorkspacePlanFingerprintAnnotation], "rc annotation wins over a reserved user key")
		assertions.Equal(testTenantA, pod.Labels[testTenantLabel])
		assertions.Equal(testTrueValue, pod.Annotations[testDoNotDisrupt])
		assertions.JSONEq(`{"labels":["example.com/tenant"],"annotations":["karpenter.sh/do-not-disrupt"]}`, pod.Annotations[workspaceobj.WorkspacePodMetadataAnnotation], "record only the applied user keys")
		assertions.False(workspaceobj.ApplyWorkspacePodMetadata(pod, &workspacesv1alpha1.WorkspacePodMetadata{
			Labels:      map[string]string{testTenantLabel: testTenantA},
			Annotations: map[string]string{testDoNotDisrupt: testTrueValue},
		}), "an unchanged spec does not change the Pod")

		changed = workspaceobj.ApplyWorkspacePodMetadata(pod, &workspacesv1alpha1.WorkspacePodMetadata{
			Annotations: map[string]string{testCostCenter: "42"},
		})

		assertions.True(changed, "remove keys that are no longer requested")
		assertions.NotContains(pod.Labels, testTenantLabel)
		assertions.NotContains(pod.Annotations, testDoNotDisrupt)
		assertions.Equal("42", pod.Annotations[testCostCenter])
		assertions.Equal("keep", pod.Annotations[testForeignAnnotation], "keep keys that rc did not apply")
		assertions.Equal(testWorkspaceName, pod.Labels[archiveobj.WorkspaceManagedByLabel])

		assertions.True(workspaceobj.ApplyWorkspacePodMetadata(pod, nil), "clearing podMetadata removes the applied keys")
		assertions.NotContains(pod.Annotations, testCostCenter)
		assertions.NotContains(pod.Annotations, workspaceobj.WorkspacePodMetadataAnnotation, "drop the record when nothing is applied")
		assertions.Equal("keep", pod.Annotations[testForeignAnnotation])
	})
}

func TestWorkspacePodMetadata(t *testing.T) {
	t.Parallel()

	t.Run("keeps the plan fingerprint with priority class support", func(t *testing.T) {
		t.Parallel()

		workspace := &workspacesv1alpha1.Workspace{}
		resolved := &workspaceobj.ResolvedWorkspace{Runtime: testRCPlatform(t), Image: testRunnerImage}

		baseHash, err := workspaceobj.ComputePlanFingerprint(workspace, resolved)
		require.NoError(t, err)
		// Adding priorityClassName kept the hash of existing Pods, so that
		// upgrade did not replace them. Injecting rc-kube changed it once.
		assert.Equal(t, testLinuxPlanFingerprint, baseHash)

		workspace.Spec.PodMetadata = &workspacesv1alpha1.WorkspacePodMetadata{Labels: map[string]string{testTenantLabel: testTenantA}}
		metadataHash, err := workspaceobj.ComputePlanFingerprint(workspace, resolved)
		require.NoError(t, err)
		assert.Equal(t, baseHash, metadataHash, "metadata is updated in place and is not part of the plan")

		workspace.Spec.PriorityClassName = testPriorityClass
		priorityHash, err := workspaceobj.ComputePlanFingerprint(workspace, resolved)
		require.NoError(t, err)
		assert.NotEqual(t, baseHash, priorityHash, "priority is immutable on a Pod and changes the plan")
	})

	t.Run("patches the runtime in place", func(t *testing.T) {
		t.Parallel()
		assertions := assert.New(t)
		requirements := require.New(t)
		ctx := context.Background()
		fixture := newPodMetadataFixture(t, workspacesv1alpha1.WorkspaceSpec{
			PodMetadata: &workspacesv1alpha1.WorkspacePodMetadata{
				Labels:      map[string]string{testTenantLabel: testTenantA},
				Annotations: map[string]string{testDoNotDisrupt: testTrueValue},
			},
		})

		fixture.reconcile(t)

		pod := new(corev1.Pod)
		requirements.NoError(fixture.client.Get(ctx, fixture.key, pod), "create the runtime Pod")
		assertions.Equal(testTenantA, pod.Labels[testTenantLabel], "apply user labels at creation")
		assertions.Equal(testTrueValue, pod.Annotations[testDoNotDisrupt], "apply user annotations at creation")
		assertions.Equal(fixture.workspace.Name, pod.Labels[archiveobj.WorkspaceManagedByLabel], "keep the rc label")
		fingerprint := pod.Annotations[workspaceobj.WorkspacePlanFingerprintAnnotation]
		requirements.NotEmpty(fingerprint)

		pod.Annotations[testForeignAnnotation] = "keep"
		requirements.NoError(fixture.client.Update(ctx, pod), "simulate another controller annotating the Pod")

		fixture.updateSpec(t, func(spec *workspacesv1alpha1.WorkspaceSpec) {
			spec.PodMetadata = &workspacesv1alpha1.WorkspacePodMetadata{
				Labels:      map[string]string{testTenantLabel: "team-b"},
				Annotations: map[string]string{testCostCenter: "42"},
			}
		})
		fixture.reconcile(t)

		updated := new(corev1.Pod)
		requirements.NoError(fixture.client.Get(ctx, fixture.key, updated), "keep the runtime Pod")
		assertions.Zero(fixture.podDeletes.Load(), "a metadata change never deletes the runtime Pod")
		assertions.Equal(fingerprint, updated.Annotations[workspaceobj.WorkspacePlanFingerprintAnnotation], "a metadata change keeps the plan fingerprint")
		assertions.Equal("team-b", updated.Labels[testTenantLabel], "update a label in place")
		assertions.Equal("42", updated.Annotations[testCostCenter], "add an annotation in place")
		assertions.NotContains(updated.Annotations, testDoNotDisrupt, "remove an annotation dropped from the spec")
		assertions.Equal("keep", updated.Annotations[testForeignAnnotation], "keep annotations rc did not apply")
		assertions.Equal(fixture.workspace.Name, updated.Labels[archiveobj.WorkspaceManagedByLabel])
		assertions.Equal(workspaceobj.ReasonStarting, fixture.readyReason(t))
	})

	t.Run("rolls an idle runtime on a priority class change", func(t *testing.T) {
		t.Parallel()
		assertions := assert.New(t)
		requirements := require.New(t)
		ctx := context.Background()
		fixture := newPodMetadataFixture(t, workspacesv1alpha1.WorkspaceSpec{})

		fixture.reconcile(t)

		pod := new(corev1.Pod)
		requirements.NoError(fixture.client.Get(ctx, fixture.key, pod), "create the runtime Pod")
		assertions.Empty(pod.Spec.PriorityClassName)
		process := &workspacesv1alpha1.WorkspaceExec{
			Name: "priority-roll", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
					Name: fixture.workspace.Name,
				},
				Command: []string{testTrueValue},
			},
			Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning},
		}
		requirements.NoError(fixture.client.Create(ctx, process))
		requirements.NoError(fixture.client.Status().Update(ctx, process))

		fixture.updateSpec(t, func(spec *workspacesv1alpha1.WorkspaceSpec) {
			spec.PriorityClassName = testPriorityClass
			spec.PodMetadata = &workspacesv1alpha1.WorkspacePodMetadata{
				Labels: map[string]string{testTenantLabel: testTenantA},
			}
		})
		fixture.reconcile(t)

		blocked := new(corev1.Pod)
		requirements.NoError(fixture.client.Get(ctx, fixture.key, blocked), "keep a runtime Pod with active executions")
		assertions.Zero(fixture.podDeletes.Load(), "never restart a runtime Pod with active executions")
		assertions.Equal(workspacesv1alpha1.WorkspaceReasonPlanChangePending, fixture.outdatedReason(t), "report the waiting priority change")
		assertions.Empty(blocked.Spec.PriorityClassName)
		assertions.Equal(testTenantA, blocked.Labels[testTenantLabel], "metadata still updates while the roll waits")

		requirements.NoError(fixture.client.Delete(ctx, process), "finish the active execution")
		fixture.reconcile(t)
		assertions.True(apierrors.IsNotFound(fixture.client.Get(ctx, fixture.key, new(corev1.Pod))), "replace the idle runtime Pod")
		assertions.Equal(int32(1), fixture.podDeletes.Load())
		assertions.Equal("Replacing", fixture.readyReason(t))

		fixture.reconcile(t)

		replacement := new(corev1.Pod)
		requirements.NoError(fixture.client.Get(ctx, fixture.key, replacement), "create the replacement runtime Pod")
		assertions.Equal(testPriorityClass, replacement.Spec.PriorityClassName, "the replacement uses the new PriorityClass")
		assertions.Equal(testTenantA, replacement.Labels[testTenantLabel])
	})

	t.Run("rejects reserved keys before creating the runtime", func(t *testing.T) {
		t.Parallel()
		fixture := newPodMetadataFixture(t, workspacesv1alpha1.WorkspaceSpec{
			PodMetadata: &workspacesv1alpha1.WorkspacePodMetadata{
				Annotations: map[string]string{workspaceobj.WorkspaceWriteWorktreesAnnotation: testForgedValue},
			},
		})

		fixture.reconcile(t)

		assert.True(t, apierrors.IsNotFound(fixture.client.Get(context.Background(), fixture.key, new(corev1.Pod))), "create no runtime Pod")
		assert.Equal(t, workspaceobj.ReasonReservedPodMetadataKey, fixture.readyReason(t))
	})
}

func (fixture podMetadataFixture) updateSpec(t *testing.T, mutate func(*workspacesv1alpha1.WorkspaceSpec)) {
	t.Helper()

	current := new(workspacesv1alpha1.Workspace)
	require.NoError(t, fixture.client.Get(context.Background(), fixture.key, current))
	mutate(&current.Spec)

	current.Generation++
	require.NoError(t, fixture.client.Update(context.Background(), current))
}

func (fixture podMetadataFixture) outdatedReason(t *testing.T) string {
	t.Helper()

	current := new(workspacesv1alpha1.Workspace)
	require.NoError(t, fixture.client.Get(context.Background(), fixture.key, current))
	outdated := meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionOutdated)
	require.NotNil(t, outdated)

	return outdated.Reason
}

func TestResolveWorkspaceCredentials(t *testing.T) {
	t.Parallel()

	const (
		toolMode         = "TOOL_MODE"
		toolModeCI       = "ci"
		configFileKey    = "config.toml"
		codexAuthKey     = "auth.json"
		sshSecretName    = "bot-ssh-secret"
		sshPrivateKeyKey = "id_ed25519"
		sshKnownHostsKey = "known_hosts"
		httpBearerKey    = "bearer"
		sharedSecretName = "shared-secret"
		conflictToolPath = "/home/agent/.tool-conflict"
		hypervTestImage  = "hyperv/win11:base"
	)

	scheme := newTestScheme(t)

	newResolved := func(t *testing.T) *workspaceobj.ResolvedWorkspace {
		t.Helper()

		rt, err := podspec.Resolve(podspec.Target{OS: corev1.Linux})
		require.NoError(t, err)

		return &workspaceobj.ResolvedWorkspace{
			Runtime:     rt,
			Image:       "example.com/runner:latest",
			RCKubeImage: "example.com/rc-kube:latest",
		}
	}

	t.Run("projects ordered AgentCredential, Process Credential, and SSHPrivateKey Credential into Pod", func(t *testing.T) {
		t.Parallel()

		codexPrimarySecret := &corev1.Secret{
			Name: "codex-primary-secret", Namespace: testNamespace,
			Data: map[string][]byte{codexAuthKey: []byte(`{"token":"primary"}`)},
		}
		codexBackupSecret := &corev1.Secret{
			Name: "codex-backup-secret", Namespace: testNamespace,
			Data: map[string][]byte{codexAuthKey: []byte(`{"token":"backup"}`)},
		}
		processSecret := &corev1.Secret{
			Name: "tool-secret", Namespace: testNamespace,
			Data: map[string][]byte{configFileKey: []byte("key=value")},
		}
		sshSecret := &corev1.Secret{
			Name: sshSecretName, Namespace: testNamespace,
			Data: map[string][]byte{
				sshPrivateKeyKey: []byte("PRIVATE-KEY"),
				sshKnownHostsKey: []byte("github.com ssh-ed25519 AAAA"),
			},
		}
		httpSecret := &corev1.Secret{
			Name: "http-secret", Namespace: testNamespace,
			Data: map[string][]byte{httpBearerKey: []byte("bearer-token")},
		}

		codexPrimary := &configsv1alpha1.AgentCredential{
			Name: "codex-primary", Namespace: testNamespace,
			Spec: configsv1alpha1.AgentCredentialSpec{
				Agent:        configsv1alpha1.AgentTypeCodex,
				SecretKeyRef: configsv1alpha1.SecretKeyReference{Name: "codex-primary-secret", Key: codexAuthKey},
			},
		}
		codexBackup := &configsv1alpha1.AgentCredential{
			Name: "codex-backup", Namespace: testNamespace,
			Spec: configsv1alpha1.AgentCredentialSpec{
				Agent:        configsv1alpha1.AgentTypeCodex,
				SecretKeyRef: configsv1alpha1.SecretKeyReference{Name: "codex-backup-secret", Key: codexAuthKey},
			},
		}
		processCred := &configsv1alpha1.Credential{
			Name: "tool-cred", Namespace: testNamespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeProcess,
				Process: &configsv1alpha1.ProcessCredential{
					Files: []configsv1alpha1.CredentialFile{
						{
							DataRef:   configsv1alpha1.SecretKeyReference{Name: "tool-secret", Key: configFileKey},
							MountPath: "/home/agent/.config/tool/config.toml",
						},
					},
					Envs: []configsv1alpha1.CredentialEnv{
						{Name: toolMode, Value: toolModeCI},
					},
				},
			},
		}
		sshCred := &configsv1alpha1.Credential{
			Name: "bot-ssh", Namespace: testNamespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeSSHPrivateKey,
				SSHPrivateKey: &configsv1alpha1.SSHPrivateKeyCredential{
					PrivateKeyRef: configsv1alpha1.SecretKeyReference{Name: sshSecretName, Key: sshPrivateKeyKey},
					KnownHostsRef: configsv1alpha1.SecretKeyReference{Name: sshSecretName, Key: sshKnownHostsKey},
				},
			},
		}
		httpCred := &configsv1alpha1.Credential{
			Name: "http-cred", Namespace: testNamespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeHTTPBearerToken,
				HTTPBearerToken: &configsv1alpha1.HTTPBearerTokenCredential{
					TokenRef: configsv1alpha1.SecretKeyReference{Name: "http-secret", Key: httpBearerKey},
				},
			},
		}

		ws := &workspacesv1alpha1.Workspace{
			Name: "ws-creds", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				AgentCredentialRefs: []workspacesv1alpha1.LocalReference{
					{Name: "codex-primary"},
					{Name: "codex-backup"},
				},
				CredentialRefs: []workspacesv1alpha1.LocalReference{
					{Name: "tool-cred"},
					{Name: "bot-ssh"},
					{Name: "http-cred"},
				},
			},
		}

		fakeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(
				codexPrimarySecret, codexBackupSecret, processSecret, sshSecret, httpSecret,
				codexPrimary, codexBackup, processCred, sshCred, httpCred, ws,
			).
			Build()
		r := &WorkspaceReconciler{Client: fakeClient, APIReader: fakeClient, Scheme: scheme}
		resolved := newResolved(t)

		credentials, err := workspaceobj.ResolveWorkspaceCredentials(
			t.Context(), r.kube().Client(),
			ws.Namespace,
			ws.Spec.AgentCredentialRefs,
			ws.Spec.CredentialRefs,
			resolved.Runtime,
		)
		require.NoError(t, err)
		resolved.ApplyCredentials(credentials)

		pod, err := workspaceobj.BuildRuntimePod(ws, resolved)
		require.NoError(t, err)

		mountsByPath := make(map[string]corev1.VolumeMount)
		for _, m := range pod.Spec.Containers[0].VolumeMounts {
			mountsByPath[m.MountPath] = m
		}

		volumesByName := make(map[string]corev1.Volume)
		for _, v := range pod.Spec.Volumes {
			volumesByName[v.Name] = v
		}

		// First codex AgentCredential wins and is mounted read-only with 0600 permissions.
		codexMount, ok := mountsByPath["/home/agent/.codex/auth.json"]
		require.True(t, ok, "codex auth.json mount must exist")
		assert.True(t, codexMount.ReadOnly)
		assert.Equal(t, codexAuthKey, codexMount.SubPath)

		codexVol := volumesByName[codexMount.Name]
		require.NotNil(t, codexVol.Secret)
		assert.Equal(t, "codex-primary-secret", codexVol.Secret.SecretName)
		require.NotNil(t, codexVol.Secret.DefaultMode)
		assert.Equal(t, int32(0o600), *codexVol.Secret.DefaultMode)

		// Process Credential file & env are projected.
		procMount, ok := mountsByPath["/home/agent/.config/tool/config.toml"]
		require.True(t, ok, "process credential file mount must exist")
		assert.True(t, procMount.ReadOnly)
		assert.Equal(t, "data", procMount.SubPath)
		assert.Contains(t, pod.Spec.Containers[0].Env, corev1.EnvVar{Name: toolMode, Value: toolModeCI})

		// SSHPrivateKey Credential key & known_hosts are projected under ~/.ssh.
		sshKeyMount, ok := mountsByPath["/home/agent/.ssh/bot-ssh"]
		require.True(t, ok, "ssh private key mount must exist")
		assert.True(t, sshKeyMount.ReadOnly)
		assert.Equal(t, "id_key", sshKeyMount.SubPath)

		sshKHMount, ok := mountsByPath["/home/agent/.ssh/bot-ssh.known_hosts"]
		require.True(t, ok, "ssh known_hosts mount must exist")
		assert.True(t, sshKHMount.ReadOnly)
		assert.Equal(t, sshKnownHostsKey, sshKHMount.SubPath)

		// Exactly 4 credential mounts (codex primary, process file, ssh key, ssh known_hosts).
		assert.Len(t, resolved.CredentialMounts, 4)

		// prepare-home-mounts creates nested parent directories as UID 1000 before SubPath mounts.
		prepare := findInitContainer(pod, podspec.PrepareHomeMountsContainerName)
		require.NotNil(t, prepare, "prepare-home-mounts init container must exist for nested home credentials")
		assert.Equal(t, []string{
			"mkdir",
			"-p",
			"--",
			"/home/agent/.codex",
			"/home/agent/.config/tool",
			"/home/agent/.ssh",
		}, prepare.Command)
		assert.Equal(t, []corev1.VolumeMount{
			{
				Name:      "home",
				MountPath: "/home/agent",
			},
		}, prepare.VolumeMounts)
	})

	t.Run("returns retryable rejection when AgentCredential is missing", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name: "ws-missing", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				AgentCredentialRefs: []workspacesv1alpha1.LocalReference{{Name: "missing-codex"}},
			},
		}

		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws).Build()
		r := &WorkspaceReconciler{Client: fakeClient, APIReader: fakeClient, Scheme: scheme}

		credentials, err := workspaceobj.ResolveWorkspaceCredentials(
			t.Context(), r.kube().Client(),
			ws.Namespace,
			ws.Spec.AgentCredentialRefs,
			ws.Spec.CredentialRefs,
			newResolved(t).Runtime,
		)
		require.Error(t, err)
		assert.Equal(t, workspaceobj.PodCredentials{}, credentials)
		assert.Contains(t, err.Error(), "missing-codex")
	})

	t.Run("returns no environment when a later credential is missing", func(t *testing.T) {
		t.Parallel()

		first := &configsv1alpha1.Credential{
			Name:      "first",
			Namespace: testNamespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeProcess,
				Process: &configsv1alpha1.ProcessCredential{
					Envs: []configsv1alpha1.CredentialEnv{
						{Name: toolMode, Value: "example"},
					},
				},
			},
		}
		ws := &workspacesv1alpha1.Workspace{
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				CredentialRefs: []workspacesv1alpha1.LocalReference{
					{Name: first.Name},
					{Name: "missing"},
				},
			},
		}
		r := &WorkspaceReconciler{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(first).Build()}

		credentials, err := workspaceobj.ResolveWorkspaceCredentials(
			t.Context(), r.kube().Client(),
			ws.Namespace,
			ws.Spec.AgentCredentialRefs,
			ws.Spec.CredentialRefs,
			newResolved(t).Runtime,
		)
		rejection, ok := asRejection(err)
		require.True(t, ok)
		assert.Equal(t, "CredentialNotFound", rejection.Reason)
		assert.Equal(t, workspaceobj.PodCredentials{}, credentials)
	})

	t.Run("discards earlier projections when Process Credential mount paths conflict", func(t *testing.T) {
		t.Parallel()

		secret := &corev1.Secret{
			Name: sharedSecretName, Namespace: testNamespace,
			Data: map[string][]byte{"a": []byte("1"), "b": []byte("2")},
		}
		credA := &configsv1alpha1.Credential{
			Name: "cred-a", Namespace: testNamespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeProcess,
				Process: &configsv1alpha1.ProcessCredential{
					Files: []configsv1alpha1.CredentialFile{
						{DataRef: configsv1alpha1.SecretKeyReference{Name: sharedSecretName, Key: "a"}, MountPath: conflictToolPath},
					},
				},
			},
		}
		credB := &configsv1alpha1.Credential{
			Name: "cred-b", Namespace: testNamespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeProcess,
				Process: &configsv1alpha1.ProcessCredential{
					Files: []configsv1alpha1.CredentialFile{
						{DataRef: configsv1alpha1.SecretKeyReference{Name: sharedSecretName, Key: "b"}, MountPath: conflictToolPath},
					},
				},
			},
		}
		ws := &workspacesv1alpha1.Workspace{
			Name: "ws-conflict", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				CredentialRefs: []workspacesv1alpha1.LocalReference{{Name: "cred-a"}, {Name: "cred-b"}},
			},
		}

		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(secret, credA, credB, ws).Build()
		r := &WorkspaceReconciler{Client: fakeClient, APIReader: fakeClient, Scheme: scheme}

		credentials, err := workspaceobj.ResolveWorkspaceCredentials(
			t.Context(), r.kube().Client(),
			ws.Namespace,
			ws.Spec.AgentCredentialRefs,
			ws.Spec.CredentialRefs,
			newResolved(t).Runtime,
		)
		require.Error(t, err)
		assert.Equal(t, workspaceobj.PodCredentials{}, credentials)
		assert.Contains(t, err.Error(), conflictToolPath)
	})

	// ROOT CAUSE:
	//
	// Hyper-V VM Workspaces have SupportsProjections=false and deliver
	// AgentCredential/Credential data through the rc process protocol rather
	// than Kubernetes volume projections. ResolveDependencies still applied
	// Secret Volumes and SubPath VolumeMounts onto ResolvedWorkspace, and
	// podspec.WorkspacePod attached them onto the Hyper-V Pod.
	t.Run("skips Secret volume projections on Hyper-V VM Workspaces while still validating credentials", func(t *testing.T) {
		t.Parallel()

		codexSecret := &corev1.Secret{
			Name:      "codex-hyperv-secret",
			Namespace: testNamespace,
			Data:      map[string][]byte{codexAuthKey: []byte(`{"token":"hyperv"}`)},
		}
		processSecret := &corev1.Secret{
			Name:      "tool-hyperv-secret",
			Namespace: testNamespace,
			Data:      map[string][]byte{configFileKey: []byte("key=value")},
		}
		sshSecret := &corev1.Secret{
			Name:      sshSecretName,
			Namespace: testNamespace,
			Data: map[string][]byte{
				sshPrivateKeyKey: []byte("PRIVATE-KEY"),
				sshKnownHostsKey: []byte("github.com ssh-ed25519 AAAA"),
			},
		}
		codexCred := &configsv1alpha1.AgentCredential{
			Name:      "codex-hyperv",
			Namespace: testNamespace,
			Spec: configsv1alpha1.AgentCredentialSpec{
				Agent:        configsv1alpha1.AgentTypeCodex,
				SecretKeyRef: configsv1alpha1.SecretKeyReference{Name: "codex-hyperv-secret", Key: codexAuthKey},
			},
		}
		processCred := &configsv1alpha1.Credential{
			Name:      "tool-hyperv",
			Namespace: testNamespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeProcess,
				Process: &configsv1alpha1.ProcessCredential{
					Files: []configsv1alpha1.CredentialFile{
						{
							DataRef:   configsv1alpha1.SecretKeyReference{Name: "tool-hyperv-secret", Key: configFileKey},
							MountPath: `C:\home\agent\.config\tool\config.toml`,
						},
					},
					Envs: []configsv1alpha1.CredentialEnv{
						{Name: toolMode, Value: toolModeCI},
					},
				},
			},
		}
		sshCred := &configsv1alpha1.Credential{
			Name:      "ssh-hyperv",
			Namespace: testNamespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeSSHPrivateKey,
				SSHPrivateKey: &configsv1alpha1.SSHPrivateKeyCredential{
					PrivateKeyRef: configsv1alpha1.SecretKeyReference{Name: sshSecretName, Key: sshPrivateKeyKey},
					KnownHostsRef: configsv1alpha1.SecretKeyReference{Name: sshSecretName, Key: sshKnownHostsKey},
				},
			},
		}
		ws := &workspacesv1alpha1.Workspace{
			Name:      "win-hyperv-creds",
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS: corev1.Windows,
				NodeSelector: map[string]string{
					podspec.VirtualKubeletProviderKey: podspec.HyperVVirtualKubeletProvider,
				},
				AgentCredentialRefs: []workspacesv1alpha1.LocalReference{{Name: "codex-hyperv"}},
				CredentialRefs: []workspacesv1alpha1.LocalReference{
					{Name: "tool-hyperv"},
					{Name: "ssh-hyperv"},
				},
			},
		}

		fakeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(codexSecret, processSecret, sshSecret, codexCred, processCred, sshCred, ws).
			Build()
		reconciler := &WorkspaceReconciler{
			Client:    fakeClient,
			APIReader: fakeClient,
			Scheme:    scheme,
			Config:    newTestManagerConfigStore(t),
		}

		hypervRT, err := podspec.Resolve(podspec.Target{
			OS: corev1.Windows,
			Placement: podspec.Placement{
				NodeSelector: ws.Spec.NodeSelector,
			},
		})
		require.NoError(t, err)
		require.True(t, hypervRT.IsHyperVVM())

		resolved := &workspaceobj.ResolvedWorkspace{
			Runtime:       hypervRT,
			Image:         hypervTestImage,
			ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, t.Context(), ws),
		}

		err = (&workspace.Workspace{Raw: ws, Plan: resolved}).ResolveDependencies(t.Context(), reconciler.kube().Client())
		require.NoError(t, err)
		assert.Empty(t, resolved.Volumes, "Hyper-V VM Workspaces must not project Secret volumes")
		assert.Empty(t, resolved.VolumeMounts, "Hyper-V VM Workspaces must not project Secret volume mounts")
		assert.Empty(t, resolved.CredentialMounts, "Hyper-V VM Workspaces must not record projected credential mounts")
		assert.Equal(t, []corev1.EnvVar{{Name: toolMode, Value: toolModeCI}}, resolved.CredentialEnvironment)

		pod, err := workspaceobj.BuildRuntimePod(ws, resolved)
		require.NoError(t, err)
		assert.Empty(t, pod.Spec.Volumes, "Hyper-V VM Pods must not attach Kubernetes Secret volumes")
		require.Len(t, pod.Spec.Containers, 1)
		assert.Empty(t, pod.Spec.Containers[0].VolumeMounts, "Hyper-V VM Pods must not attach Kubernetes Secret SubPath mounts")
		assert.Equal(t, []corev1.EnvVar{{Name: toolMode, Value: toolModeCI}}, pod.Spec.Containers[0].Env)
	})

	t.Run("still validates missing Secret and missing Secret key on Hyper-V VM Workspaces", func(t *testing.T) {
		t.Parallel()

		agentCredMissingSecret := &configsv1alpha1.AgentCredential{
			Name:      "codex-missing-sec",
			Namespace: testNamespace,
			Spec: configsv1alpha1.AgentCredentialSpec{
				Agent:        configsv1alpha1.AgentTypeCodex,
				SecretKeyRef: configsv1alpha1.SecretKeyReference{Name: "absent-secret", Key: codexAuthKey},
			},
		}
		secretMissingKey := &corev1.Secret{
			Name:      "present-secret",
			Namespace: testNamespace,
			Data:      map[string][]byte{"other-key": []byte("x")},
		}
		agentCredMissingKey := &configsv1alpha1.AgentCredential{
			Name:      "codex-missing-key",
			Namespace: testNamespace,
			Spec: configsv1alpha1.AgentCredentialSpec{
				Agent:        configsv1alpha1.AgentTypeCodex,
				SecretKeyRef: configsv1alpha1.SecretKeyReference{Name: "present-secret", Key: codexAuthKey},
			},
		}

		fakeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(agentCredMissingSecret, secretMissingKey, agentCredMissingKey).
			Build()
		reconciler := &WorkspaceReconciler{
			Client:    fakeClient,
			APIReader: fakeClient,
			Scheme:    scheme,
			Config:    newTestManagerConfigStore(t),
		}

		hypervRT, err := podspec.Resolve(podspec.Target{
			OS: corev1.Windows,
			Placement: podspec.Placement{
				NodeSelector: map[string]string{
					podspec.VirtualKubeletProviderKey: podspec.HyperVVirtualKubeletProvider,
				},
			},
		})
		require.NoError(t, err)

		wsMissingSecret := &workspacesv1alpha1.Workspace{
			Name:      "win-missing-sec",
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS: corev1.Windows,
				NodeSelector: map[string]string{
					podspec.VirtualKubeletProviderKey: podspec.HyperVVirtualKubeletProvider,
				},
				AgentCredentialRefs: []workspacesv1alpha1.LocalReference{{Name: "codex-missing-sec"}},
			},
		}

		err = (&workspace.Workspace{
			Raw: wsMissingSecret,
			Plan: &workspaceobj.ResolvedWorkspace{
				Runtime:       hypervRT,
				Image:         hypervTestImage,
				ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, t.Context(), wsMissingSecret),
			},
		}).ResolveDependencies(t.Context(), reconciler.kube().Client())
		condErr, ok := errors.AsType[*conditions.BlockedError](err)
		require.True(t, ok)
		assert.Equal(t, workspaceobj.ReasonSecretNotFound, condErr.Reason)

		wsMissingKey := &workspacesv1alpha1.Workspace{
			Name:      "win-missing-key",
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS: corev1.Windows,
				NodeSelector: map[string]string{
					podspec.VirtualKubeletProviderKey: podspec.HyperVVirtualKubeletProvider,
				},
				AgentCredentialRefs: []workspacesv1alpha1.LocalReference{{Name: "codex-missing-key"}},
			},
		}

		err = (&workspace.Workspace{
			Raw: wsMissingKey,
			Plan: &workspaceobj.ResolvedWorkspace{
				Runtime:       hypervRT,
				Image:         hypervTestImage,
				ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, t.Context(), wsMissingKey),
			},
		}).ResolveDependencies(t.Context(), reconciler.kube().Client())
		condErr, ok = errors.AsType[*conditions.BlockedError](err)
		require.True(t, ok)
		assert.Equal(t, workspaceobj.ReasonSecretKeyNotFound, condErr.Reason)
	})
}

func TestReconcileDataPlane(t *testing.T) {
	t.Parallel()

	t.Run("keeps the SPIFFE volume and token idempotent", func(t *testing.T) {
		t.Parallel()

		const (
			wsNamespace = "team-a"
			gwID        = "spiffe://cluster.example.com/ns/rc-system/sa/data-plane-gateway"
		)

		scheme := newTestScheme(t)

		ws := &workspacesv1alpha1.Workspace{
			Name:      "dev-abc",
			Namespace: wsNamespace,
			UID:       "ws-uid-spiffe",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DataPlane: &workspacesv1alpha1.WorkspaceDataPlaneSpec{
					Enabled: true,
					SSH:     &workspacesv1alpha1.WorkspaceDataPlaneSSHSpec{Enabled: true},
				},
			},
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(ws).
			Build()

		reconciler := &WorkspaceReconciler{
			Client: kubeClient,
			Scheme: scheme,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.DataPlane.GatewaySPIFFEID = gwID
			}),
		}

		ctx := context.Background()
		resolved := &workspaceobj.ResolvedWorkspace{
			ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, ctx, ws),
		}
		domainWS := &workspace.Workspace{
			Raw:  ws,
			Plan: resolved,
		}
		err := domainWS.SyncDataPlane(ctx, reconciler.kube().Client(), reconciler.kube().LiveReader())
		require.NoError(t, err)
		require.NotNil(t, resolved.DataPlane)
		require.NotNil(t, resolved.DataPlaneStatus)
		require.Equal(t, gwID, resolved.DataPlane.GatewaySPIFFEID)
		require.Equal(t, "/spiffe-workload-api", resolved.DataPlane.SPIFFESocketDir)
		require.Equal(t, "spire-agent.sock", resolved.DataPlane.SPIFFESocketFile)
		require.True(t, resolved.DataPlane.EnableSSH)
		require.Empty(t, resolved.DataPlaneStatus.ServerCertSecretName)
		require.Equal(t, "dev-abc-data-plane-token", resolved.DataPlaneStatus.AccessTokenSecretName)

		tokenSecret := &corev1.Secret{}
		require.NoError(t, kubeClient.Get(ctx, types.NamespacedName{Namespace: wsNamespace, Name: "dev-abc-data-plane-token"}, tokenSecret))
		firstToken := string(tokenSecret.Data[gateway.DefaultAccessTokenSecretKey])
		require.GreaterOrEqual(t, len(firstToken), dataplanesecrets.MinTokenSize)

		// Re-running SyncDataPlane must be idempotent and keep the same token.
		err = domainWS.SyncDataPlane(ctx, reconciler.kube().Client(), reconciler.kube().LiveReader())
		require.NoError(t, err)

		tokenSecret2 := &corev1.Secret{}
		require.NoError(t, kubeClient.Get(ctx, types.NamespacedName{Namespace: wsNamespace, Name: "dev-abc-data-plane-token"}, tokenSecret2))
		require.Equal(t, firstToken, string(tokenSecret2.Data[gateway.DefaultAccessTokenSecretKey]))

		// Must NOT create any CA or TLS Secret.
		caSecret := &corev1.Secret{}
		require.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, types.NamespacedName{Namespace: wsNamespace, Name: "rc-data-plane-ca"}, caSecret)))

		tlsSecret := &corev1.Secret{}
		require.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, types.NamespacedName{Namespace: wsNamespace, Name: "dev-abc-data-plane-tls"}, tlsSecret)))
	})

	t.Run("requires the gateway SPIFFE ID", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)

		ws := &workspacesv1alpha1.Workspace{
			Name:      "demo",
			Namespace: "dataplane-missing-id",
			UID:       "ws-uid-2",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DataPlane: &workspacesv1alpha1.WorkspaceDataPlaneSpec{
					Enabled: true,
				},
			},
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(ws).
			Build()

		reconciler := &WorkspaceReconciler{
			Client: kubeClient,
			Scheme: scheme,
			Config: newTestManagerConfigStore(t),
		}

		resolved := &workspaceobj.ResolvedWorkspace{
			ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, context.Background(), ws),
		}
		err := (&workspace.Workspace{
			Raw:  ws,
			Plan: resolved,
		}).SyncDataPlane(context.Background(), reconciler.kube().Client(), reconciler.kube().LiveReader())
		require.ErrorContains(t, err, "data plane gateway SPIFFE ID is not configured")
	})

	t.Run("uses the Pod certificate signer", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)

		ws := &workspacesv1alpha1.Workspace{
			Name:      "demo-pcr",
			Namespace: testTenantA,
			UID:       "ws-uid-pcr",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DataPlane: &workspacesv1alpha1.WorkspaceDataPlaneSpec{
					Enabled: true,
				},
			},
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(ws).
			Build()

		reconciler := &WorkspaceReconciler{
			Client: kubeClient,
			Scheme: scheme,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.DataPlane.GatewaySPIFFEID = "spiffe://cluster.example.com/ns/rc-system/sa/data-plane-gateway"
				cfg.DataPlane.PodCertificateSigner = " spiffe.io/spire "
			}),
		}

		resolved := &workspaceobj.ResolvedWorkspace{
			ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, t.Context(), ws),
		}
		err := (&workspace.Workspace{
			Raw:  ws,
			Plan: resolved,
		}).SyncDataPlane(t.Context(), reconciler.kube().Client(), reconciler.kube().LiveReader())
		require.NoError(t, err)
		require.NotNil(t, resolved.DataPlane)
		require.Equal(t, "spiffe.io/spire", resolved.DataPlane.PodCertificateSigner)
	})
}

func TestDataPlaneAccessTokenReference(t *testing.T) {
	t.Parallel()

	ws := new(workspacesv1alpha1.Workspace)
	ws.Namespace = "sample"
	ref := new(corev1.SecretKeySelector)
	ref.Name = "access"
	ref.Key = gateway.DefaultAccessTokenSecretKey
	ws.Spec.DataPlane = &workspacesv1alpha1.WorkspaceDataPlaneSpec{
		Enabled:              true,
		AccessTokenSecretRef: ref,
	}
	r := &WorkspaceReconciler{
		Client: fake.NewClientBuilder().Build(),
		Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
			cfg.DataPlane.GatewaySPIFFEID = "spiffe://example.org/gateway"
		}),
	}
	ctx := t.Context()
	resolved := &workspaceobj.ResolvedWorkspace{
		ManagerConfig: resolveTestWorkspaceConfig(t, r, ctx, ws),
	}
	domainWS := &workspace.Workspace{
		Raw:  ws,
		Plan: resolved,
	}

	err := domainWS.SyncDataPlane(ctx, r.kube().Client(), r.kube().LiveReader())

	require.Nil(t, resolved.DataPlane)
	require.Nil(t, resolved.DataPlaneStatus)

	rej, ok := asRejection(err)
	require.True(t, ok)
	require.Zero(t, rej.RetryAfter, "the Secret watch wakes the Workspace")
	require.Equal(t, workspacesv1alpha1.WorkspaceReasonAccessTokenNotFound, rej.Reason)

	secret := &corev1.Secret{
		Name:      ref.Name,
		Namespace: ws.Namespace,
		Data:      map[string][]byte{ref.Key: make([]byte, dataplanesecrets.MinTokenSize)},
	}
	require.NoError(t, r.Create(ctx, secret))
	err = domainWS.SyncDataPlane(ctx, r.kube().Client(), r.kube().LiveReader())
	require.NoError(t, err)
	require.NotNil(t, resolved.DataPlaneStatus)
	require.Equal(t, ref.Name, resolved.DataPlaneStatus.AccessTokenSecretName)
}

func TestCompileWorkspaceServices(t *testing.T) {
	t.Parallel()

	t.Run("inherits the Workspace environment", func(t *testing.T) {
		t.Parallel()

		ws := serviceWorkspace()

		services, environment, reason, _ := workspaceobj.CompileWorkspaceServices(ws)

		require.Empty(t, reason)
		require.Len(t, services, 1)
		assert.Equal(t, processwire.Service{
			Name:             testServiceName,
			Command:          []string{testServiceCommand, testServiceArgument},
			WorkingDirectory: "/workspace/app",
			Environment:      map[string]string{testModeVariable: "service"},
			EnvironmentFrom: map[string]string{
				"GATEWAY":           processwire.ServiceEnvironmentPrefix + "0",
				testServiceVariable: processwire.ServiceEnvironmentPrefix + "1",
			},
		}, services[0], "the service env overrides the Workspace env, as a WorkspaceExec env does")
		require.Len(t, environment, 2)
		assert.Equal(t, processwire.ServiceEnvironmentPrefix+"1", environment[1].Name)
		assert.Equal(t, testServiceSecret, environment[1].ValueFrom.SecretKeyRef.Name, "Kubernetes reads the Secret; rc never copies its value")

		again, _, _, _ := workspaceobj.CompileWorkspaceServices(ws)
		assert.Equal(t, services, again, "the compiled form is deterministic because it is hashed")
	})

	t.Run("rejects field references", func(t *testing.T) {
		t.Parallel()

		ws := serviceWorkspace()
		ws.Spec.Env = append(ws.Spec.Env, corev1.EnvVar{
			Name:      "NODE",
			ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "spec.nodeName"}},
		})

		_, _, reason, message := workspaceobj.CompileWorkspaceServices(ws)

		assert.Equal(t, workspaceobj.ReasonInvalidServiceEnvironment, reason, "a WorkspaceExec cannot read field references either")
		assert.Contains(t, message, "NODE")
	})
}

func TestResolveWorkspaceServices(t *testing.T) {
	t.Parallel()

	t.Run("reports missing references", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newTestScheme(t)

		configMap := &corev1.ConfigMap{Name: testGatewayConfigMap, Namespace: testNamespace}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(configMap).Build()
		reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Config: newTestManagerConfigStore(t)}
		ws := serviceWorkspace()
		resolved := &workspaceobj.ResolvedWorkspace{
			ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, ctx, ws),
		}

		domainWS := &workspace.Workspace{Raw: ws, Plan: resolved}

		err := domainWS.ResolveServices(ctx, reconciler.kube().Client())
		rej, ok := conditions.AsBlockedError(err)
		require.True(t, ok, "got %v", err)
		assert.Equal(t, "SecretNotFound", rej.Reason, "report a missing Secret on the Workspace instead of a stuck container")
		assert.Zero(t, rej.RetryAfter, "the Secret watch wakes the Workspace instead of a poll")
		assert.Contains(t, rej.Message, testServiceSecret)

		secret := &corev1.Secret{Name: testServiceSecret, Namespace: testNamespace}
		require.NoError(t, kubeClient.Create(ctx, secret))
		require.NoError(t, domainWS.ResolveServices(ctx, reconciler.kube().Client()))
		assert.Len(t, resolved.Services, 1)
		assert.Len(t, resolved.ServiceEnvironment, 2)
	})
}

func TestWorkspaceTopologyTracksServices(t *testing.T) {
	t.Parallel()

	platform, err := podspec.Resolve(podspec.Target{OS: corev1.Linux})
	require.NoError(t, err)

	ws := serviceWorkspace()
	ws.Spec.Services = nil
	plain := &workspaceobj.ResolvedWorkspace{Runtime: platform, Image: testLinuxImage}
	withoutServices, err := workspaceobj.ComputePlanFingerprint(ws, plain)
	require.NoError(t, err)

	ws.Spec.Env = append(ws.Spec.Env, corev1.EnvVar{Name: "EXTRA", Value: "1"})
	changedEnv, err := workspaceobj.ComputePlanFingerprint(ws, plain)
	require.NoError(t, err)
	assert.Equal(t, withoutServices, changedEnv, "without services, env is read per execution and needs no new runtime")

	ws = serviceWorkspace()
	services, environment, _, _ := workspaceobj.CompileWorkspaceServices(ws)
	withServices := &workspaceobj.ResolvedWorkspace{Runtime: platform, Image: testLinuxImage, Services: services, ServiceEnvironment: environment}
	first, err := workspaceobj.ComputePlanFingerprint(ws, withServices)
	require.NoError(t, err)
	assert.NotEqual(t, withoutServices, first, "adding a service takes a new runtime")

	ws.Spec.Env = append(ws.Spec.Env, corev1.EnvVar{Name: "EXTRA", Value: "1"})
	services, environment, _, _ = workspaceobj.CompileWorkspaceServices(ws)
	withServices = &workspaceobj.ResolvedWorkspace{
		Runtime:            platform,
		Image:              testLinuxImage,
		Services:           services,
		ServiceEnvironment: environment,
		RCKubeImage:        testRCKubeImage,
	}
	second, err := workspaceobj.ComputePlanFingerprint(ws, withServices)
	require.NoError(t, err)
	assert.NotEqual(t, first, second, "a service sees the Workspace env, so a change takes a new runtime")

	pod, err := workspaceobj.BuildRuntimePod(ws, withServices)
	require.NoError(t, err)
	assert.Equal(t, second, pod.Annotations[workspaceobj.WorkspacePlanFingerprintAnnotation])
	_, hasServices := cliargs.Lookup(pod.Spec.Containers[0].Args, "services")
	assert.True(t, hasServices)
	assert.Equal(t, environment, pod.Spec.Containers[0].Env)
}

func TestWorkspacePodResize(t *testing.T) {
	t.Parallel()

	t.Run("keeps in-place resources out of the plan fingerprint", func(t *testing.T) {
		t.Parallel()

		runtimePlatform, err := podspec.Resolve(podspec.Target{OS: corev1.Linux})
		require.NoError(t, err)

		resolved := &workspaceobj.ResolvedWorkspace{
			Runtime: runtimePlatform,
			Image:   testResizeRunnerImageRef,
		}

		base := &workspacesv1alpha1.Workspace{
			Name: testResizeWorkspaceName, Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS: corev1.Linux,
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("500m"),
						corev1.ResourceMemory: resource.MustParse("512Mi"),
					},
					Limits: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("1"),
						corev1.ResourceMemory: resource.MustParse("1Gi"),
					},
				},
			},
		}

		baseHash, err := workspaceobj.ComputePlanFingerprint(base, resolved)
		require.NoError(t, err)

		t.Run("keeps plan fingerprint unchanged when cpu and memory scale within Burstable QoS", func(t *testing.T) {
			t.Parallel()

			scaled := base.DeepCopy()
			scaled.Spec.Resources.Requests[corev1.ResourceCPU] = resource.MustParse("1")
			scaled.Spec.Resources.Requests[corev1.ResourceMemory] = resource.MustParse("1Gi")
			scaled.Spec.Resources.Limits[corev1.ResourceCPU] = resource.MustParse("4")
			scaled.Spec.Resources.Limits[corev1.ResourceMemory] = resource.MustParse("8Gi")

			scaledHash, err := workspaceobj.ComputePlanFingerprint(scaled, resolved)
			require.NoError(t, err)
			assert.Equal(t, baseHash, scaledHash)
		})

		t.Run("changes plan fingerprint when QoS class changes from Burstable to Guaranteed", func(t *testing.T) {
			t.Parallel()

			guaranteed := base.DeepCopy()
			guaranteed.Spec.Resources.Requests[corev1.ResourceCPU] = resource.MustParse("2")
			guaranteed.Spec.Resources.Requests[corev1.ResourceMemory] = resource.MustParse("4Gi")
			guaranteed.Spec.Resources.Limits[corev1.ResourceCPU] = resource.MustParse("2")
			guaranteed.Spec.Resources.Limits[corev1.ResourceMemory] = resource.MustParse("4Gi")

			guaranteedHash, err := workspaceobj.ComputePlanFingerprint(guaranteed, resolved)
			require.NoError(t, err)
			assert.NotEqual(t, baseHash, guaranteedHash)
		})

		t.Run("changes plan fingerprint when resizePolicy changes", func(t *testing.T) {
			t.Parallel()

			withPolicy := base.DeepCopy()
			withPolicy.Spec.ResizePolicy = []corev1.ContainerResizePolicy{
				{
					ResourceName:  corev1.ResourceMemory,
					RestartPolicy: corev1.RestartContainer,
				},
			}

			policyHash, err := workspaceobj.ComputePlanFingerprint(withPolicy, resolved)
			require.NoError(t, err)
			assert.NotEqual(t, baseHash, policyHash)
		})
	})

	t.Run("resizes the runtime Pod in place", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newTestScheme(t)

		workspace := &workspacesv1alpha1.Workspace{
			Name:       testResizeWorkspaceName,
			Namespace:  testNamespace,
			UID:        types.UID("workspace-uid"),
			Generation: 2,
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS:           corev1.Linux,
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
				Image:        testResizeRunnerImageRef,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("20Gi"),
				},
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("1"),
						corev1.ResourceMemory: resource.MustParse("1Gi"),
					},
					Limits: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("4"),
						corev1.ResourceMemory: resource.MustParse("8Gi"),
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: testResizeHomeClaimName,
				PodName:             testResizeWorkspaceName,
				RuntimeImage:        testResizeRunnerImageRef,
			},
		}

		home := &corev1.PersistentVolumeClaim{
			Name:      testResizeHomeClaimName,
			Namespace: testNamespace,
			Labels:    map[string]string{archiveobj.WorkspaceManagedByLabel: workspace.Name},
			Spec: corev1.PersistentVolumeClaimSpec{
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceStorage: resource.MustParse("20Gi"),
					},
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{
				Phase: corev1.ClaimBound,
				Capacity: corev1.ResourceList{
					corev1.ResourceStorage: resource.MustParse("20Gi"),
				},
			},
		}
		require.NoError(t, controllerutil.SetControllerReference(workspace, home, scheme))

		runtimePlatform, err := podspec.Resolve(podspec.Target{OS: corev1.Linux})
		require.NoError(t, err)

		resolved := &workspaceobj.ResolvedWorkspace{
			Runtime:          runtimePlatform,
			Image:            testResizeRunnerImageRef,
			HomeClaimName:    testResizeHomeClaimName,
			ServiceAccount:   workspaceobj.DefaultWorkspaceServiceAccount,
			AutomountSAToken: true,
			RCKubeImage:      testRCKubeImage,
		}
		topology, err := workspaceobj.ComputePlanFingerprint(workspace, resolved)
		require.NoError(t, err)

		pod := &corev1.Pod{
			Name:      testResizeWorkspaceName,
			Namespace: testNamespace,
			UID:       types.UID("pod-uid"),
			Annotations: map[string]string{
				workspaceobj.WorkspacePlanFingerprintAnnotation: topology,
			},
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{
					{
						Name:  workspaceobj.RuntimeContainerName,
						Image: testResizeRunnerImageRef,
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("500m"),
								corev1.ResourceMemory: resource.MustParse("512Mi"),
							},
							Limits: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("2"),
								corev1.ResourceMemory: resource.MustParse("4Gi"),
							},
						},
					},
				},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{
					{
						Type:   corev1.PodReady,
						Status: corev1.ConditionTrue,
					},
					{
						Type:    corev1.PodResizePending,
						Status:  corev1.ConditionTrue,
						Reason:  corev1.PodReasonInfeasible,
						Message: "Node didn't have enough resource: cpu",
					},
				},
				ContainerStatuses: []corev1.ContainerStatus{
					{
						Name:  workspaceobj.RuntimeContainerName,
						Ready: true,
						Resources: &corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("500m"),
								corev1.ResourceMemory: resource.MustParse("512Mi"),
							},
							Limits: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("2"),
								corev1.ResourceMemory: resource.MustParse("4Gi"),
							},
						},
					},
				},
			},
		}
		require.NoError(t, controllerutil.SetControllerReference(workspace, pod, scheme))

		activeExec := &workspacesv1alpha1.WorkspaceExec{
			Name: "exec-1", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
					Name: workspace.Name,
				},
			},
			Status: workspacesv1alpha1.WorkspaceExecStatus{
				Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning,
			},
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			WithStatusSubresource(workspace, pod, home, activeExec).
			WithObjects(workspace, home, pod, activeExec).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.Runtime.RunnerImage = testResizeRunnerImageRef
				cfg.Runtime.RCKubeImage = testRCKubeImage
			}),
		}
		key := types.NamespacedName{Name: workspace.Name, Namespace: workspace.Namespace}

		_, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		require.NoError(t, err)

		updatedPod := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(pod), updatedPod))
		assert.Equal(t, types.UID("pod-uid"), updatedPod.UID, "keep the running Pod alive while resizing")
		assert.Equal(t, resource.MustParse("4"), updatedPod.Spec.Containers[0].Resources.Limits[corev1.ResourceCPU])
		assert.Equal(t, resource.MustParse("8Gi"), updatedPod.Spec.Containers[0].Resources.Limits[corev1.ResourceMemory])

		updatedWorkspace := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(ctx, key, updatedWorkspace))
		require.NotNil(t, updatedWorkspace.Status.AllocatedResources)
		assert.Equal(t, resource.MustParse("2"), updatedWorkspace.Status.AllocatedResources.Limits[corev1.ResourceCPU])
		resizeCond := meta.FindStatusCondition(updatedWorkspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionResourcesResizing)
		require.NotNil(t, resizeCond)
		assert.Equal(t, metav1.ConditionFalse, resizeCond.Status)
		assert.Equal(t, workspacesv1alpha1.ReasonResizeInfeasible, resizeCond.Reason)
	})

	t.Run("resizes the environment editor in place", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newTestScheme(t)

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:       "py-env",
			Namespace:  testNamespace,
			UID:        types.UID("env-uid"),
			Generation: 2,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				OS:    corev1.Linux,
				Image: testResizeRunnerImageRef,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("10Gi"),
				},
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("1"),
						corev1.ResourceMemory: resource.MustParse("1Gi"),
					},
					Limits: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("2"),
						corev1.ResourceMemory: resource.MustParse("4Gi"),
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				ObservedGeneration:     1,
				CurrentRevision:        1,
				CurrentVolumeClaimName: "py-env-current",
				EditorPodName:          "py-env-editor",
			},
		}

		previous := environment.DeepCopy()
		previous.Spec.Resources = corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("500m"),
				corev1.ResourceMemory: resource.MustParse("512Mi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("1"),
				corev1.ResourceMemory: resource.MustParse("2Gi"),
			},
		}
		editor, err := environmentEditorPod(previous, "py-env-draft-1")
		require.NoError(t, err)

		editor.UID = types.UID("editor-uid")
		editor.Status.ContainerStatuses = []corev1.ContainerStatus{
			{
				Name:      workspaceobj.RuntimeContainerName,
				Ready:     true,
				Resources: environment.Spec.Resources.DeepCopy(),
			},
		}
		require.NoError(t, controllerutil.SetControllerReference(environment, editor, scheme))

		claim := environmentVolumeClaim(environment, "py-env-current", "")
		claim.Status.Phase = corev1.ClaimBound
		claim.Status.Capacity = corev1.ResourceList{
			corev1.ResourceStorage: resource.MustParse("10Gi"),
		}
		require.NoError(t, controllerutil.SetControllerReference(environment, claim, scheme))

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, environmentctrl.ReferenceIndexField, func(object client.Object) []string {
				ws, _ := object.(*workspacesv1alpha1.Workspace)
				return environmentctrl.ExtractWorkspaceReferences(ws)
			}).
			WithStatusSubresource(environment, editor, claim).
			WithObjects(environment, editor, claim).
			Build()

		reconciler := &environmentctrl.WorkspaceEnvironmentReconciler{
			Client: kubeClient,
			Scheme: scheme,
			Config: newTestManagerConfigStore(t),
		}
		key := types.NamespacedName{Name: environment.Name, Namespace: environment.Namespace}

		_, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		require.NoError(t, err)

		updatedEditor := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(editor), updatedEditor))
		assert.Equal(t, types.UID("editor-uid"), updatedEditor.UID, "keep the editor Pod alive during in-place resource resize")
		assert.Equal(t, resource.MustParse("2"), updatedEditor.Spec.Containers[0].Resources.Limits[corev1.ResourceCPU])
		assert.Equal(t, resource.MustParse("4Gi"), updatedEditor.Spec.Containers[0].Resources.Limits[corev1.ResourceMemory])

		updatedEnv := new(workspacesv1alpha1.WorkspaceEnvironment)
		require.NoError(t, kubeClient.Get(ctx, key, updatedEnv))
		require.NotNil(t, updatedEnv.Status.AllocatedResources)
		assert.Equal(t, resource.MustParse("2"), updatedEnv.Status.AllocatedResources.Limits[corev1.ResourceCPU])
	})

	t.Run("replaces a Kata Pod", func(t *testing.T) {
		t.Parallel()

		kataClass := testResizeKataRuntimeClass

		buildFixture := func(
			t *testing.T,
			desiredResources corev1.ResourceRequirements,
			podResources corev1.ResourceRequirements,
			extraObjects ...client.Object,
		) (client.Client, *WorkspaceReconciler, *workspacesv1alpha1.Workspace, *corev1.Pod) {
			t.Helper()

			scheme := newTestScheme(t)

			workspace := &workspacesv1alpha1.Workspace{
				Name:       testResizeWorkspaceName,
				Namespace:  testNamespace,
				UID:        types.UID("workspace-uid"),
				Generation: 2,
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					OS:               corev1.Linux,
					DesiredState:     workspacesv1alpha1.WorkspaceDesiredStateRunning,
					Image:            testResizeRunnerImageRef,
					RuntimeClassName: &kataClass,
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("20Gi"),
					},
					Resources: desiredResources,
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: testResizeHomeClaimName,
					PodName:             testResizeWorkspaceName,
					RuntimeImage:        testResizeRunnerImageRef,
				},
			}

			home := &corev1.PersistentVolumeClaim{
				Name:      testResizeHomeClaimName,
				Namespace: testNamespace,
				Labels:    map[string]string{archiveobj.WorkspaceManagedByLabel: workspace.Name},
				Spec: corev1.PersistentVolumeClaimSpec{
					Resources: corev1.VolumeResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceStorage: resource.MustParse("20Gi"),
						},
					},
				},
				Status: corev1.PersistentVolumeClaimStatus{
					Phase: corev1.ClaimBound,
					Capacity: corev1.ResourceList{
						corev1.ResourceStorage: resource.MustParse("20Gi"),
					},
				},
			}
			require.NoError(t, controllerutil.SetControllerReference(workspace, home, scheme))

			runtimePlatform, err := podspec.Resolve(podspec.Target{OS: corev1.Linux})
			require.NoError(t, err)

			resolved := &workspaceobj.ResolvedWorkspace{
				Runtime:          runtimePlatform,
				Image:            testResizeRunnerImageRef,
				HomeClaimName:    testResizeHomeClaimName,
				ServiceAccount:   workspaceobj.DefaultWorkspaceServiceAccount,
				AutomountSAToken: true,
				RCKubeImage:      testRCKubeImage,
			}
			topology, err := workspaceobj.ComputePlanFingerprint(workspace, resolved)
			require.NoError(t, err)

			podRuntime, podDocker := podspec.SplitDockerResources(podResources)
			restartAlways := corev1.ContainerRestartPolicyAlways

			pod := &corev1.Pod{
				Name:      testResizeWorkspaceName,
				Namespace: testNamespace,
				UID:       types.UID("kata-pod-uid"),
				Annotations: map[string]string{
					workspaceobj.WorkspacePlanFingerprintAnnotation: topology,
				},
				Spec: corev1.PodSpec{
					RuntimeClassName: &kataClass,
					InitContainers: []corev1.Container{
						{
							Name:          podspec.DockerContainerName,
							Image:         testResizeDockerImageRef,
							RestartPolicy: &restartAlways,
							Resources:     podDocker,
						},
					},
					Containers: []corev1.Container{
						{
							Name:      workspaceobj.RuntimeContainerName,
							Image:     testResizeRunnerImageRef,
							Resources: podRuntime,
						},
					},
				},
				Status: corev1.PodStatus{
					Phase: corev1.PodRunning,
					Conditions: []corev1.PodCondition{
						{
							Type:   corev1.PodReady,
							Status: corev1.ConditionTrue,
						},
					},
					InitContainerStatuses: []corev1.ContainerStatus{
						{
							Name:      podspec.DockerContainerName,
							Ready:     true,
							Resources: podDocker.DeepCopy(),
						},
					},
					ContainerStatuses: []corev1.ContainerStatus{
						{
							Name:      workspaceobj.RuntimeContainerName,
							Ready:     true,
							Resources: podRuntime.DeepCopy(),
						},
					},
				},
			}
			require.NoError(t, controllerutil.SetControllerReference(workspace, pod, scheme))

			objects := append([]client.Object{workspace, home, pod}, extraObjects...)
			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				WithStatusSubresource(objects...).
				WithObjects(objects...).
				Build()

			reconciler := &WorkspaceReconciler{
				Client:    kubeClient,
				APIReader: kubeClient,
				Scheme:    scheme,
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.Runtime.RunnerImage = testResizeRunnerImageRef
					cfg.Runtime.RCKubeImage = testRCKubeImage
				}),
			}

			return kubeClient, reconciler, workspace, pod
		}

		smallResources := corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("500m"),
				corev1.ResourceMemory: resource.MustParse("1Gi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("2"),
				corev1.ResourceMemory: resource.MustParse("2Gi"),
			},
		}
		largeResources := corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("500m"),
				corev1.ResourceMemory: resource.MustParse("4Gi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("4"),
				corev1.ResourceMemory: resource.MustParse("8Gi"),
			},
		}

		t.Run("ReplacesPodWhenResourcesChange", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			kubeClient, reconciler, workspace, pod := buildFixture(t, largeResources, smallResources)
			key := types.NamespacedName{Name: workspace.Name, Namespace: workspace.Namespace}

			_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			require.NoError(t, err)

			err = kubeClient.Get(ctx, client.ObjectKeyFromObject(pod), new(corev1.Pod))
			assert.True(t, apierrors.IsNotFound(err), "Kata Pod must be deleted and recreated when resources change")

			updatedWorkspace := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kubeClient.Get(ctx, key, updatedWorkspace))

			ready := meta.FindStatusCondition(updatedWorkspace.Status.Conditions, workspacesv1alpha1.ConditionReady)
			require.NotNil(t, ready)
			assert.Equal(t, metav1.ConditionFalse, ready.Status)
			assert.Equal(t, "Replacing", ready.Reason)
			assert.Equal(t, "Workspace runtime Pod resources changed", ready.Message)
		})

		t.Run("KeepsPodWhenResourcesUnchanged", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			kubeClient, reconciler, workspace, pod := buildFixture(t, largeResources, largeResources)
			key := types.NamespacedName{Name: workspace.Name, Namespace: workspace.Namespace}

			_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			require.NoError(t, err)

			existingPod := new(corev1.Pod)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(pod), existingPod))
			assert.Equal(t, types.UID("kata-pod-uid"), existingPod.UID, "Kata Pod must not be replaced when resources already match")
		})

		t.Run("BlocksReplacementWhenExecutionIsActive", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			activeExec := &workspacesv1alpha1.WorkspaceExec{
				Name:      "active-exec",
				Namespace: testNamespace,
				Spec: workspacesv1alpha1.WorkspaceExecSpec{
					TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
						Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
						Name: testResizeWorkspaceName,
					},
				},
				Status: workspacesv1alpha1.WorkspaceExecStatus{
					Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning,
				},
			}

			kubeClient, reconciler, workspace, pod := buildFixture(t, largeResources, smallResources, activeExec)
			key := types.NamespacedName{Name: workspace.Name, Namespace: workspace.Namespace}

			_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			require.NoError(t, err)

			existingPod := new(corev1.Pod)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(pod), existingPod))
			assert.Equal(t, types.UID("kata-pod-uid"), existingPod.UID, "Kata Pod must not be deleted while an execution is active")
			assert.True(t, podresize.InPlaceResourcesEqual(pod.Spec.Containers[0].Resources, existingPod.Spec.Containers[0].Resources), "Kata Pod resources must not be patched in place while replacement is blocked")

			updatedWorkspace := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kubeClient.Get(ctx, key, updatedWorkspace))

			// The healthy Pod stays Ready; the replacement that waits for idle
			// is reported on Outdated.
			ready := meta.FindStatusCondition(updatedWorkspace.Status.Conditions, workspacesv1alpha1.ConditionReady)
			require.NotNil(t, ready)
			assert.Equal(t, metav1.ConditionTrue, ready.Status)

			outdated := meta.FindStatusCondition(updatedWorkspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionOutdated)
			require.NotNil(t, outdated)
			assert.Equal(t, metav1.ConditionTrue, outdated.Status)
			assert.Equal(t, workspacesv1alpha1.WorkspaceReasonPlanChangePending, outdated.Reason)
			assert.Equal(t, "Workspace resources changed; the runtime Pod is replaced when no process is active", outdated.Message)
		})
	})
}

func TestIsPodRebuildRequiredForResourcesChanges(t *testing.T) {
	t.Parallel()

	kataClass := testResizeKataRuntimeClass
	nonKataClass := testResizeNonKataRuntimeClass
	rebuild := runtimedef.ResolveDefault(kataClass)
	inPlace := runtimedef.ResolveDefault("")

	small := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("500m"),
			corev1.ResourceMemory: resource.MustParse("1Gi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("2"),
			corev1.ResourceMemory: resource.MustParse("2Gi"),
		},
	}
	large := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("500m"),
			corev1.ResourceMemory: resource.MustParse("4Gi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("4"),
			corev1.ResourceMemory: resource.MustParse("8Gi"),
		},
	}

	t.Run("resizes in place when the Capabilities support it", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			Spec: corev1.PodSpec{
				RuntimeClassName: &nonKataClass,
				Containers: []corev1.Container{
					{
						Name:      workspaceobj.RuntimeContainerName,
						Resources: small,
					},
				},
			},
		}
		assert.False(t, workspaceobj.IsPodRebuildRequiredForResourcesChanges(pod, large, &inPlace))
	})

	t.Run("does not rebuild a Pod without the runtime container", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			Spec: corev1.PodSpec{
				RuntimeClassName: &kataClass,
			},
		}
		assert.False(t, workspaceobj.IsPodRebuildRequiredForResourcesChanges(pod, large, &rebuild))
	})

	t.Run("rebuilds when the Capabilities need a rebuild and memory changes", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			Spec: corev1.PodSpec{
				RuntimeClassName: &kataClass,
				Containers: []corev1.Container{
					{
						Name:      workspaceobj.RuntimeContainerName,
						Resources: small,
					},
				},
			},
		}
		assert.True(t, workspaceobj.IsPodRebuildRequiredForResourcesChanges(pod, large, &rebuild))
	})

	t.Run("does not rebuild when only non-resizable resources differ", func(t *testing.T) {
		t.Parallel()

		withEphemeral := small.DeepCopy()
		withEphemeral.Limits[corev1.ResourceEphemeralStorage] = resource.MustParse("20Gi")

		pod := &corev1.Pod{
			Spec: corev1.PodSpec{
				RuntimeClassName: &kataClass,
				Containers: []corev1.Container{
					{
						Name:      workspaceobj.RuntimeContainerName,
						Resources: small,
					},
				},
			},
		}
		assert.False(t, workspaceobj.IsPodRebuildRequiredForResourcesChanges(pod, *withEphemeral, &rebuild))
	})
}

func TestRuntimePhase(t *testing.T) {
	t.Parallel()

	newPhase := func(t *testing.T) *RuntimePhase {
		t.Helper()

		archiver, mounter, retries := newPhaseTestCollaborators(t)
		phase, err := NewRuntimePhase()(NewRuntimePhaseParams{Archiver: archiver, HotMounter: mounter, AdmissionRetries: retries})
		require.NoError(t, err)

		return phase
	}

	t.Run("needs every collaborator", func(t *testing.T) {
		t.Parallel()

		archiver, mounter, retries := newPhaseTestCollaborators(t)

		_, err := NewRuntimePhase()(NewRuntimePhaseParams{HotMounter: mounter, AdmissionRetries: retries})
		require.ErrorContains(t, err, "needs Archiver")

		_, err = NewRuntimePhase()(NewRuntimePhaseParams{Archiver: archiver, AdmissionRetries: retries})
		require.ErrorContains(t, err, "needs HotMounter")

		_, err = NewRuntimePhase()(NewRuntimePhaseParams{Archiver: archiver, HotMounter: mounter})
		require.ErrorContains(t, err, "needs AdmissionRetries")
	})

	t.Run("reports a starting runtime without a Pod", func(t *testing.T) {
		t.Parallel()

		observed, err := newPhase(t).Observe(newPhaseTestState(t, newPhaseTestWorkspace()))
		require.NoError(t, err)
		assert.False(t, observed.IsHealthy())
		assert.Equal(t, workspaceobj.ReasonStarting, observed.Reason())
	})

	t.Run("keeps the diagnosis of a terminal runtime while a need blocks it", func(t *testing.T) {
		t.Parallel()

		state := newPhaseTestState(t, newPhaseTestWorkspace())
		state.terminal = &workspaceobj.TerminalRuntimePlan{Message: "Workspace runtime Pod failed"}

		observed := newPhase(t).Blocked(state, metav1.Condition{Type: workspacesv1alpha1.WorkspaceConditionDependenciesReady, Reason: "SecretNotFound"})
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonRuntimeTerminal, observed.Reason())
		assert.Equal(t, "Workspace runtime Pod failed", observed.Message())
	})
}

func TestRuntimeRecovery(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE: a terminal owned runtime is never Ready, but the original
	// controller treats all non-ready Pods as still starting and keeps their UID.
	// A bound execution must also become Lost without ever starting on a new UID.
	t.Run("recovers a terminal runtime", func(t *testing.T) {
		t.Parallel()

		for _, phase := range []corev1.PodPhase{corev1.PodFailed, corev1.PodSucceeded} {
			for _, active := range []bool{false, true} {
				name := string(phase) + "/idle"
				if active {
					name = string(phase) + "/active"
				}

				t.Run(name, func(t *testing.T) {
					t.Parallel()

					fixture := newRuntimeRecoveryFixture(t)
					ctx, kubeClient, wsObj, pod := fixture.ctx, fixture.client, fixture.workspace, fixture.pod
					key := client.ObjectKeyFromObject(wsObj)
					pod.Status.Phase = phase
					pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: workspaceobj.RuntimeContainerName, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Completed", ExitCode: 0}}}}
					require.NoError(t, kubeClient.Status().Update(ctx, pod))

					if active {
						process := &workspacesv1alpha1.WorkspaceExec{
							Name: "bound-execution", Namespace: wsObj.Namespace, UID: "exec-uid",
							Spec:   workspacesv1alpha1.WorkspaceExecSpec{TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: wsObj.Name}, Command: []string{"cat"}},
							Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning, RuntimePodName: pod.Name, RuntimePodUID: string(pod.UID)},
						}
						require.NoError(t, kubeClient.Create(ctx, process))
					}

					fixture.reconcile(t)

					condition := meta.FindStatusCondition(wsObj.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
					require.NotNil(t, condition)

					require.Equal(t, workspacesv1alpha1.WorkspaceReasonRuntimeTerminal, condition.Reason, "terminal runtime must leave Starting")
					require.Equal(t, metav1.ConditionFalse, condition.Status)
					runtimeReady := meta.FindStatusCondition(wsObj.Status.Conditions, workspacesv1alpha1.WorkspaceConditionRuntimeReady)
					require.NotNil(t, runtimeReady)
					require.Equal(t, metav1.ConditionFalse, runtimeReady.Status)
					require.Equal(t, workspacesv1alpha1.WorkspaceReasonRuntimeTerminal, runtimeReady.Reason)
					require.Contains(t, runtimeReady.Message, "phase="+string(phase), "RuntimeReady carries the actual exit diagnosis")
					require.Contains(t, condition.Message, "exitCode=0")

					if active {
						fixture.restart()
						fixture.reconcile(t)
						require.NoError(t, kubeClient.Get(ctx, key, new(corev1.Pod)), "wait for bound executions before deleting")

						processRuntime := &recordingProcessRuntime{}
						execReconciler := &execctrl.WorkspaceExecReconciler{Client: kubeClient, APIReader: kubeClient, Runtime: processRuntime}

						execKey := client.ObjectKey{Namespace: wsObj.Namespace, Name: "bound-execution"}
						for range 2 {
							_, err := execReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: execKey})
							require.NoError(t, err)
						}

						execution := new(workspacesv1alpha1.WorkspaceExec)
						require.NoError(t, kubeClient.Get(ctx, execKey, execution))
						require.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseLost, execution.Status.Phase)
						require.Nil(t, execution.Status.ExitCode, "runtime exit is not the execution exit code")
						fixture.reconcile(t)
						require.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, key, new(corev1.Pod))))
						fixture.reconcile(t)
						replacement := fixture.setPodReady(t, "replacement")
						fixture.reconcile(t)

						_, err := execReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: execKey})
						require.NoError(t, err)
						require.Empty(t, processRuntime.startedRequest.ID, "Lost execution never reruns on a replacement")
						require.NotEqual(t, pod.UID, replacement.UID)
					} else {
						require.NoError(t, kubeClient.Get(ctx, key, new(corev1.Pod)), "record the exit before deleting the runtime")
						// The status write starts the next pass, which deletes the
						// runtime whose exit is now recorded.
						fixture.reconcile(t)
						require.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, key, new(corev1.Pod))), "delete terminal runtime after recording its exit")
						fixture.reconcile(t)
						require.NoError(t, kubeClient.Get(ctx, key, new(corev1.Pod)), "recreate compute using retained home")
					}
				})
			}
		}
	})

	t.Run("waits for mount cleanup and Pod deletion", func(t *testing.T) {
		t.Parallel()

		const recoveryMountName = "recovery-code"

		fixture := newRuntimeRecoveryFixture(t)
		fixture.pod.Spec.NodeName = "old-node"
		fixture.pod.Finalizers = []string{"test/retain-until-unmounted"}
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.pod))
		fixture.pod.Status.Phase = corev1.PodFailed
		require.NoError(t, fixture.client.Status().Update(fixture.ctx, fixture.pod))
		worktree := fixture.admitWriter(t, "old-worktree")
		helper, err := workspaceobj.HotMountHelperPod(fixture.workspace, fixture.pod, workspaceobj.HotWorktreeMount{Name: recoveryMountName, Worktree: "old-worktree", Path: recoveryMountName, ClaimName: "old-pvc"}, testRunnerImage)
		require.NoError(t, err)

		helper.OwnerReferences = []metav1.OwnerReference{{UID: fixture.workspace.UID, Controller: new(true)}}
		helper.Status.Phase = corev1.PodFailed
		require.NoError(t, fixture.client.Create(fixture.ctx, helper))
		fixture.reconcile(t)

		cleaner := new(corev1.Pod)
		cleanerKey := client.ObjectKey{Namespace: helper.Namespace, Name: helper.Name + "-clean"}
		require.NoError(t, fixture.client.Get(fixture.ctx, cleanerKey, cleaner))
		require.Equal(t, "old-node", cleaner.Spec.NodeName)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), fixture.pod), "keep old runtime while failed mount cleanup is incomplete")
		require.True(t, fixture.pod.DeletionTimestamp.IsZero())
		require.True(t, fixture.holdsWriter(t, worktree))

		cleaner.Status.Phase = corev1.PodSucceeded
		require.NoError(t, fixture.client.Status().Update(fixture.ctx, cleaner))
		// First remove the helper, then its cleanup Pod, then request runtime deletion.
		for range 3 {
			fixture.restart()
			fixture.reconcile(t)
		}

		require.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(helper), new(corev1.Pod))))
		require.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, cleanerKey, new(corev1.Pod))))
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), fixture.pod))
		require.False(t, fixture.pod.DeletionTimestamp.IsZero())
		fixture.reconcile(t)
		require.True(t, fixture.holdsWriter(t, worktree), "terminating runtime still holds its writer")
		fixture.pod.Finalizers = nil
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.pod))
		fixture.restart()
		fixture.reconcile(t)
		require.False(t, fixture.holdsWriter(t, worktree), "only release after runtime and helper absence")

		replacement := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), replacement))
		require.NotEqual(t, fixture.pod.UID, replacement.UID)
	})

	t.Run("keeps the writer of an absent runtime until its orphan mount is gone", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		worktree := fixture.admitWriter(t, "orphan-worktree")
		helper := &corev1.Pod{
			Name: "orphan-helper", Namespace: fixture.workspace.Namespace,
			Labels:          map[string]string{archiveobj.WorkspaceManagedByLabel: fixture.workspace.Name, workspaceobj.HotMountHelperLabel: workspaceobj.HotMountLabelValue},
			OwnerReferences: []metav1.OwnerReference{{UID: fixture.workspace.UID, Controller: new(true)}},
			Finalizers:      []string{"test/hold-mount"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}
		require.NoError(t, fixture.client.Create(fixture.ctx, helper))
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.pod))
		fixture.reconcile(t)
		require.True(t, fixture.holdsWriter(t, worktree))
		require.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), new(corev1.Pod))), "do not create a runtime with stale mounts")
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(helper), helper))
		helper.Finalizers = nil
		require.NoError(t, fixture.client.Update(fixture.ctx, helper))
		fixture.reconcile(t)
		require.False(t, fixture.holdsWriter(t, worktree))
	})

	t.Run("runs before unavailable dependencies are reported", func(t *testing.T) {
		t.Parallel()

		const missingMount = "missing"

		fixture := newRuntimeRecoveryFixture(t)
		fixture.pod.Status.Phase = corev1.PodSucceeded
		require.NoError(t, fixture.client.Status().Update(fixture.ctx, fixture.pod))
		fixture.workspace.Spec.Mounts = []workspacesv1alpha1.WorkspaceMount{{Name: missingMount, Path: missingMount, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: "missing-worktree"}}}
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))
		fixture.reconcile(t)
		require.Equal(t, workspacesv1alpha1.WorkspaceReasonRuntimeTerminal, meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady).Reason)
		require.Contains(t, meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionRuntimeReady).Message, "phase=Succeeded")
		fixture.reconcile(t)
		require.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), new(corev1.Pod))))
		fixture.reconcile(t)
		require.Equal(t, "WorktreeNotFound", meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady).Reason)
	})

	t.Run("reads mount absence from the API", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		helper := &corev1.Pod{
			Name: "lagging-helper", Namespace: fixture.workspace.Namespace,
			Labels:          map[string]string{archiveobj.WorkspaceManagedByLabel: fixture.workspace.Name, workspaceobj.HotMountHelperLabel: workspaceobj.HotMountLabelValue},
			OwnerReferences: []metav1.OwnerReference{{UID: fixture.workspace.UID, Controller: new(true)}},
			Finalizers:      []string{"test/mounted"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}
		require.NoError(t, fixture.client.Create(fixture.ctx, helper))
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.pod))
		fixture.reconciler = withClients(fixture.reconciler, &podListLagClient{Client: fixture.client}, fixture.client)
		fixture.reconcile(t)
		require.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), new(corev1.Pod))), "cache absence cannot admit a runtime over an old mount")
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(helper), helper))
		require.False(t, helper.DeletionTimestamp.IsZero(), "cleanup uses the API reader's helper observation")
	})

	t.Run("is not blocked by a queued execution", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		queued := &workspacesv1alpha1.WorkspaceExec{
			Name: "unbound", Namespace: fixture.workspace.Namespace,
			Spec:   workspacesv1alpha1.WorkspaceExecSpec{TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: fixture.workspace.Name}},
			Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhasePending},
		}
		require.NoError(t, fixture.client.Create(fixture.ctx, queued))
		fixture.pod.Status.Phase = corev1.PodFailed
		require.NoError(t, fixture.client.Status().Update(fixture.ctx, fixture.pod))
		fixture.reconcile(t)
		fixture.reconcile(t)
		require.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), new(corev1.Pod))))
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(queued), queued))
		require.Equal(t, workspacesv1alpha1.WorkspaceExecPhasePending, queued.Status.Phase)
	})

	// ROOT CAUSE:
	// A controller can stop between recording a terminal exit and deleting its Pod.
	// Re-observing API objects must finish recovery without a persistent retry policy.
	t.Run("resumes after a failed write", func(t *testing.T) {
		t.Parallel()

		for _, stage := range []string{stageStatus, "delete"} {
			t.Run(stage, func(t *testing.T) {
				t.Parallel()

				fixture := newRuntimeRecoveryFixture(t)
				fixture.pod.Status.Phase = corev1.PodFailed
				require.NoError(t, fixture.client.Status().Update(fixture.ctx, fixture.pod))

				interrupted := errors.New("controller interrupted")

				faults := interceptor.Funcs{}
				if stage == stageStatus {
					faults.SubResourcePatch = func(context.Context, client.Client, string, client.Object, client.Patch, ...client.SubResourcePatchOption) error {
						return interrupted
					}
				} else {
					faults.Delete = func(ctx context.Context, c client.WithWatch, _ client.Object, _ ...client.DeleteOption) error {
						current := new(workspacesv1alpha1.Workspace)
						require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(fixture.workspace), current))
						require.Equal(t, workspacesv1alpha1.WorkspaceReasonRuntimeTerminal, meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionRuntimeReady).Reason, "persist exit before requesting deletion")

						return interrupted
					}
				}

				if stage == "delete" {
					// The first pass records the exit; the delete comes in the
					// pass its status write starts.
					fixture.reconcile(t)
				}

				fixture.reconciler = withClients(fixture.reconciler, interceptor.NewClient(fixture.client, faults), fixture.reconciler.APIReader)
				_, err := fixture.reconciler.Reconcile(fixture.ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(fixture.workspace)})
				require.ErrorIs(t, err, interrupted)
				require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), new(corev1.Pod)), "failed write cannot bypass ordering")

				fixture.restart()
				fixture.reconcile(t)

				if stage == stageStatus {
					fixture.reconcile(t)
				}

				require.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), new(corev1.Pod))))
				fixture.restart()
				fixture.reconcile(t)
				fixture.setPodReady(t, "recovered-runtime")
				fixture.reconcile(t)
				require.True(t, meta.IsStatusConditionTrue(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady))
				require.True(t, meta.IsStatusConditionTrue(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionRuntimeReady))
			})
		}
	})

	// ROOT CAUSE:
	//
	// Suspension, finalization, replacement and writer loss checked one Pod
	// but issued a name-only DELETE. Reusing that name before the API handled
	// DELETE could destroy the new runtime. A UID conflict must end this pass
	// before publishing the old Pod's deletion or releasing its reservations.
	t.Run("deletes the runtime Pod", func(t *testing.T) {
		t.Parallel()

		const (
			loseWriter  = "lose writer"
			mountedTree = "mounted-tree"
		)

		for _, action := range []string{actionSuspend, "finalize", "replace", loseWriter} {
			t.Run(action, func(t *testing.T) {
				t.Parallel()

				fixture := newRuntimeRecoveryFixture(t)
				ctx, c, ws, pod := fixture.ctx, fixture.client, fixture.workspace, fixture.pod
				key := client.ObjectKeyFromObject(ws)

				fixture.replacePodBeforeDelete(t)

				switch action {
				case actionSuspend:
					ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
					require.NoError(t, c.Update(ctx, ws))
				case "finalize":
					require.NoError(t, c.Delete(ctx, ws))
				case "replace":
					pod.Annotations[workspaceobj.WorkspacePlanFingerprintAnnotation] = "obsolete"
					require.NoError(t, c.Update(ctx, pod))
				case loseWriter:
					tree := &repositoriesv1alpha1.Worktree{
						Name:      mountedTree,
						Namespace: ws.Namespace,
						UID:       "mounted-tree-uid",
					}
					tree.Status.VolumeClaimName = "mounted-volume"
					require.NoError(t, c.Create(ctx, tree))

					other := &workspacesv1alpha1.Workspace{
						Name:      "other-writer",
						Namespace: ws.Namespace,
						UID:       "other-writer-uid",
					}
					require.NoError(t, c.Create(ctx, other))

					access := worktreeobj.MountAccess{Client: fixture.reconciler.Client, Reader: fixture.reconciler.APIReader}
					res, admitErr := access.Admit(ctx, tree, other, worktreeobj.WorkspaceHolder(other, worktreeobj.Write))
					require.NoError(t, admitErr)
					require.True(t, res.Admitted)

					pod.Spec.Volumes = append(pod.Spec.Volumes, corev1.Volume{
						Name:                  mountedTree,
						PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: tree.Status.VolumeClaimName},
					})
					require.NoError(t, c.Update(ctx, pod))
				}

				var err error
				if action == loseWriter {
					fixture.reconciler.ensureCollaborators()

					resolved := &workspaceobj.ResolvedWorkspace{
						WriteClaims: []workspaceobj.WorkspaceWriteClaim{{Worktree: mountedTree}},
					}
					err = (&workspace.Workspace{Raw: ws, Plan: resolved, Pod: pod}).EnforceRunningWriteClaims(ctx, fixture.reconciler.kube().Client(), fixture.reconciler.kube().LiveReader(), pod.Annotations[workspaceobj.WorkspacePlanFingerprintAnnotation], fixture.reconciler.hotMounter, newTestChildAccess(t, fixture.reconciler, ws))
				} else {
					_, err = fixture.reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				}

				require.True(t, apierrors.IsConflict(err), "expected a UID conflict, got %v", err)

				current := new(corev1.Pod)
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(pod), current))
				require.Equal(t, types.UID("concurrent-replacement"), current.UID)

				observed := new(workspacesv1alpha1.Workspace)
				require.NoError(t, c.Get(ctx, key, observed))
				require.Contains(t, observed.Finalizers, workspaceFinalizer)

				want := ws.Status.DeepCopy()
				if action == actionSuspend {
					// Suspended reports Stopping from the requested state alone,
					// before the pass deletes anything; nothing else may move.
					for _, status := range []*workspacesv1alpha1.WorkspaceStatus{want, &observed.Status} {
						meta.RemoveStatusCondition(&status.Conditions, workspacesv1alpha1.WorkspaceConditionSuspended)
						meta.RemoveStatusCondition(&status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
					}
				}

				require.Equal(t, *want, observed.Status)
			})
		}
	})

	t.Run("fences the replacement UID on delete", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		fixture.pod.Status.Phase = corev1.PodFailed
		require.NoError(t, fixture.client.Status().Update(fixture.ctx, fixture.pod))
		// The first pass records the terminal diagnosis; the next deletes.
		fixture.reconcile(t)
		fixture.replacePodBeforeDelete(t)
		_, err := fixture.reconciler.Reconcile(fixture.ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(fixture.workspace)})
		require.True(t, apierrors.IsConflict(err))
		fixture.restart()
		fixture.reconcile(t)

		replacement := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), replacement))
		require.Equal(t, types.UID("concurrent-replacement"), replacement.UID)
		require.True(t, meta.IsStatusConditionTrue(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady))
	})
}

// admitWriter records this Workspace as the writer of a new Ready Worktree.
func (fixture *runtimeRecoveryFixture) admitWriter(t *testing.T, name string) *repositoriesv1alpha1.Worktree {
	t.Helper()

	worktree := &repositoriesv1alpha1.Worktree{Name: name, Namespace: fixture.workspace.Namespace, UID: types.UID(name + "-uid")}
	require.NoError(t, fixture.client.Create(fixture.ctx, worktree))
	err := workspace.AdmitWorktreeMounts(fixture.ctx, fixture.reconciler.kube().Client(), fixture.reconciler.kube().LiveReader(), fixture.workspace, []*repositoriesv1alpha1.Worktree{worktree}, map[string]holdset.Mode{name: worktreeobj.Write})
	require.NoError(t, err)

	return worktree
}

func (fixture *runtimeRecoveryFixture) holdsWriter(t *testing.T, worktree *repositoriesv1alpha1.Worktree) bool {
	t.Helper()

	current := new(repositoriesv1alpha1.Worktree)
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(worktree), current))
	state, err := worktreeobj.Decode(current)
	require.NoError(t, err)

	holder, found := state.Find(worktreeobj.WorkspaceHolder(fixture.workspace, worktreeobj.Write).Key())

	return found && holder.Mode == worktreeobj.Write
}

// podListLagClient simulates an informer that has not observed helper Pods yet.
type podListLagClient struct{ client.Client }

func (cached *podListLagClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if pods, ok := list.(*corev1.PodList); ok {
		pods.Items = nil
		return nil
	}

	return cached.Client.List(ctx, list, opts...)
}

func (fixture *runtimeRecoveryFixture) replacePodBeforeDelete(t *testing.T) {
	t.Helper()

	fixture.reconciler = withClients(fixture.reconciler, interceptor.NewClient(fixture.client, interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			options := (&client.DeleteOptions{}).ApplyOptions(opts)
			require.NotNil(t, options.Preconditions)
			require.NotNil(t, options.Preconditions.UID)
			require.Equal(t, fixture.pod.UID, *options.Preconditions.UID)
			require.NoError(t, c.Delete(ctx, obj))

			replacement := fixture.pod.DeepCopy()
			replacement.ResourceVersion, replacement.UID = "", "concurrent-replacement"
			replacement.Status = corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}
			require.NoError(t, c.Create(ctx, replacement))
			// NOTICE:
			// Simulate API server UID fencing after replacement between read and delete.
			// The fake client only checks ResourceVersion preconditions.
			// Source: controller-runtime v0.25.3, pkg/client/fake/client.go:722.
			// Remove this emulation when fake Delete enforces UID preconditions.
			return apierrors.NewConflict(corev1.Resource("pods"), obj.GetName(), errors.New("UID precondition failed"))
		},
	}), fixture.reconciler.APIReader)
}

func TestRecoverTerminalRuntimePhase(t *testing.T) {
	t.Parallel()

	t.Run("needs a hot mounter", func(t *testing.T) {
		t.Parallel()

		_, err := NewRecoverTerminalRuntimePhase()(NewRecoverTerminalRuntimePhaseParams{})
		require.ErrorContains(t, err, "needs HotMounter")
	})

	t.Run("does nothing without a runtime Pod", func(t *testing.T) {
		t.Parallel()

		_, mounter, _ := newPhaseTestCollaborators(t)
		phase, err := NewRecoverTerminalRuntimePhase()(NewRecoverTerminalRuntimePhaseParams{HotMounter: mounter})
		require.NoError(t, err)

		state := newPhaseTestState(t, newPhaseTestWorkspace())

		observed, err := phase.Act(state)
		require.NoError(t, err)
		assert.True(t, observed.IsZero())
		assert.Nil(t, state.terminal, "no diagnosis without a terminal Pod")
	})
}
