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

package workspaces

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/rckube"
	"github.com/nekomeowww/rc/internal/rcplatform"
)

const (
	testSetupDigestA = "registry.example.com/setups/py312@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	testSetupDigestB = "registry.example.com/setups/cuda@sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	testSetupDigestC = "registry.example.com/setups/py312@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

func newSetupTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))

	return scheme
}

func makeReadyWorkspaceSetup(name, image string, revision int64, platform workspacesv1alpha1.WorkspaceSetupPlatform, activation *workspacesv1alpha1.WorkspaceSetupActivation) *workspacesv1alpha1.WorkspaceSetup {
	return &workspacesv1alpha1.WorkspaceSetup{
		ObjectMeta: metav1.ObjectMeta{
			Name:       name,
			Namespace:  testNamespace,
			Generation: 1,
		},
		Spec: workspacesv1alpha1.WorkspaceSetupSpec{
			Image:      image,
			Revision:   revision,
			Platform:   platform,
			Activation: activation,
		},
		Status: workspacesv1alpha1.WorkspaceSetupStatus{
			ObservedGeneration: 1,
			ResolvedRevision:   revision,
			ResolvedImage:      image,
			ResolvedMountPath:  workspacesv1alpha1.DefaultWorkspaceSetupMountPath(name),
			Conditions: []metav1.Condition{
				{
					Type:               workspacesv1alpha1.WorkspaceSetupConditionReady,
					Status:             metav1.ConditionTrue,
					ObservedGeneration: 1,
					Reason:             reasonSetupReady,
					Message:            "ready",
				},
			},
		},
	}
}

func TestWorkspaceSetupReconcilerValidation(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	scheme := newSetupTestScheme(t)

	validSetup := &workspacesv1alpha1.WorkspaceSetup{
		ObjectMeta: metav1.ObjectMeta{
			Name:       testSetupName,
			Namespace:  testNamespace,
			Generation: 2,
		},
		Spec: workspacesv1alpha1.WorkspaceSetupSpec{
			Image:    testSetupDigestA,
			Revision: 3,
			Platform: workspacesv1alpha1.WorkspaceSetupPlatform{
				OS:   corev1.Linux,
				Arch: testSetupArch,
				Libc: testSetupLibc,
			},
			SubPath: "opt/py312",
			Activation: &workspacesv1alpha1.WorkspaceSetupActivation{
				PathPrepend:   []string{testSetupBinPath},
				Env:           map[string]string{"VIRTUAL_ENV": testSetupMountPath},
				JupyterPath:   "/opt/rc/setups/py312/share/jupyter",
				ShellHookPath: testSetupShellHookPath,
			},
		},
	}
	invalidImageSetup := &workspacesv1alpha1.WorkspaceSetup{
		ObjectMeta: metav1.ObjectMeta{
			Name:       testBadImageSetupName,
			Namespace:  testNamespace,
			Generation: 1,
		},
		Spec: workspacesv1alpha1.WorkspaceSetupSpec{
			Image: "registry.example.com/setups/py312:latest",
		},
	}
	invalidSubPathSetup := &workspacesv1alpha1.WorkspaceSetup{
		ObjectMeta: metav1.ObjectMeta{
			Name:       testBadSubPathSetupName,
			Namespace:  testNamespace,
			Generation: 1,
		},
		Spec: workspacesv1alpha1.WorkspaceSetupSpec{
			Image:   testSetupDigestA,
			SubPath: "../escape",
		},
	}

	kubeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&workspacesv1alpha1.WorkspaceSetup{}).
		WithObjects(validSetup, invalidImageSetup, invalidSubPathSetup).
		Build()

	reconciler := &WorkspaceSetupReconciler{
		Client: kubeClient,
		Scheme: scheme,
	}

	_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: testSetupName, Namespace: testNamespace}})
	require.NoError(t, err)
	gotValid := new(workspacesv1alpha1.WorkspaceSetup)
	require.NoError(t, kubeClient.Get(ctx, types.NamespacedName{Name: testSetupName, Namespace: testNamespace}, gotValid))
	assert.True(t, meta.IsStatusConditionTrue(gotValid.Status.Conditions, workspacesv1alpha1.WorkspaceSetupConditionReady))
	assert.Equal(t, int64(3), gotValid.Status.ResolvedRevision)
	assert.Equal(t, testSetupDigestA, gotValid.Status.ResolvedImage)
	assert.Equal(t, testSetupMountPath, gotValid.Status.ResolvedMountPath)

	_, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: testBadImageSetupName, Namespace: testNamespace}})
	require.NoError(t, err)
	gotBadImage := new(workspacesv1alpha1.WorkspaceSetup)
	require.NoError(t, kubeClient.Get(ctx, types.NamespacedName{Name: testBadImageSetupName, Namespace: testNamespace}, gotBadImage))
	cond := meta.FindStatusCondition(gotBadImage.Status.Conditions, workspacesv1alpha1.WorkspaceSetupConditionReady)
	require.NotNil(t, cond)
	assert.Equal(t, metav1.ConditionFalse, cond.Status)
	assert.Equal(t, reasonInvalidSetupImage, cond.Reason)

	_, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: testBadSubPathSetupName, Namespace: testNamespace}})
	require.NoError(t, err)
	gotBadSubPath := new(workspacesv1alpha1.WorkspaceSetup)
	require.NoError(t, kubeClient.Get(ctx, types.NamespacedName{Name: testBadSubPathSetupName, Namespace: testNamespace}, gotBadSubPath))
	cond = meta.FindStatusCondition(gotBadSubPath.Status.Conditions, workspacesv1alpha1.WorkspaceSetupConditionReady)
	require.NotNil(t, cond)
	assert.Equal(t, metav1.ConditionFalse, cond.Status)
	assert.Equal(t, reasonInvalidSubPath, cond.Reason)
}

