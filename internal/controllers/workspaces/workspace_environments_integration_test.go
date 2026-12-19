//go:build integration

package workspaces

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/builder"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// testCondaPrefix is a variable that a pixi environment activates.
const testCondaPrefix = "CONDA_PREFIX"

var _ = Describe("Workspaces with several environments", func() {
	var namespace string

	BeforeEach(func() {
		Expect(repositoriesv1alpha1.AddToScheme(k8sClient.Scheme())).To(Succeed())

		object := &corev1.Namespace{GenerateName: "workspace-environments-"}
		Expect(k8sClient.Create(ctx, object)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, object)).To(Succeed()) })

		namespace = object.Name
	})

	// createEnvironment creates an Environment and publishes its status.
	createEnvironment := func(name string, scope workspacesv1alpha1.EnvironmentScope, revision workspacesv1alpha1.EnvironmentRevision) *workspacesv1alpha1.WorkspaceEnvironment {
		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name: name, Namespace: namespace,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Scope:   scope,
				Image:   testRuntimeImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
			},
		}
		Expect(k8sClient.Create(ctx, environment)).To(Succeed())
		environment.Status.CurrentRevision = revision.Revision
		environment.Status.CurrentImage = testRuntimeImage
		environment.Status.CurrentVolumeClaimName = revision.VolumeClaimName
		environment.Status.Revisions = []workspacesv1alpha1.EnvironmentRevision{revision}
		meta.SetStatusCondition(&environment.Status.Conditions, metav1.Condition{
			Type:   workspacesv1alpha1.WorkspaceEnvironmentConditionReady,
			Status: metav1.ConditionTrue,
			Reason: testEnvironmentReadyReason,
		})
		if source := environment.Status.CurrentVolumeClaimName; source != "" {
			pvc := environmentVolumeClaim(environment, source, "")
			Expect(controllerutil.SetControllerReference(environment, pvc, k8sClient.Scheme())).To(Succeed())
			Expect(k8sClient.Create(ctx, pvc)).To(Succeed())
		}

		Expect(k8sClient.Status().Update(ctx, environment)).To(Succeed())

		return environment
	}
	createEnvSpec := func(name, spec string) {
		Expect(k8sClient.Create(ctx, &corev1.ConfigMap{
			Name: name, Namespace: namespace,
			Data: map[string]string{workspacesv1alpha1.EnvironmentEnvSpecKey: spec},
		})).To(Succeed())
	}
	createWorkspace := func(entries ...workspacesv1alpha1.WorkspaceEnvironmentReference) types.NamespacedName {
		workspace := &workspacesv1alpha1.Workspace{
			Name: "dev", Namespace: namespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Environments: entries,
				Storage:      &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
			},
		}
		Expect(k8sClient.Create(ctx, workspace)).To(Succeed())

		return client.ObjectKeyFromObject(workspace)
	}
	reconcileWorkspace := func(key types.NamespacedName) *workspacesv1alpha1.Workspace {
		reconciler := &WorkspaceReconciler{Client: k8sClient, APIReader: k8sClient, Scheme: k8sClient.Scheme(), RunnerImage: testRunnerImage}
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())

		workspace := new(workspacesv1alpha1.Workspace)
		Expect(k8sClient.Get(ctx, key, workspace)).To(Succeed())

		return workspace
	}
	// startWorkspace creates the home, binds it, and creates the runtime Pod.
	startWorkspace := func(key types.NamespacedName) (*workspacesv1alpha1.Workspace, *corev1.Pod) {
		workspace := reconcileWorkspace(key)
		home := new(corev1.PersistentVolumeClaim)
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: workspace.Status.HomeVolumeClaimName, Namespace: namespace}, home)).To(Succeed())
		home.Status.Phase = corev1.ClaimBound
		Expect(k8sClient.Status().Update(ctx, home)).To(Succeed())

		workspace = reconcileWorkspace(key)
		pod := new(corev1.Pod)
		Expect(k8sClient.Get(ctx, key, pod)).To(Succeed())

		return workspace, pod
	}
	volume := func(pod *corev1.Pod, name string) corev1.Volume {
		for _, volume := range pod.Spec.Volumes {
			if volume.Name == name {
				return volume
			}
		}

		Fail("Pod has no volume " + name)

		return corev1.Volume{}
	}
	claim := func(name string) *corev1.PersistentVolumeClaim {
		claim := new(corev1.PersistentVolumeClaim)
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, claim)).To(Succeed())

		return claim
	}
	activation := func(key types.NamespacedName) (processruntime.RuntimeActivation, *corev1.ConfigMap) {
		configMap := new(corev1.ConfigMap)
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: key.Name + "-environments", Namespace: namespace}, configMap)).To(Succeed())

		var activation processruntime.RuntimeActivation
		Expect(json.Unmarshal([]byte(configMap.Data[workspaceobj.EnvironmentActivationKey]), &activation)).To(Succeed())

		return activation, configMap
	}

	It("clones a Prefix environment's volume read-only and activates it by default", func() {
		createEnvironment("py", workspacesv1alpha1.EnvironmentScopePrefix, workspacesv1alpha1.EnvironmentRevision{
			Revision:        2,
			VolumeClaimName: testPrefixEarlier,
			Activation: &workspacesv1alpha1.EnvironmentActivation{
				Env: []workspacesv1alpha1.EnvironmentVariable{{
					Name:  testCondaPrefix,
					Value: "/opt/rc/envs/py/.pixi/envs/default",
				}},
			},
		})
		key := createWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: "py", Default: true})

		workspace, pod := startWorkspace(key)

		Expect(workspace.Status.Environments).To(ConsistOf(workspacesv1alpha1.PinnedEnvironment{
			Name:            "py",
			Revision:        2,
			VolumeClaimName: volumeclaim.WorkspaceEnvironmentName("dev", "py"),
			Materialization: workspacesv1alpha1.EnvironmentMaterializationClone,
		}))
		clone := claim(volumeclaim.WorkspaceEnvironmentName("dev", "py"))
		Expect(clone.Spec.AccessModes).To(Equal([]corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}), "a clone belongs to one Workspace, which mounts it read-only")
		Expect(clone.Spec.DataSource.Name).To(Equal(testPrefixEarlier))
		Expect(metav1.IsControlledBy(clone, workspace)).To(BeTrue())
		Expect(volume(pod, testEnvironmentVolume).PersistentVolumeClaim.ReadOnly).To(BeTrue())
		Expect(pod.Spec.Containers[0].Args).To(ContainElements("--activation-file", "/run/rc/environments/activation.json"))

		runtimeActivation, configMap := activation(key)
		Expect(metav1.IsControlledBy(configMap, workspace)).To(BeTrue())
		Expect(runtimeActivation.Default).To(Equal("py"))
		Expect(runtimeActivation.Environments).To(HaveLen(1))
		Expect(runtimeActivation.Environments[0].Activation.Env).To(ConsistOf(processruntime.ActivationVariable{
			Name:  testCondaPrefix,
			Value: "/opt/rc/envs/py/.pixi/envs/default",
		}))
	})

	It("creates the environment volumes in the pass that creates the home, without waiting for it to bind", func() {
		createEnvironment("py", workspacesv1alpha1.EnvironmentScopePrefix, workspacesv1alpha1.EnvironmentRevision{
			Revision:        2,
			VolumeClaimName: testPrefixEarlier,
		})

		key := createWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: "py", Default: true})

		workspace := reconcileWorkspace(key)

		Expect(workspace.Status.Environments).To(ConsistOf(workspacesv1alpha1.PinnedEnvironment{
			Name:            "py",
			Revision:        2,
			VolumeClaimName: volumeclaim.WorkspaceEnvironmentName("dev", "py"),
			Materialization: workspacesv1alpha1.EnvironmentMaterializationClone,
		}), "the pin is recorded before its volume is created")
		home := claim(workspace.Status.HomeVolumeClaimName)
		Expect(home.Status.Phase).NotTo(Equal(corev1.ClaimBound))
		Expect(claim(volumeclaim.WorkspaceEnvironmentName("dev", "py")).Spec.DataSource.Name).To(Equal(testPrefixEarlier), "volumes provision in parallel, not one after another")
	})

	It("mounts a Prefix environment's captured image as an image volume", func() {
		createEnvironment(testEnvironmentNode, workspacesv1alpha1.EnvironmentScopePrefix, workspacesv1alpha1.EnvironmentRevision{
			Revision: 1,
			Image:    testCapturedImage,
		})
		key := createWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: testEnvironmentNode})

		workspace, pod := startWorkspace(key)

		Expect(workspace.Status.Environments).To(ConsistOf(workspacesv1alpha1.PinnedEnvironment{
			Name:            testEnvironmentNode,
			Revision:        1,
			Image:           testCapturedImage,
			Materialization: workspacesv1alpha1.EnvironmentMaterializationImage,
		}))
		Expect(volume(pod, testEnvironmentVolume).Image).To(Equal(&corev1.ImageVolumeSource{
			Reference:  testCapturedImage,
			PullPolicy: corev1.PullIfNotPresent,
		}))
		Expect(pod.Spec.Containers[0].VolumeMounts).To(ContainElement(corev1.VolumeMount{
			Name:      testEnvironmentVolume,
			MountPath: "/opt/rc/envs/node",
			ReadOnly:  true,
			SubPath:   "opt/rc/envs/node",
		}))
	})

	It("replays a Prefix environment's EnvSpec into a volume of the Workspace", func() {
		createEnvSpec("tools-rev-1", testReplayEnvSpec)
		createEnvironment(testEnvironmentTools, workspacesv1alpha1.EnvironmentScopePrefix, workspacesv1alpha1.EnvironmentRevision{
			Revision:   1,
			EnvSpecRef: &workspacesv1alpha1.LocalReference{Name: "tools-rev-1"},
		})
		key := createWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: testEnvironmentTools})

		workspace, pod := startWorkspace(key)

		Expect(workspace.Status.Environments).To(ConsistOf(workspacesv1alpha1.PinnedEnvironment{
			Name:            testEnvironmentTools,
			Revision:        1,
			VolumeClaimName: volumeclaim.WorkspaceEnvironmentName("dev", "tools"),
			Materialization: workspacesv1alpha1.EnvironmentMaterializationReplay,
		}))
		replay := claim(volumeclaim.WorkspaceEnvironmentName("dev", "tools"))
		Expect(replay.Spec.DataSource).To(BeNil())
		Expect(volume(pod, testEnvironmentVolume).PersistentVolumeClaim.ClaimName).To(Equal(replay.Name))

		names := make([]string, 0, len(pod.Spec.InitContainers))
		for _, container := range pod.Spec.InitContainers {
			names = append(names, container.Name)
		}

		Expect(names).To(Equal([]string{"rc-env-replay-0"}))

		_, configMap := activation(key)

		var config builder.Config
		Expect(json.Unmarshal([]byte(configMap.Data["replay-tools.json"]), &config)).To(Succeed())
		Expect(config.Validate()).To(Succeed())
		Expect(config.Only).To(Equal(builder.ApplyPartUser))
	})

	It("seeds the home from a Home environment that has only a captured image", func() {
		createEnvironment(testHomeEnvironment, workspacesv1alpha1.EnvironmentScopeHome, workspacesv1alpha1.EnvironmentRevision{
			Revision: 3,
			Image:    testCapturedImage,
		})
		key := createWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: testHomeEnvironment})

		workspace, pod := startWorkspace(key)

		Expect(workspace.Status.Environments).To(ConsistOf(workspacesv1alpha1.PinnedEnvironment{
			Name:            testHomeEnvironment,
			Revision:        3,
			Image:           testCapturedImage,
			VolumeClaimName: workspace.Status.HomeVolumeClaimName,
			Materialization: workspacesv1alpha1.EnvironmentMaterializationImage,
		}))
		Expect(claim(workspace.Status.HomeVolumeClaimName).Spec.DataSource).To(BeNil())
		Expect(pod.Spec.Containers[0].Image).To(Equal(testCapturedImage))
		Expect(pod.Spec.InitContainers).To(ContainElement(HaveField("Name", rcplatform.SeedHomeContainerName)))
	})

	DescribeTable("reports environments that cannot run together without starting the runtime",
		func(reason string, prepare func() []workspacesv1alpha1.WorkspaceEnvironmentReference) {
			key := createWorkspace(prepare()...)

			reconcileWorkspace(key)
			workspace := reconcileWorkspace(key)

			ready := meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
			Expect(ready).NotTo(BeNil())
			Expect(ready.Status).To(Equal(metav1.ConditionFalse))
			Expect(ready.Reason).To(Equal(reason))
			Expect(workspace.Status.HomeVolumeClaimName).To(BeEmpty())
			Expect(apierrors.IsNotFound(k8sClient.Get(ctx, key, new(corev1.Pod)))).To(BeTrue())
		},
		Entry("more than one Home environment", workspaceobj.ReasonMultipleHomeEnvironments, func() []workspacesv1alpha1.WorkspaceEnvironmentReference {
			for _, name := range []string{testHomeEnvironment, testEnvironmentFedora} {
				createEnvironment(name, workspacesv1alpha1.EnvironmentScopeHome, workspacesv1alpha1.EnvironmentRevision{
					Revision:        1,
					VolumeClaimName: name + "-rev-1",
				})
			}

			return []workspacesv1alpha1.WorkspaceEnvironmentReference{
				{Name: testHomeEnvironment},
				{Name: testEnvironmentFedora},
			}
		}),
		Entry("a default naming the Home environment", workspaceobj.ReasonDefaultHomeEnvironment, func() []workspacesv1alpha1.WorkspaceEnvironmentReference {
			createEnvironment(testHomeEnvironment, workspacesv1alpha1.EnvironmentScopeHome, workspacesv1alpha1.EnvironmentRevision{
				Revision:        1,
				VolumeClaimName: testHomeRevision,
			})

			return []workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: testHomeEnvironment, Default: true}}
		}),
		Entry("an overlay outside its Prefix directory", reasonEnvironmentMountPathConflict, func() []workspacesv1alpha1.WorkspaceEnvironmentReference {
			createEnvSpec("ml-rev-1", testEscapingEnvSpec)
			createEnvironment("ml", workspacesv1alpha1.EnvironmentScopePrefix, workspacesv1alpha1.EnvironmentRevision{
				Revision:   1,
				EnvSpecRef: &workspacesv1alpha1.LocalReference{Name: "ml-rev-1"},
			})

			return []workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: "ml"}}
		}),
		Entry("system changes without a captured image", reasonSystemReplayUnavailable, func() []workspacesv1alpha1.WorkspaceEnvironmentReference {
			createEnvSpec(testHomeRevision, testAptEnvSpec)
			createEnvironment(testHomeEnvironment, workspacesv1alpha1.EnvironmentScopeHome, workspacesv1alpha1.EnvironmentRevision{
				Revision:        1,
				VolumeClaimName: testHomeRevision,
				EnvSpecRef:      &workspacesv1alpha1.LocalReference{Name: testHomeRevision},
			})

			return []workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: testHomeEnvironment}}
		}),
		Entry("an environment for another OS", workspaceobj.ReasonEnvironmentOSMismatch, func() []workspacesv1alpha1.WorkspaceEnvironmentReference {
			environment := &workspacesv1alpha1.WorkspaceEnvironment{
				Name: "winget", Namespace: namespace,
				Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
					OS:      corev1.Windows,
					Scope:   workspacesv1alpha1.EnvironmentScopePrefix,
					Image:   testRuntimeImage,
					Storage: workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
				},
			}
			Expect(k8sClient.Create(ctx, environment)).To(Succeed())

			return []workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: environment.Name}}
		}),
	)
})

