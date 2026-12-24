package workspacectrl

import (
	"context"
	"strings"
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
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	execctrl "github.com/nekomeowww/rc/internal/controllers/workspaces/exec"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/lifecycle"
	"github.com/nekomeowww/rc/internal/managerconfig"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/internal/version"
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

	t.Run("changes the topology hash", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{}
		resolved := &workspaceobj.ResolvedWorkspace{Runtime: testRCPlatform(t), Image: testRunnerImage}

		baseHash, err := workspaceobj.ComputeTopologyHash(ws, resolved)
		require.NoError(t, err)
		// An empty directory keeps the hash of a runtime without LXCFS, so it
		// does not replace existing runtime Pods.
		assert.Equal(t, testLinuxTopologyHash, baseHash)

		resolved.LXCFSDir = testLXCFSDir
		lxcfsHash, err := workspaceobj.ComputeTopologyHash(ws, resolved)
		require.NoError(t, err)
		assert.NotEqual(t, baseHash, lxcfsHash, "enabling LXCFS changes the Pod volumes and the topology")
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

		err := (&workspace.Workspace{Raw: ws, Plan: resolved}).ResolveDependencies(newTestSession(context.Background(), reconciler))
		rej, ok := asRejection(err)
		require.True(t, ok)
		assert.NotEqual(t, "ReservedMountName", rej.Reason, "allow the name while LXCFS is disabled")

		resolved.LXCFSDir = testLXCFSDir
		err = (&workspace.Workspace{Raw: ws, Plan: resolved}).ResolveDependencies(newTestSession(context.Background(), reconciler))
		rej, ok = asRejection(err)
		require.True(t, ok)
		assert.Equal(t, "ReservedMountName", rej.Reason, "reject a mount name that collides with an LXCFS volume")
	})
}

const (
	testLinuxImage        = "example/linux"
	testWindowsExecutable = "rc-kube.exe"
	testWindowsEndpoint   = `\\.\pipe\rc-kube`
	testWindowsMount      = "code"
)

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
		assertions.Equal([]string{testWindowsExecutable, "serve", "--socket", testWindowsEndpoint, "--state-dir", `C:\home\agent\.rc\processes`, "--transcript-scope", "workspace/workspace-uid", "--initialize-actions"}, container.Args[:9])
		actions, err := lifecycle.Decode(container.Args[9])
		requirements.NoError(err)
		assertions.Equal([]lifecycle.Action{action}, actions)
		assertions.Nil(container.SecurityContext)
		assertions.Equal([]string{testWindowsExecutable, "health", "--socket", testWindowsEndpoint}, container.ReadinessProbe.Exec.Command)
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
		platform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Windows})
		require.NoError(t, err)

		ws := &workspacesv1alpha1.Workspace{Namespace: testNamespace, Spec: workspacesv1alpha1.WorkspaceSpec{OS: corev1.Windows, Mounts: []workspacesv1alpha1.WorkspaceMount{{Name: testWindowsMount, Path: testWindowsMount, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: "feature"}}}}}
		winCfg := resolveTestWorkspaceConfig(t, reconciler, context.Background(), ws)
		resolved := &workspaceobj.ResolvedWorkspace{Runtime: platform, ManagerConfig: winCfg}
		err = (&workspace.Workspace{Raw: ws, Plan: resolved}).ResolveDependencies(newTestSession(context.Background(), reconciler))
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
		err = (&workspace.Workspace{Raw: ws, Plan: resolved}).ResolveDependencies(newTestSession(context.Background(), reconciler))
		require.NoError(t, err)
		assert.Empty(t, resolved.WriteClaims)

		for _, mount := range resolved.VolumeMounts {
			assert.True(t, mount.ReadOnly, "the hidden metadata mount must also remain read-only")
		}

		for _, invalidPath := range []string{`..\escape`, `C:\escape`, "../escape"} {
			ws.Spec.Mounts[0].Path = invalidPath
			err = (&workspace.Workspace{Raw: ws, Plan: &workspaceobj.ResolvedWorkspace{Runtime: platform, ManagerConfig: winCfg}}).ResolveDependencies(newTestSession(context.Background(), reconciler))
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
		platform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Windows})
		require.NoError(t, err)

		ws := &workspacesv1alpha1.Workspace{Name: string(corev1.Windows), Namespace: testNamespace, Spec: workspacesv1alpha1.WorkspaceSpec{OS: corev1.Windows, Mounts: []workspacesv1alpha1.WorkspaceMount{{Name: testWindowsMount, Path: testWindowsMount, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name}}}}}
		winCfg := resolveTestWorkspaceConfig(t, reconciler, context.Background(), ws)
		resolved := &workspaceobj.ResolvedWorkspace{Runtime: platform, Image: "custom/windows", ManagerConfig: winCfg}
		err = (&workspace.Workspace{Raw: ws, Plan: resolved}).ResolveDependencies(newTestSession(context.Background(), reconciler))
		require.NoError(t, err)
		require.Len(t, resolved.Initializers, 1)
		assert.Equal(t, "custom/windows", resolved.Initializers[0].Image)
		assert.Empty(t, resolved.Initializers[0].Action.Command)
		assert.Contains(t, resolved.Initializers[0].Action.Script, "$LASTEXITCODE")
		assert.Equal(t, `C:\workspace\code`, resolved.Initializers[0].Action.WorkingDirectory)
		_, err = workspaceobj.BuildRuntimePod(ws, resolved)
		require.NoError(t, err, "a custom Windows image must not require a Linux initializer image")

		ws.Spec.Mounts[0].ReadOnly = true
		err = (&workspace.Workspace{Raw: ws, Plan: &workspaceobj.ResolvedWorkspace{Runtime: platform, ManagerConfig: winCfg}}).ResolveDependencies(newTestSession(context.Background(), reconciler))
		rej, ok := asRejection(err)
		require.True(t, ok)
		assert.Equal(t, "WorktreeNotReady", rej.Reason)
		assert.Zero(t, rej.RequeueAfter, "the Worktree watch starts the next pass")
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
		platform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Windows})
		require.NoError(t, err)

		target := &execctrl.Target{Platform: platform, Runtime: processruntime.Target{Executable: testWindowsExecutable, Endpoint: testWindowsEndpoint}, DefaultDirectory: rcplatform.WorkspaceDirectory}
		request, err := execctrl.BuildStartRequest(context.Background(), process, target)
		require.NoError(t, err)
		assert.Empty(t, request.WorkingDirectory)
		assert.Equal(t, processruntime.DefaultDirectoryWorkspace, request.DefaultDirectory)
	})
}