func TestWorkspaceSetupsCompositionAndRuntimeEnv(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	scheme := newSetupTestScheme(t)

	setupA := makeReadyWorkspaceSetup(testSetupName, testSetupDigestA, 2, workspacesv1alpha1.WorkspaceSetupPlatform{
		OS:   corev1.Linux,
		Arch: testSetupArch,
		Libc: testSetupLibc,
	}, &workspacesv1alpha1.WorkspaceSetupActivation{
		PathPrepend:   []string{testSetupBinPath},
		Env:           map[string]string{"PYTHONHOME": testSetupMountPath, "SHARED_VAR": "from-py"},
		JupyterPath:   "/opt/rc/setups/py312/share/jupyter",
		ShellHookPath: testSetupShellHookPath,
	})
	setupB := makeReadyWorkspaceSetup("cuda", testSetupDigestB, 1, workspacesv1alpha1.WorkspaceSetupPlatform{
		OS:   corev1.Linux,
		Arch: testSetupArch,
		Libc: testSetupLibc,
	}, &workspacesv1alpha1.WorkspaceSetupActivation{
		PathPrepend:   []string{"/opt/rc/setups/cuda/bin"},
		Env:           map[string]string{"CUDA_HOME": "/opt/rc/setups/cuda", "SHARED_VAR": "from-cuda"},
		JupyterPath:   "/opt/rc/setups/cuda/share/jupyter",
		ShellHookPath: "/opt/rc/setups/cuda/activate.sh",
	})
	setupB.Spec.SubPath = "usr/local/cuda"

	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(setupA, setupB).Build()
	reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient}

	platform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
	require.NoError(t, err)

	// Without AllowEnvOverride, conflicting SHARED_VAR must fail closed.
	wsConflict := &workspacesv1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "ws-conflict", Namespace: testNamespace},
		Spec: workspacesv1alpha1.WorkspaceSpec{
			Setups: []workspacesv1alpha1.WorkspaceSetupRef{
				{Name: testSetupName},
				{Name: "cuda"},
			},
		},
	}
	resolved := &resolvedWorkspace{runtime: platform, image: testLinuxImage, rcKubeImage: testRCKubeImage}
	reason, message, err := reconciler.resolveWorkspaceSetups(ctx, wsConflict, resolved)
	require.NoError(t, err)
	assert.Equal(t, reasonSetupEnvConflict, reason)
	assert.Contains(t, message, "SHARED_VAR")

	// With AllowEnvOverride on cuda, composition succeeds and feeds into 00-merged.env / 10-hooks.sh.
	rev2 := int64(2)
	ws := &workspacesv1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "ws-ok", Namespace: testNamespace, UID: "ws-ok-uid"},
		Spec: workspacesv1alpha1.WorkspaceSpec{
			NodeSelector: map[string]string{corev1.LabelArchStable: testSetupArch},
			Env: []corev1.EnvVar{
				{Name: "APP_MODE", Value: "dev"},
			},
			Setups: []workspacesv1alpha1.WorkspaceSetupRef{
				{Name: testSetupName, Revision: &rev2},
				{Name: "cuda", AllowEnvOverride: true},
			},
		},
	}
	resolved = &resolvedWorkspace{runtime: platform, image: testLinuxImage, homeClaimName: "ws-ok-home", rcKubeImage: testRCKubeImage}
	reason, message, err = reconciler.resolveWorkspaceSetups(ctx, ws, resolved)
	require.NoError(t, err)
	require.Empty(t, reason, message)

	reason, message, err = reconciler.resolveWorkspaceEnvironment(ctx, ws, resolved)
	require.NoError(t, err)
	require.Empty(t, reason, message)

	pod, err := workspaceRuntimePod(ws, resolved)
	require.NoError(t, err)

	// Extract RC_WORKSPACE_ENV_MANIFEST and materialize 00-merged.env + 10-hooks.sh.
	var encodedManifest string
	for _, envVar := range pod.Spec.Containers[0].Env {
		if envVar.Name == rckube.WorkspaceEnvManifestVar {
			encodedManifest = envVar.Value
		}
	}
	require.NotEmpty(t, encodedManifest)
	manifest, err := rckube.DecodeWorkspaceEnvManifest(encodedManifest)
	require.NoError(t, err)
	assert.Equal(t, []string{testSetupBinPath, "/opt/rc/setups/cuda/bin"}, manifest.PathPrepend)
	assert.Equal(t, []string{testSetupShellHookPath, "/opt/rc/setups/cuda/activate.sh"}, manifest.ShellHooks)
	assert.Equal(t, testSetupMountPath, manifest.Env["PYTHONHOME"])
	assert.Equal(t, "/opt/rc/setups/cuda", manifest.Env["CUDA_HOME"])
	assert.Equal(t, "from-cuda", manifest.Env["SHARED_VAR"])
	assert.Equal(t, "dev", manifest.Env["APP_MODE"])
	assert.Equal(t, "/opt/rc/setups/py312/share/jupyter:/opt/rc/setups/cuda/share/jupyter", manifest.Env["JUPYTER_PATH"])

	runtimeRoot := t.TempDir()
	merged, err := rckube.MaterializeRuntimeEnv(runtimeRoot, "/home/agent", []string{"PATH=/usr/bin:/bin"}, rckube.RuntimeActivation{
		Env:         manifest.Env,
		PathPrepend: manifest.PathPrepend,
		ShellHooks:  manifest.ShellHooks,
	})
	require.NoError(t, err)
	// rc-kube joins PATH entries with the separator of the OS it runs on.
	sep := string(os.PathListSeparator)
	assert.Equal(t, "/opt/rc/setups/py312/bin"+sep+"/opt/rc/setups/cuda/bin"+sep+"/usr/bin:/bin", merged["PATH"])

	hooksData, err := os.ReadFile(rckube.ShellHooksPath(runtimeRoot))
	require.NoError(t, err)
	assert.Contains(t, string(hooksData), testSetupShellHookPath)
	assert.Contains(t, string(hooksData), "/opt/rc/setups/cuda/activate.sh")
}