const testShellHookName = "aliases"

var _ = Describe("Environments API", func() {
	It("defaults an Environment's scope to Home and keeps it immutable", func() {
		namespace := &corev1.Namespace{GenerateName: "environment-scope-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name: "py", Namespace: namespace.Name,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image:   testLinuxImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
				ShellHooks: []workspacesv1alpha1.EnvironmentShellHook{{
					Name:   testShellHookName,
					Script: "alias ll='ls -l'",
				}},
			},
		}
		Expect(k8sClient.Create(ctx, environment)).To(Succeed())
		Expect(environment.Spec.Scope).To(Equal(workspacesv1alpha1.EnvironmentScopeHome))

		environment.Spec.Scope = workspacesv1alpha1.EnvironmentScopePrefix
		Expect(apierrors.IsInvalid(k8sClient.Update(ctx, environment))).To(BeTrue(), "scope is immutable")
	})

	It("requires every activation shell hook to set exactly one of path and name", func() {
		namespace := &corev1.Namespace{GenerateName: "environment-activation-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name: "py", Namespace: namespace.Name,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image:   testLinuxImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
			},
		}
		Expect(k8sClient.Create(ctx, environment)).To(Succeed())

		environment.Status.Activation = &workspacesv1alpha1.EnvironmentActivation{ShellHooks: []workspacesv1alpha1.EnvironmentActivationShellHook{{
			Path: "/home/user/.rc/hooks/pixi.sh",
			Name: testShellHookName,
		}}}
		Expect(apierrors.IsInvalid(k8sClient.Status().Update(ctx, environment))).To(BeTrue(), "path and name together are rejected")

		environment.Status.Activation.ShellHooks[0].Name = ""
		Expect(k8sClient.Status().Update(ctx, environment)).To(Succeed())

		environment.Status.Revisions = []workspacesv1alpha1.EnvironmentRevision{{
			Revision: 1,
			Activation: &workspacesv1alpha1.EnvironmentActivation{ShellHooks: []workspacesv1alpha1.EnvironmentActivationShellHook{{
				Path: "/home/user/.rc/hooks/pixi.sh",
				Name: testShellHookName,
			}}},
		}}
		Expect(apierrors.IsInvalid(k8sClient.Status().Update(ctx, environment))).To(BeTrue(), "a revision's activation follows the same rule")

		environment.Status.Revisions[0].Activation.ShellHooks[0].Path = ""
		Expect(k8sClient.Status().Update(ctx, environment)).To(Succeed())
	})

	It("accepts unique environment names with at most one default per Workspace", func() {
		namespace := &corev1.Namespace{GenerateName: "workspace-environments-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		workspace := &workspacesv1alpha1.Workspace{
			Name: "dev", Namespace: namespace.Name,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Environments: []workspacesv1alpha1.WorkspaceEnvironmentReference{
					{Name: testHomeEnvironment},
					{Name: "py", Default: true},
					{Name: "node", Default: true},
				},
			},
		}
		Expect(apierrors.IsInvalid(k8sClient.Create(ctx, workspace))).To(BeTrue(), "two defaults are rejected")

		workspace.Spec.Environments[2].Name = "py"
		workspace.Spec.Environments[2].Default = false
		Expect(apierrors.IsInvalid(k8sClient.Create(ctx, workspace))).To(BeTrue(), "duplicate names are rejected")

		workspace.Spec.Environments[2].Name = "node"
		Expect(k8sClient.Create(ctx, workspace)).To(Succeed())
	})
})