func TestRuntimeOSValidationAndDefaultImage(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	scheme := newTestScheme(t)
	kube := fake.NewClientBuilder().WithScheme(scheme).Build()
	reconciler := &WorkspaceReconciler{
		Client:    kube,
		APIReader: kube,
		Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
			cfg.Runtime.RunnerImage = testLinuxImage
			cfg.Runtime.WindowsRunnerImage = "example/windows"
		}),
	}
	ws := &workspacesv1alpha1.Workspace{Spec: workspacesv1alpha1.WorkspaceSpec{OS: corev1.Windows, Storage: &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")}}}
	resolved, err := resolveWorkspaceBase(context.Background(), reconciler, ws)
	requirements.NoError(err)
	assert.Equal(t, "example/windows", resolved.Image)

	ws.Spec.NodeSelector = map[string]string{corev1.LabelOSStable: "linux"}
	_, err = resolveWorkspaceBase(context.Background(), reconciler, ws)
	rej, ok := asRejection(err)
	requirements.True(ok)
	assert.Equal(t, "OSPlacementConflict", rej.Reason)

	ws.Spec.NodeSelector = nil
	ws.Spec.Mounts = []workspacesv1alpha1.WorkspaceMount{{Name: "source", Path: "source"}}
	_, err = resolveWorkspaceBase(context.Background(), reconciler, ws)
	requirements.NoError(err, "Windows mounts are resolved against their source PVCs")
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
		Spec: workspacesv1alpha1.WorkspaceSpec{OS: rcplatform.Darwin},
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
				rcplatform.VirtualKubeletProviderKey: rcplatform.HyperVVirtualKubeletProvider,
			},
			Tolerations: []corev1.Toleration{
				{
					Key:      rcplatform.VirtualKubeletProviderKey,
					Value:    rcplatform.HyperVVirtualKubeletProvider,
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

const (
	// testLinuxTopologyHash is the topology hash of a minimal Linux runtime
	// that runs the injected rc-kube.
	testLinuxTopologyHash = "f816a5923eb4dc023db2c9887a5e065fb11cc57ecb2eb29a59a44540c5297008"
	// testImageRCKubeTopologyHash is the hash of the same runtime when it ran
	// the rc-kube of its image.
	testImageRCKubeTopologyHash = "965105d34b7fc53be3e718b27fe1284cdbc1097ae9a87b9d8edca936d5241004"
)

func TestRCKubeInjection(t *testing.T) {
	t.Parallel()

	t.Run("changes the topology hash", func(t *testing.T) {
		t.Parallel()

		for _, test := range []struct {
			name string
			os   corev1.OSName
			hash string
		}{
			{
				name: "LinuxMovesToTheInjectedRCKubeOnce",
				os:   corev1.Linux,
				hash: testLinuxTopologyHash,
			},
			{
				name: "WindowsIsUnchanged",
				os:   corev1.Windows,
				hash: "5a31319d94b56870d6257c8024469736996bc43f9e696acca959a46a7abfa61b",
			},
			{
				name: "DarwinIsUnchanged",
				os:   rcplatform.Darwin,
				hash: "e94864668b1789240ba822b3113994947a909c42ba790c7d830ff9beaca7f845",
			},
		} {
			t.Run(test.name, func(t *testing.T) {
				t.Parallel()

				platform, err := rcplatform.Resolve(rcplatform.Target{OS: test.os})
				require.NoError(t, err)

				ws := &workspacesv1alpha1.Workspace{}
				resolved := &workspaceobj.ResolvedWorkspace{Runtime: platform, Image: testRunnerImage}

				hash, err := workspaceobj.ComputeTopologyHash(ws, resolved)
				require.NoError(t, err)
				assert.Equal(t, test.hash, hash)

				if test.os == corev1.Linux {
					assert.NotEqual(t, testImageRCKubeTopologyHash, hash, "replace a runtime that runs the rc-kube of its image")
				}

				resolved.RCKubeImage = "registry.example.com/rc/rc-kube:9.9.9"
				changed, err := workspaceobj.ComputeTopologyHash(ws, resolved)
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
		assert.Equal(t, rcplatform.RCKubeExecutable, pod.Spec.Containers[0].Command[0])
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
			if volume.Name != rcplatform.DevicesVolumeName {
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
				rcplatform.VirtualKubeletProviderKey: rcplatform.HyperVVirtualKubeletProvider,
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