func TestWorkspaceSetupsPlatformCompatibility(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	scheme := newSetupTestScheme(t)

	windowsSetup := makeReadyWorkspaceSetup("win-tool", testSetupDigestA, 1, workspacesv1alpha1.WorkspaceSetupPlatform{
		OS: corev1.Windows,
	}, nil)
	armSetup := makeReadyWorkspaceSetup("arm-tool", testSetupDigestA, 1, workspacesv1alpha1.WorkspaceSetupPlatform{
		OS:   corev1.Linux,
		Arch: "arm64",
	}, nil)
	muslSetup := makeReadyWorkspaceSetup("musl-tool", testSetupDigestA, 1, workspacesv1alpha1.WorkspaceSetupPlatform{
		OS:   corev1.Linux,
		Libc: "musl",
	}, nil)

	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(windowsSetup, armSetup, muslSetup).Build()
	reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient}
	linuxPlatform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
	require.NoError(t, err)

	// OS mismatch fails closed.
	ws := &workspacesv1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "ws-os", Namespace: testNamespace},
		Spec:       workspacesv1alpha1.WorkspaceSpec{Setups: []workspacesv1alpha1.WorkspaceSetupRef{{Name: "win-tool"}}},
	}
	reason, _, err := reconciler.resolveWorkspaceSetups(ctx, ws, &resolvedWorkspace{runtime: linuxPlatform})
	require.NoError(t, err)
	assert.Equal(t, reasonSetupPlatformIncompatible, reason)

	// Arch mismatch fails closed.
	wsArch := &workspacesv1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "ws-arch", Namespace: testNamespace},
		Spec: workspacesv1alpha1.WorkspaceSpec{
			NodeSelector: map[string]string{corev1.LabelArchStable: testSetupArch},
			Setups:       []workspacesv1alpha1.WorkspaceSetupRef{{Name: "arm-tool"}},
		},
	}
	reason, _, err = reconciler.resolveWorkspaceSetups(ctx, wsArch, &resolvedWorkspace{runtime: linuxPlatform})
	require.NoError(t, err)
	assert.Equal(t, reasonSetupPlatformIncompatible, reason)

	// Libc mismatch fails closed on default glibc Linux Workspace.
	wsLibc := &workspacesv1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "ws-libc", Namespace: testNamespace},
		Spec:       workspacesv1alpha1.WorkspaceSpec{Setups: []workspacesv1alpha1.WorkspaceSetupRef{{Name: "musl-tool"}}},
	}
	reason, _, err = reconciler.resolveWorkspaceSetups(ctx, wsLibc, &resolvedWorkspace{runtime: linuxPlatform})
	require.NoError(t, err)
	assert.Equal(t, reasonSetupPlatformIncompatible, reason)

	// Explicitly declaring musl libc allows musl Setup.
	wsMusl := wsLibc.DeepCopy()
	wsMusl.Labels = map[string]string{workspaceLibcMetadataKey: "musl"}
	reason, msg, err := reconciler.resolveWorkspaceSetups(ctx, wsMusl, &resolvedWorkspace{runtime: linuxPlatform})
	require.NoError(t, err)
	assert.Empty(t, reason, msg)
}

func TestWorkspaceSetupUpgrade(t *testing.T) {
	t.Parallel()

	t.Run("keeps the Pod until active executions finish", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newSetupTestScheme(t)

		setup := makeReadyWorkspaceSetup(testSetupName, testSetupDigestA, 1, workspacesv1alpha1.WorkspaceSetupPlatform{
			OS:   corev1.Linux,
			Libc: testSetupLibc,
		}, &workspacesv1alpha1.WorkspaceSetupActivation{
			PathPrepend: []string{testSetupBinPath},
		})

		ws := &workspacesv1alpha1.Workspace{
			ObjectMeta: metav1.ObjectMeta{
				Name:       "ws-upgrade",
				Namespace:  testNamespace,
				UID:        "ws-upgrade-uid",
				Finalizers: []string{workspaceFinalizer},
			},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS:                           corev1.Linux,
				DesiredState:                 workspacesv1alpha1.WorkspaceDesiredStateRunning,
				Image:                        testLinuxImage,
				AutomountServiceAccountToken: boolPointer(false),
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("1Gi"),
				},
				Setups: []workspacesv1alpha1.WorkspaceSetupRef{{Name: testSetupName}},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "ws-upgrade-home",
				RuntimeImage:        testLinuxImage,
			},
		}
		homePVC := &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "ws-upgrade-home",
				Namespace: testNamespace,
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       "Workspace",
						Name:       ws.Name,
						UID:        ws.UID,
						Controller: boolPointer(true),
					},
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(&workspacesv1alpha1.Workspace{}, &workspacesv1alpha1.WorkspaceSetup{}, &workspacesv1alpha1.WorkspaceExec{}).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, func(obj client.Object) []string {
				exec := obj.(*workspacesv1alpha1.WorkspaceExec)
				return []string{exec.Spec.TargetRef.Name}
			}).
			WithObjects(setup, ws, homePVC).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:      kubeClient,
			APIReader:   kubeClient,
			Scheme:      scheme,
			RunnerImage: testLinuxImage,
			RCKubeImage: testRCKubeImage,
		}

		req := ctrl.Request{NamespacedName: types.NamespacedName{Name: ws.Name, Namespace: testNamespace}}
		_, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		pod := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, req.NamespacedName, pod))
		originalTopology := pod.Annotations[workspaceTopologyAnnotation]
		require.NotEmpty(t, originalTopology)

		// Mark Pod Ready and verify ResolvedSetups is published in status.
		pod.Status.Phase = corev1.PodRunning
		pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		require.NoError(t, kubeClient.Status().Update(ctx, pod))

		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		gotWS := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(ctx, req.NamespacedName, gotWS))
		require.Len(t, gotWS.Status.ResolvedSetups, 1)
		assert.Equal(t, testSetupDigestA, gotWS.Status.ResolvedSetups[0].Image)

		// Upgrade the Setup image digest while a WorkspaceExec is active.
		setup.Spec.Image = testSetupDigestC
		setup.Spec.Revision = 2
		require.NoError(t, kubeClient.Update(ctx, setup))

		activeExec := &workspacesv1alpha1.WorkspaceExec{
			ObjectMeta: metav1.ObjectMeta{Name: "exec-1", Namespace: testNamespace},
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
					Name: ws.Name,
				},
				Command: []string{testSleepCommand, "60"},
			},
			Status: workspacesv1alpha1.WorkspaceExecStatus{
				Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning,
			},
		}
		require.NoError(t, kubeClient.Create(ctx, activeExec))

		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		// Running Pod must NOT be deleted while execution is active.
		require.NoError(t, kubeClient.Get(ctx, req.NamespacedName, pod))
		require.NoError(t, kubeClient.Get(ctx, req.NamespacedName, gotWS))
		readyCond := meta.FindStatusCondition(gotWS.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, readyCond)
		assert.Equal(t, metav1.ConditionFalse, readyCond.Status)
		assert.Equal(t, "TopologyChangeBlocked", readyCond.Reason)

		// Complete the execution; next reconcile replaces the idle Pod.
		activeExec.Status.Phase = workspacesv1alpha1.WorkspaceExecPhaseSucceeded
		require.NoError(t, kubeClient.Status().Update(ctx, activeExec))

		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		err = kubeClient.Get(ctx, req.NamespacedName, pod)
		assert.Error(t, err, "idle runtime Pod must be deleted so replacement picks up upgraded WorkspaceSetup")
	})
}

func TestWorkspaceSetupsMountPathOverride(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	scheme := newSetupTestScheme(t)
	linux := workspacesv1alpha1.WorkspaceSetupPlatform{
		OS: corev1.Linux,
	}
	// A built pixi or proto overlay activates absolute paths under the
	// mount path it was built at; mounted elsewhere they do not exist.
	activated := makeReadyWorkspaceSetup("py", testSetupDigestA, 1, linux, &workspacesv1alpha1.WorkspaceSetupActivation{
		PathPrepend: []string{
			"/opt/rc/setups/py/.pixi/envs/default/bin",
		},
	})
	plain := makeReadyWorkspaceSetup("models", testSetupDigestA, 1, linux, nil)
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(activated, plain).Build()
	reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient}
	linuxPlatform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
	require.NoError(t, err)

	// ROOT CAUSE:
	//
	// resolveWorkspaceSetups accepted a mountPath override for any setup, but
	// a setup's activation (PATH entries, PROTO_HOME, pixi's absolute
	// prefixes) names paths under the mount path it was built at, which do
	// not exist anywhere else.
	//
	// The override is now refused for setups that carry activation; setups
	// without activation can still be mounted anywhere.
	t.Run("rejects moving a setup with activation", func(t *testing.T) {
		t.Parallel()

		moved := &workspacesv1alpha1.Workspace{
			ObjectMeta: metav1.ObjectMeta{Name: "ws-moved", Namespace: testNamespace},
			Spec: workspacesv1alpha1.WorkspaceSpec{Setups: []workspacesv1alpha1.WorkspaceSetupRef{
				{
					Name:      "py",
					MountPath: "/data/py",
				},
			}},
		}
		reason, message, err := reconciler.resolveWorkspaceSetups(ctx, moved, &resolvedWorkspace{runtime: linuxPlatform})
		require.NoError(t, err)
		assert.Equal(t, reasonInvalidSetupSpec, reason)
		assert.Contains(t, message, "/data/py")
	})

	t.Run("allows moving a setup without activation", func(t *testing.T) {
		t.Parallel()

		plainMoved := &workspacesv1alpha1.Workspace{
			ObjectMeta: metav1.ObjectMeta{Name: "ws-plain", Namespace: testNamespace},
			Spec: workspacesv1alpha1.WorkspaceSpec{Setups: []workspacesv1alpha1.WorkspaceSetupRef{
				{
					Name:      "models",
					MountPath: "/data/models",
				},
			}},
		}
		reason, _, err := reconciler.resolveWorkspaceSetups(ctx, plainMoved, &resolvedWorkspace{runtime: linuxPlatform})
		require.NoError(t, err)
		assert.Empty(t, reason, "a setup without activation can still be mounted elsewhere")
	})
}
