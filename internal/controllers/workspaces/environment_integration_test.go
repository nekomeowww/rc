//go:build integration

package workspaces_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/report"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	environmentctrl "github.com/nekomeowww/rc/internal/controllers/workspaces/environment"
	execctrl "github.com/nekomeowww/rc/internal/controllers/workspaces/exec"
	workspacectrl "github.com/nekomeowww/rc/internal/controllers/workspaces/workspace"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/environmentbuild"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

var _ = Describe("Environment clones created through spec.environmentRef", func() {
	It("keep their home and image once spec.environmentRef is gone", func() {
		Expect(repositoriesv1alpha1.AddToScheme(k8sClient.Scheme())).To(Succeed())

		namespace := &corev1.Namespace{GenerateName: "environment-migration-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name: testHomeEnvironment, Namespace: namespace.Name,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image:   testRuntimeImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
			},
		}
		Expect(k8sClient.Create(ctx, environment)).To(Succeed())
		environment.Status.CurrentRevision = 3
		environment.Status.CurrentImage = testRuntimeImage
		environment.Status.CurrentVolumeClaimName = "ubuntu-dev-current-3"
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

		workspace := &workspacesv1alpha1.Workspace{
			Name: "cloned", Namespace: namespace.Name,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Environments: []workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: environment.Name}},
			},
		}
		Expect(k8sClient.Create(ctx, workspace)).To(Succeed())
		key := client.ObjectKeyFromObject(workspace)
		reconciler := &workspacectrl.WorkspaceReconciler{Client: k8sClient, APIReader: k8sClient, Scheme: k8sClient.Scheme(), Config: mustTestManagerConfigStore()}
		reconcileWorkspace := func() {
			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			Expect(err).NotTo(HaveOccurred())
			Expect(k8sClient.Get(ctx, key, workspace)).To(Succeed())
		}
		runtimeImage := func() string {
			pod := new(corev1.Pod)
			Expect(k8sClient.Get(ctx, key, pod)).To(Succeed())

			for _, container := range pod.Spec.Containers {
				if container.Name == workspaceobj.RuntimeContainerName {
					return container.Image
				}
			}

			return ""
		}

		// Bind the cloned home volume: envtest has no provisioner.
		reconcileWorkspace()
		reconcileWorkspace()

		home := new(corev1.PersistentVolumeClaim)
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: workspace.Status.HomeVolumeClaimName, Namespace: namespace.Name}, home)).To(Succeed())
		home.Status.Phase = corev1.ClaimBound
		Expect(k8sClient.Status().Update(ctx, home)).To(Succeed())
		reconcileWorkspace()
		Expect(runtimeImage()).To(Equal(testRuntimeImage))

		before := meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		Expect(before).NotTo(BeNil())

		By("dropping the reference as the CRD upgrade prunes spec.environmentRef")

		workspace.Spec.Environments = nil
		Expect(k8sClient.Update(ctx, workspace)).To(Succeed())
		workspace.Status.Environments = nil
		Expect(k8sClient.Status().Update(ctx, workspace)).To(Succeed())
		reconcileWorkspace()

		ready := meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		Expect(ready).NotTo(BeNil())
		Expect(ready.Reason).NotTo(Equal("StorageRequired"), "the cloned home needs no spec.storage")
		Expect(ready.Status).To(Equal(before.Status))
		Expect(ready.Reason).To(Equal(before.Reason), "the Workspace keeps the state it had before the upgrade")
		Expect(workspace.Status.RuntimeImage).To(Equal(testRuntimeImage))
		Expect(workspace.Status.HomeVolumeClaimName).To(Equal(home.Name))

		By("replacing the runtime Pod")
		Expect(k8sClient.Delete(ctx, &corev1.Pod{Name: key.Name, Namespace: key.Namespace})).To(Succeed())
		Eventually(func() bool {
			reconcileWorkspace()

			pod := new(corev1.Pod)
			err := k8sClient.Get(ctx, key, pod)

			return err == nil && pod.DeletionTimestamp == nil
		}).Should(BeTrue())
		Expect(runtimeImage()).To(Equal(testRuntimeImage), "keep the image captured from the Environment, not the base image")
		Expect(workspace.Status.RuntimeImage).To(Equal(testRuntimeImage))
	})
})

const (
	testUserSpaceEnvSpec = `schemaVersion: envspec/v1
platform:
  arch: amd64
base:
  image: registry.example.com/library/ubuntu:24.04
userSpace:
  setup:
    - name: hf-home
      run: echo 'export HF_HOME=$HOME/.cache/hf' >> ~/.bashrc
`
	testSystemEnvSpec = `schemaVersion: envspec/v1
platform:
  os: linux
  arch: amd64
base:
  image: registry.example.com/library/ubuntu:24.04
system:
  packageManager: apt
  packages: [libgl1]
`
	testPixiPath    = "/home/agent/proj/.pixi/envs/default/bin"
	testCompanyPath = "/opt/company/bin"
	testHookScript  = "alias ll='ls -l'"
	// testDefaultRunnerImage is the runner image of the controller, which an
	// Environment without spec.image uses.
	testDefaultRunnerImage = "registry.example.com/rc/runner:default"
	testFailedBuildStep    = "tools"
)

// environmentFixture creates WorkspaceEnvironments in a fresh namespace and
// stands in for the kubelet and the volume provisioner, which envtest lacks.
type environmentFixture struct {
	namespace  string
	reconciler *environmentctrl.WorkspaceEnvironmentReconciler
}

func newEnvironmentFixture() *environmentFixture {
	namespace := &corev1.Namespace{GenerateName: "environment-revisions-"}
	Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
	DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

	// Workspaces and WorkspaceExecs are looked up through the manager's field
	// indexes, which only a cache serves; everything else is read directly.
	informers, err := cache.New(cfg, cache.Options{Scheme: k8sClient.Scheme()})
	Expect(err).NotTo(HaveOccurred())
	Expect(environmentctrl.WorkspaceReferenceIndex.RegisterIndexer(ctx, informers)).To(Succeed())
	Expect(informers.IndexField(ctx, &workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames)).To(Succeed())
	cacheContext, stop := context.WithCancel(ctx)
	DeferCleanup(stop)

	go func() { _ = informers.Start(cacheContext) }()

	Expect(informers.WaitForCacheSync(cacheContext)).To(BeTrue())
	reader, err := client.New(cfg, client.Options{Scheme: k8sClient.Scheme(), Cache: &client.CacheOptions{
		Reader:     informers,
		DisableFor: []client.Object{&workspacesv1alpha1.WorkspaceEnvironment{}, &corev1.ConfigMap{}, &corev1.PersistentVolumeClaim{}, &corev1.Pod{}},
	}})
	Expect(err).NotTo(HaveOccurred())

	return &environmentFixture{
		namespace: namespace.Name,
		reconciler: &environmentctrl.WorkspaceEnvironmentReconciler{
			Client: reader,
			Scheme: k8sClient.Scheme(),
			Config: mustTestManagerConfigStore(func(cfg *managerconfig.ManagerConfig) {
				cfg.Runtime.RCKubeImage = testRCKubeImage
				cfg.Runtime.EnvToolsImage = "ghcr.io/example/rc/env-tools:test"
				cfg.Runtime.RunnerImage = testDefaultRunnerImage
			}),
		},
	}
}

func (fixture *environmentFixture) createEnvironment(name string, mutate func(*workspacesv1alpha1.WorkspaceEnvironmentSpec)) *workspacesv1alpha1.WorkspaceEnvironment {
	env := &workspacesv1alpha1.WorkspaceEnvironment{
		Name: name, Namespace: fixture.namespace,
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			Image:   testRuntimeImage,
			Storage: workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
		},
	}
	if mutate != nil {
		mutate(&env.Spec)
	}

	Expect(k8sClient.Create(ctx, env)).To(Succeed())

	return env
}

func (fixture *environmentFixture) get(env *workspacesv1alpha1.WorkspaceEnvironment) *workspacesv1alpha1.WorkspaceEnvironment {
	current := new(workspacesv1alpha1.WorkspaceEnvironment)
	Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(env), current)).To(Succeed())

	return current
}

func (fixture *environmentFixture) reconcile(env *workspacesv1alpha1.WorkspaceEnvironment) *workspacesv1alpha1.WorkspaceEnvironment {
	_, err := fixture.reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(env)})
	Expect(err).NotTo(HaveOccurred())

	return fixture.get(env)
}

// boundClaim creates a PVC the environment owns and marks it bound.
func (fixture *environmentFixture) boundClaim(env *workspacesv1alpha1.WorkspaceEnvironment, name string) *corev1.PersistentVolumeClaim {
	claim := environmentVolumeClaim(fixture.get(env), name, "")
	Expect(controllerutil.SetControllerReference(fixture.get(env), claim, k8sClient.Scheme())).To(Succeed())
	Expect(k8sClient.Create(ctx, claim)).To(Succeed())
	fixture.bind(claim.Name)

	return claim
}

func (fixture *environmentFixture) bind(claimName string) {
	claim := new(corev1.PersistentVolumeClaim)
	Expect(k8sClient.Get(ctx, types.NamespacedName{Name: claimName, Namespace: fixture.namespace}, claim)).To(Succeed())
	claim.Status.Phase = corev1.ClaimBound
	Expect(k8sClient.Status().Update(ctx, claim)).To(Succeed())
}

// readyRevision makes the environment's current revision one bound PVC, as
// the controller leaves it.
func (fixture *environmentFixture) readyRevision(env *workspacesv1alpha1.WorkspaceEnvironment) {
	fixture.reconcile(env)
	fixture.bind(fixture.get(env).Status.CurrentVolumeClaimName)
	fixture.reconcile(env)
}

// commit drafts a bound PVC and requests a commit of it, as rcctl env edit
// and rcctl env commit do.
func (fixture *environmentFixture) commit(env *workspacesv1alpha1.WorkspaceEnvironment) string {
	current := fixture.get(env)
	draft := fixture.boundClaim(env, fmt.Sprintf("%s-draft-%d", env.Name, current.Status.CurrentRevision+1))
	current = fixture.get(env)
	current.Status.DraftVolumeClaimName = draft.Name
	Expect(k8sClient.Status().Update(ctx, current)).To(Succeed())
	current = fixture.get(env)
	current.Spec.Commit++
	Expect(k8sClient.Update(ctx, current)).To(Succeed())

	return draft.Name
}

func (fixture *environmentFixture) writePendingCommit(env *workspacesv1alpha1.WorkspaceEnvironment, envSpec string, activation workspacesv1alpha1.EnvironmentActivation) {
	data, err := json.Marshal(activation)
	Expect(err).NotTo(HaveOccurred())

	pending := &corev1.ConfigMap{
		Name:      workspacesv1alpha1.EnvironmentPendingCommitName(env.Name),
		Namespace: fixture.namespace,
		Labels:    map[string]string{workspacesv1alpha1.EnvironmentLabel: env.Name},
		Data: map[string]string{
			workspacesv1alpha1.EnvironmentEnvSpecKey:    envSpec,
			workspacesv1alpha1.EnvironmentActivationKey: string(data),
		},
	}
	// rcctl sets a non-controller owner reference.
	Expect(controllerutil.SetOwnerReference(fixture.get(env), pending, k8sClient.Scheme())).To(Succeed())
	Expect(k8sClient.Create(ctx, pending)).To(Succeed())
}

func (fixture *environmentFixture) configMap(name string) (*corev1.ConfigMap, error) {
	configMap := new(corev1.ConfigMap)
	err := k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: fixture.namespace}, configMap)

	return configMap, err
}

// finishBuild reports the build Pod as succeeded with the result that
// `rc-kube env apply` writes to its termination log.
func (fixture *environmentFixture) finishBuild(env *workspacesv1alpha1.WorkspaceEnvironment, result any) {
	fixture.endBuild(env, corev1.PodSucceeded, encodeTerminationLog(result))
}

// failBuild reports the build Pod as failed with the result that `rc-kube
// env apply` writes to its termination log.
func (fixture *environmentFixture) failBuild(env *workspacesv1alpha1.WorkspaceEnvironment, result any) {
	fixture.endBuild(env, corev1.PodFailed, encodeTerminationLog(result))
}

func encodeTerminationLog(result any) string {
	message, err := json.Marshal(result)
	Expect(err).NotTo(HaveOccurred())

	return string(message)
}

// failBuildAt is failBuild for a build Pod that finished at finishedAt.
func (fixture *environmentFixture) failBuildAt(env *workspacesv1alpha1.WorkspaceEnvironment, result any, finishedAt time.Time) {
	fixture.endBuild(env, corev1.PodFailed, encodeTerminationLog(result))

	pod := new(corev1.Pod)
	Expect(k8sClient.Get(ctx, types.NamespacedName{Name: workspaceobj.EnvironmentBuildName(env.Name), Namespace: fixture.namespace}, pod)).To(Succeed())
	pod.Status.ContainerStatuses[0].State.Terminated.FinishedAt = metav1.NewTime(finishedAt)
	Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())
}

// buildPod returns the current build Pod of env.
func (fixture *environmentFixture) buildPod(env *workspacesv1alpha1.WorkspaceEnvironment) *corev1.Pod {
	pod := new(corev1.Pod)
	Expect(k8sClient.Get(ctx, types.NamespacedName{Name: workspaceobj.EnvironmentBuildName(env.Name), Namespace: fixture.namespace}, pod)).To(Succeed())

	return pod
}

// awaitNewBuild reconciles env until a build Pod other than the one
// with uid runs, standing in for the PVC protection controller, which
// envtest lacks, so the claim of the replaced build goes away.
func (fixture *environmentFixture) awaitNewBuild(env *workspacesv1alpha1.WorkspaceEnvironment, uid types.UID) *corev1.Pod {
	Eventually(func() types.UID {
		claims := new(corev1.PersistentVolumeClaimList)
		Expect(k8sClient.List(ctx, claims, client.InNamespace(fixture.namespace))).To(Succeed())

		for index := range claims.Items {
			if claim := &claims.Items[index]; claim.DeletionTimestamp != nil && len(claim.Finalizers) > 0 {
				claim.Finalizers = nil
				Expect(client.IgnoreNotFound(k8sClient.Update(ctx, claim))).To(Succeed())
			}
		}

		fixture.reconcile(env)

		pod := new(corev1.Pod)

		err := k8sClient.Get(ctx, types.NamespacedName{Name: workspaceobj.EnvironmentBuildName(env.Name), Namespace: fixture.namespace}, pod)
		if err != nil {
			return ""
		}

		return pod.UID
	}).ShouldNot(BeElementOf(types.UID(""), uid))

	return fixture.buildPod(env)
}

// endBuild ends the build Pod in phase with message as the termination
// message of its apply container.
func (fixture *environmentFixture) endBuild(env *workspacesv1alpha1.WorkspaceEnvironment, phase corev1.PodPhase, message string) {
	pod := new(corev1.Pod)
	Expect(k8sClient.Get(ctx, types.NamespacedName{Name: workspaceobj.EnvironmentBuildName(env.Name), Namespace: fixture.namespace}, pod)).To(Succeed())

	exitCode := int32(0)
	if phase == corev1.PodFailed {
		exitCode = 1
	}

	pod.Status.Phase = phase
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name:  rcplatform.BuildApplyContainerName,
		Image: pod.Spec.Containers[0].Image,
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: exitCode, Message: message}},
	}}
	Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())
}

// testGatedStep is a step gated to another OS, which a build skips.
const testGatedStep = "winget"

// testCUDAStep is the step of a build whose activation, that of CUDA
// packages, does not fit a termination log.
const testCUDAStep = "install-cuda"

// fakePodLogs stands in for the kubelet's container logs, which envtest
// lacks.
type fakePodLogs struct {
	log string
	err error
}

func (logs fakePodLogs) OpenContainerLog(context.Context, string, string, string) (io.ReadCloser, error) {
	if logs.err != nil {
		return nil, logs.err
	}

	return io.NopCloser(strings.NewReader(logs.log)), nil
}

// testPrefixEnvSpec is an EnvSpec with the pixi overlay py, and web when
// webMountPath is set, mounted at the given paths or at the default for "".
func testPrefixEnvSpec(pyMountPath, webMountPath string) string {
	overlay := func(name, mountPath string) string {
		entry := "  - name: " + name + "\n    kind: pixi\n"
		if mountPath != "" {
			entry += "    mountPath: " + mountPath + "\n"
		}

		return entry + "    files:\n      pixi.toml: |\n        [workspace]\n        name = \"" + name + "\"\n        channels = [\"conda-forge\"]\n        platforms = [\"linux-64\"]\n"
	}

	spec := "schemaVersion: envspec/v1\nplatform:\n  os: linux\n  arch: amd64\nbase:\n  image: registry.example.com/library/ubuntu:24.04\noverlays:\n" + overlay("py", pyMountPath)

	if webMountPath != "" {
		spec += overlay("web", webMountPath)
	}

	return spec
}

// testRuntimeEnvSpec is an EnvSpec whose runtime sets a variable, a PATH
// entry, a shell hook, and the working directory workdir unless it is "".
func testRuntimeEnvSpec(workdir string) string {
	spec := testUserSpaceEnvSpec + "runtime:\n  env:\n    HF_HOME:\n      type: literal\n      value: /home/agent/.cache/hf\n" +
		"  pathPrepend:\n    - /home/agent/.local/bin\n  shellHook: " + strconv.Quote(testHookScript) + "\n"
	if workdir != "" {
		spec += "  workdir: " + workdir + "\n"
	}

	return spec
}

func revisionNumbers(revisions []workspacesv1alpha1.EnvironmentRevision) []int64 {
	numbers := make([]int64, 0, len(revisions))
	for _, entry := range revisions {
		numbers = append(numbers, entry.Revision)
	}

	return numbers
}

func buildPodExists(fixture *environmentFixture, env *workspacesv1alpha1.WorkspaceEnvironment) bool {
	err := k8sClient.Get(ctx, types.NamespacedName{Name: workspaceobj.EnvironmentBuildName(env.Name), Namespace: fixture.namespace}, new(corev1.Pod))
	return err == nil
}

var _ = Describe("WorkspaceEnvironment revisions", func() {
	It("promote a commit with the pending EnvSpec and activation into an immutable revision", func() {
		fixture := newEnvironmentFixture()
		environment := fixture.createEnvironment("py", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.PathPrepend = []string{testCompanyPath}
			spec.ShellHooks = []workspacesv1alpha1.EnvironmentShellHook{{Name: "aliases", Script: testHookScript}}
		})
		fixture.readyRevision(environment)
		draft := fixture.commit(environment)
		fixture.writePendingCommit(environment, testUserSpaceEnvSpec, workspacesv1alpha1.EnvironmentActivation{
			Env:         []workspacesv1alpha1.EnvironmentVariable{{Name: "CONDA_PREFIX", Value: "/home/agent/proj/.pixi/envs/default"}},
			PathPrepend: []string{testPixiPath},
		})

		committed := fixture.reconcile(environment)

		Expect(committed.Status.CurrentRevision).To(Equal(int64(2)))
		Expect(committed.Status.CurrentVolumeClaimName).To(Equal(draft))
		entry := workspaceobj.FindEnvironmentRevision(committed.Status, 2)
		Expect(entry).NotTo(BeNil())
		Expect(entry.EnvSpecRef).To(Equal(&workspacesv1alpha1.LocalReference{Name: "py-rev-2"}))
		Expect(entry.EnvSpecDigest).To(Equal(workspaceobj.EnvironmentRevisionContent{EnvSpec: []byte(testUserSpaceEnvSpec)}.Digest()))
		Expect(entry.EnvSpecDigest).To(HavePrefix("sha256:"))
		Expect(entry.VolumeClaimName).To(Equal(draft))
		Expect(entry.Activation).To(Equal(&workspacesv1alpha1.EnvironmentActivation{
			Env:         []workspacesv1alpha1.EnvironmentVariable{{Name: "CONDA_PREFIX", Value: "/home/agent/proj/.pixi/envs/default"}},
			PathPrepend: []string{testPixiPath, testCompanyPath},
			ShellHooks:  []workspacesv1alpha1.EnvironmentActivationShellHook{{Name: "aliases", Script: testHookScript}},
		}), "the derived activation, then the spec's, with the hook body recorded")
		Expect(committed.Status.Activation).To(Equal(entry.Activation))
		// The pass after the promotion is persisted collects the revision it
		// replaced.
		Expect(workspaceobj.FindEnvironmentRevision(fixture.reconcile(environment).Status, 1)).To(BeNil(), "the blank revision it was drafted from holds nothing, and nothing pins it")

		revision, err := fixture.configMap("py-rev-2")
		Expect(err).NotTo(HaveOccurred())
		Expect(revision.Immutable).To(HaveValue(BeTrue()))
		Expect(metav1.IsControlledBy(revision, committed)).To(BeTrue())
		Expect(revision.Data[workspacesv1alpha1.EnvironmentEnvSpecKey]).To(Equal(testUserSpaceEnvSpec))

		_, err = fixture.configMap(workspacesv1alpha1.EnvironmentPendingCommitName(environment.Name))
		Expect(err).To(Satisfy(func(err error) bool { return client.IgnoreNotFound(err) == nil && err != nil }), "the pending commit is consumed")

		By("changing spec.shellHooks after the commit")

		changed := fixture.get(environment)
		changed.Spec.ShellHooks[0].Script = "alias ll='ls -la'"
		Expect(k8sClient.Update(ctx, changed)).To(Succeed())
		fixture.reconcile(environment)
		Expect(workspaceobj.FindEnvironmentRevision(fixture.get(environment).Status, 2).Activation.ShellHooks[0].Script).To(Equal(testHookScript), "a recorded revision keeps its hook body")
		systemReplay := meta.FindStatusCondition(fixture.get(environment).Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionSystemChangesNeedImage)
		Expect(systemReplay).NotTo(BeNil())
		Expect(systemReplay.Status).To(Equal(metav1.ConditionFalse), "the EnvSpec changes nothing outside the home")
	})

	It("inherits the EnvSpec and derived activation of the previous revision on a commit without a pending ConfigMap", func() {
		fixture := newEnvironmentFixture()
		environment := fixture.createEnvironment("node", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.PathPrepend = []string{testCompanyPath}
		})
		fixture.readyRevision(environment)
		Expect(fixture.get(environment).Status.Revisions).To(HaveLen(1), "the first revision is recorded")
		fixture.commit(environment)
		fixture.writePendingCommit(environment, testUserSpaceEnvSpec, workspacesv1alpha1.EnvironmentActivation{PathPrepend: []string{testPixiPath}})
		fixture.reconcile(environment)

		draft := fixture.commit(environment)
		committed := fixture.reconcile(environment)

		Expect(committed.Status.CurrentRevision).To(Equal(int64(3)))
		previous, entry := workspaceobj.FindEnvironmentRevision(committed.Status, 2), workspaceobj.FindEnvironmentRevision(committed.Status, 3)
		Expect(entry).NotTo(BeNil())
		Expect(entry.VolumeClaimName).To(Equal(draft))
		Expect(entry.EnvSpecRef).To(Equal(&workspacesv1alpha1.LocalReference{Name: "node-rev-3"}), "the revision owns its own copy")
		Expect(entry.EnvSpecDigest).To(Equal(previous.EnvSpecDigest))
		Expect(entry.Activation.PathPrepend).To(Equal([]string{testPixiPath, testCompanyPath}), "spec.pathPrepend is added once, not again on top of the previous revision's")

		revision, err := fixture.configMap("node-rev-3")
		Expect(err).NotTo(HaveOccurred())
		Expect(revision.Data[workspacesv1alpha1.EnvironmentEnvSpecKey]).To(Equal(testUserSpaceEnvSpec))
	})

	It("builds spec.envSpec once and skips the replay while the digest is unchanged", func() {
		fixture := newEnvironmentFixture()
		source := &corev1.ConfigMap{
			Name: "py-envspec", Namespace: fixture.namespace,
			Data: map[string]string{workspacesv1alpha1.EnvironmentEnvSpecKey: testUserSpaceEnvSpec},
		}
		Expect(k8sClient.Create(ctx, source)).To(Succeed())

		environment := fixture.createEnvironment("declared", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{ConfigMapRef: corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: source.Name},
				Key:                  workspacesv1alpha1.EnvironmentEnvSpecKey,
			}}
			spec.BuildSecretRefs = []workspacesv1alpha1.EnvironmentBuildSecretReference{{ID: "pip-token", SecretName: "pip", Key: "value"}}
		})

		building := fixture.reconcile(environment)

		Expect(building.Status.CurrentVolumeClaimName).To(BeEmpty(), "an EnvSpec environment starts from its first build, not a blank volume")
		Expect(building.Status.Build).NotTo(BeNil())
		Expect(building.Status.Build.Phase).To(Equal(workspacesv1alpha1.EnvironmentBuildPhasePending))
		Expect(building.Status.Build.PodName).To(Equal("declared-build"))
		built := meta.FindStatusCondition(building.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt)
		Expect(built).NotTo(BeNil())
		Expect(built.Reason).To(Equal(workspacesv1alpha1.EnvironmentReasonBuilding))

		config, err := fixture.configMap("declared-build")
		Expect(err).NotTo(HaveOccurred())

		var apply builder.Config
		Expect(json.Unmarshal([]byte(config.Data[rcplatform.BuildApplyConfigKey]), &apply)).To(Succeed())
		Expect(apply.Validate()).To(Succeed(), "rc-kube env apply accepts the rendered config")
		Expect(apply.BuildSecretFiles).To(Equal(map[string]string{"pip-token": "/run/rc/build/secrets/pip-token"}))
		Expect(apply.HomeDir).To(Equal("/home/agent"))
		Expect(apply.ToolDataDir).To(BeEmpty(), "a Home environment installs its tools where mise does by default, in the home")

		fixture.finishBuild(environment, builder.ApplyResult{
			Steps: []report.BuildStepSummary{
				{Name: "hf-home", Status: report.StepStatusCompleted},
				{Name: testGatedStep, Status: report.StepStatusSkipped},
			},
			Activation: builder.Activation{PathPrepend: []string{testPixiPath}},
		})
		promoted := fixture.reconcile(environment)

		Expect(promoted.Status.CurrentRevision).To(Equal(int64(1)))
		entry := workspaceobj.FindEnvironmentRevision(promoted.Status, 1)
		Expect(entry).NotTo(BeNil())
		Expect(entry.EnvSpecDigest).To(Equal(workspaceobj.EnvironmentRevisionContent{EnvSpec: []byte(testUserSpaceEnvSpec)}.Digest()))
		Expect(entry.VolumeClaimName).To(Equal("environment-declared-build-1"))
		Expect(entry.Activation.PathPrepend).To(Equal([]string{testPixiPath}))
		Expect(promoted.Status.Build.Phase).To(Equal(workspacesv1alpha1.EnvironmentBuildPhaseSucceeded))
		Expect(promoted.Status.Build.Steps).To(Equal([]workspacesv1alpha1.EnvironmentBuildStep{
			{Name: "hf-home", Status: workspacesv1alpha1.EnvironmentBuildStepStatusCompleted},
			{Name: testGatedStep, Status: workspacesv1alpha1.EnvironmentBuildStepStatusSkipped},
		}), "a step gated to another OS is reported as skipped")
		Expect(meta.IsStatusConditionTrue(promoted.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt)).To(BeTrue())
		Expect(buildPodExists(fixture, environment)).To(BeTrue(), "the finished build Pod is kept for its logs until the next build")
		Expect(promoted.Status.Build.EnvSpecDigest).To(Equal(entry.EnvSpecDigest), "a client tells this build from an earlier one")
		fixture.bind(entry.VolumeClaimName)
		Expect(meta.IsStatusConditionTrue(fixture.reconcile(environment).Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady)).To(BeTrue())

		By("writing the same EnvSpec back, as rcctl env commit does")
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(source), source)).To(Succeed())
		source.Labels = map[string]string{"example.com/written-back": testTrueValue}
		Expect(k8sClient.Update(ctx, source)).To(Succeed())

		unchanged := fixture.reconcile(environment)
		Expect(fixture.get(environment).Status.Build.PodName).To(Equal("declared-build"), "an unchanged digest is not replayed")
		Expect(unchanged.Status.CurrentRevision).To(Equal(int64(1)))
		Expect(meta.FindStatusCondition(unchanged.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt).Reason).To(Equal(workspacesv1alpha1.EnvironmentReasonEnvSpecCurrent))

		By("changing the EnvSpec")
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(source), source)).To(Succeed())
		source.Data[workspacesv1alpha1.EnvironmentEnvSpecKey] = testUserSpaceEnvSpec + "    - name: more\n      run: true\n"
		Expect(k8sClient.Update(ctx, source)).To(Succeed())
		fixture.reconcile(environment)
		rebuilding := fixture.reconcile(environment)
		Expect(rebuilding.Status.Build.EnvSpecDigest).NotTo(Equal(entry.EnvSpecDigest), "a new digest is replayed")
		Expect(buildPodExists(fixture, environment)).To(BeTrue())
		Expect(meta.FindStatusCondition(rebuilding.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt).Message).To(
			ContainSubstring("starts from blank storage, so files that only revision 1 holds are not in the new revision"), "a replay never drops files silently")
	})

	It("builds the overlays of a Prefix environment inside its directory and rejects an overlay mounted outside it", func() {
		fixture := newEnvironmentFixture()
		source := &corev1.ConfigMap{
			Name: "tools-envspec", Namespace: fixture.namespace,
			Data: map[string]string{workspacesv1alpha1.EnvironmentEnvSpecKey: testPrefixEnvSpec("", "/opt/rc/envs/tools/web")},
		}
		Expect(k8sClient.Create(ctx, source)).To(Succeed())

		environment := fixture.createEnvironment("tools", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.Scope = workspacesv1alpha1.EnvironmentScopePrefix
			spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{ConfigMapRef: corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: source.Name},
				Key:                  workspacesv1alpha1.EnvironmentEnvSpecKey,
			}}
		})

		fixture.reconcile(environment)

		config, err := fixture.configMap("tools-build")
		Expect(err).NotTo(HaveOccurred())

		var apply builder.Config
		Expect(json.Unmarshal([]byte(config.Data[rcplatform.BuildApplyConfigKey]), &apply)).To(Succeed())
		Expect(apply.Validate()).To(Succeed(), "rc-kube env apply accepts the rendered config")
		Expect(apply.EnvSpec.Overlays).To(HaveLen(2))
		Expect(apply.EnvSpec.Overlays[0].MountPath).To(Equal("/opt/rc/envs/tools/py"), "an overlay without mountPath goes into the directory where the build Pod mounts the volume")
		Expect(apply.EnvSpec.Overlays[1].MountPath).To(Equal("/opt/rc/envs/tools/web"))
		Expect(apply.ToolDataDir).To(Equal("/opt/rc/envs/tools/.tools"), "a Prefix environment installs its tools into the prefix")

		pod := new(corev1.Pod)
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "tools-build", Namespace: fixture.namespace}, pod)).To(Succeed())
		Expect(pod.Spec.Containers[0].VolumeMounts).To(ContainElement(HaveField("MountPath", "/opt/rc/envs/tools")))

		By("declaring an overlay outside the environment's directory")

		outside := fixture.createEnvironment("outside", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.Scope = workspacesv1alpha1.EnvironmentScopePrefix
			spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{ConfigMapRef: corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "outside-envspec"},
				Key:                  workspacesv1alpha1.EnvironmentEnvSpecKey,
			}}
		})
		Expect(k8sClient.Create(ctx, &corev1.ConfigMap{
			Name: "outside-envspec", Namespace: fixture.namespace,
			Data: map[string]string{workspacesv1alpha1.EnvironmentEnvSpecKey: testPrefixEnvSpec("/opt/rc/envs/py", "")},
		})).To(Succeed())

		rejected := fixture.reconcile(outside)

		Expect(buildPodExists(fixture, outside)).To(BeFalse(), "a build that cannot write its overlay never starts")

		built := meta.FindStatusCondition(rejected.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt)
		Expect(built).NotTo(BeNil())
		Expect(built.Status).To(Equal(metav1.ConditionFalse))
		Expect(built.Reason).To(Equal(workspacesv1alpha1.EnvironmentReasonOverlayOutsidePrefix))
		Expect(built.Message).To(Equal("The EnvSpec cannot be built: overlay py is mounted at /opt/rc/envs/py, outside /opt/rc/envs/outside, where the Prefix environment outside is mounted; leave its mountPath unset or put it under /opt/rc/envs/outside"))
	})

	It("reports the error of a build that failed outside a step", func() {
		fixture := newEnvironmentFixture()
		Expect(k8sClient.Create(ctx, &corev1.ConfigMap{
			Name: "failing-envspec", Namespace: fixture.namespace,
			Data: map[string]string{workspacesv1alpha1.EnvironmentEnvSpecKey: testUserSpaceEnvSpec},
		})).To(Succeed())
		environment := fixture.createEnvironment("failing", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{ConfigMapRef: corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "failing-envspec"},
				Key:                  workspacesv1alpha1.EnvironmentEnvSpecKey,
			}}
		})
		fixture.reconcile(environment)

		fixture.failBuild(environment, builder.ApplyResult{Error: "overlay tools: mkdir /opt/rc/envs/tools: permission denied"})
		failed := fixture.reconcile(environment)

		built := meta.FindStatusCondition(failed.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt)
		Expect(built).NotTo(BeNil())
		Expect(built.Reason).To(Equal(workspacesv1alpha1.EnvironmentReasonBuildFailed))
		Expect(built.Message).To(Equal("The build Pod failed: overlay tools: mkdir /opt/rc/envs/tools: permission denied"))

		By("failing with an error longer than a condition should carry")

		long := fixture.createEnvironment("long", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.EnvSpec = environment.Spec.EnvSpec
		})
		fixture.reconcile(long)
		fixture.failBuild(long, builder.ApplyResult{Error: strings.Repeat("x", 4000)})
		failed = fixture.reconcile(long)

		built = meta.FindStatusCondition(failed.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt)
		Expect(len(built.Message)).To(BeNumerically("<=", len("The build Pod failed: ")+workspaceobj.MaxBuildErrorMessageLength))
		Expect(built.Message).To(HaveSuffix("..."))
	})

	It("reports the log tail of a failed step on Built and Ready until a new build starts", func() {
		fixture := newEnvironmentFixture()
		source := &corev1.ConfigMap{
			Name: "step-envspec", Namespace: fixture.namespace,
			Data: map[string]string{workspacesv1alpha1.EnvironmentEnvSpecKey: testUserSpaceEnvSpec},
		}
		Expect(k8sClient.Create(ctx, source)).To(Succeed())

		environment := fixture.createEnvironment("step", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{ConfigMapRef: corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: source.Name},
				Key:                  workspacesv1alpha1.EnvironmentEnvSpecKey,
			}}
		})
		awaiting := fixture.reconcile(environment)
		Expect(meta.FindStatusCondition(awaiting.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady).Reason).To(Equal("AwaitingBuild"))

		fixture.failBuild(environment, builder.ApplyResult{
			Steps: []report.BuildStepSummary{{Name: "overlay-tools", Status: report.StepStatusFailed}},
			FailedStep: &report.FailedStep{
				Name:    "overlay-tools",
				Error:   "exit status 1",
				LogTail: "resolving jq\nerror: no matching package found for jq",
			},
		})
		failed := fixture.reconcile(environment)

		message := "Step overlay-tools failed: resolving jq\nerror: no matching package found for jq"
		built := meta.FindStatusCondition(failed.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt)
		Expect(built.Reason).To(Equal(workspacesv1alpha1.EnvironmentReasonBuildFailed))
		Expect(built.Message).To(Equal(message))

		ready := meta.FindStatusCondition(failed.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady)
		Expect(ready.Status).To(Equal(metav1.ConditionFalse))
		Expect(ready.Reason).To(Equal(workspacesv1alpha1.EnvironmentReasonBuildFailed), "the first revision is not being built anymore")
		Expect(ready.Message).To(Equal(message))

		By("changing the EnvSpec, which starts a new build")
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(source), source)).To(Succeed())
		source.Data[workspacesv1alpha1.EnvironmentEnvSpecKey] = testUserSpaceEnvSpec + "    - name: more\n      run: true\n"
		Expect(k8sClient.Update(ctx, source)).To(Succeed())
		fixture.reconcile(environment)
		fixture.reconcile(environment)
		// Stand in for the PVC protection controller, which envtest lacks.
		claim := new(corev1.PersistentVolumeClaim)

		err := k8sClient.Get(ctx, types.NamespacedName{Name: "environment-step-build-1", Namespace: fixture.namespace}, claim)
		if err == nil {
			claim.Finalizers = nil
			Expect(k8sClient.Update(ctx, claim)).To(Succeed())
		}

		Eventually(func() string {
			current := fixture.reconcile(environment)
			return meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady).Reason
		}).Should(Equal("AwaitingBuild"))
	})

	It("reads an activation too large for the termination log from the end of the build Pod's log", func() {
		fixture := newEnvironmentFixture()
		Expect(k8sClient.Create(ctx, &corev1.ConfigMap{
			Name: "cuda-envspec", Namespace: fixture.namespace,
			Data: map[string]string{workspacesv1alpha1.EnvironmentEnvSpecKey: testUserSpaceEnvSpec},
		})).To(Succeed())
		environment := fixture.createEnvironment("cuda", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{ConfigMapRef: corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "cuda-envspec"},
				Key:                  workspacesv1alpha1.EnvironmentEnvSpecKey,
			}}
		})
		fixture.reconcile(environment)

		env := make(map[string]string, 100)
		for index := range 100 {
			env[fmt.Sprintf("CUDA_VARIABLE_%03d", index)] = "/opt/rc/envs/cuda/.pixi/envs/default/" + strings.Repeat("x", 40)
		}

		record, err := json.Marshal(report.ApplyResultRecord{ApplyResult: &report.ApplyResult{
			Steps:      []report.BuildStepSummary{{Name: testCUDAStep, Status: report.StepStatusCompleted}},
			Activation: report.Activation{Env: env, PathPrepend: []string{testPixiPath}},
		}})
		Expect(err).NotTo(HaveOccurred())

		By("failing to read the log")

		fixture.reconciler.PodLogs = fakePodLogs{err: errors.New("the kubelet is unreachable")}
		fixture.finishBuild(environment, report.ApplyTerminationLog{
			Steps:           []report.BuildStepSummary{{Name: testCUDAStep, Status: report.StepStatusCompleted}},
			ActivationInLog: true,
		})
		_, err = fixture.reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(environment)})
		Expect(err).To(HaveOccurred(), "the controller retries")

		unread := fixture.get(environment)
		Expect(unread.Status.CurrentRevision).To(BeZero(), "a revision without its activation is never recorded")
		built := meta.FindStatusCondition(unread.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt)
		Expect(built.Status).To(Equal(metav1.ConditionFalse))
		Expect(built.Message).To(ContainSubstring("the kubelet is unreachable"))

		By("reading it")

		fixture.reconciler.PodLogs = fakePodLogs{log: "{\"phase\":\"apply\"}\nstep output\n" + string(record) + "\n"}
		promoted := fixture.reconcile(environment)

		Expect(promoted.Status.CurrentRevision).To(Equal(int64(1)))
		entry := workspaceobj.FindEnvironmentRevision(promoted.Status, 1)
		Expect(entry.Activation.Env).To(HaveLen(100))
		Expect(entry.Activation.PathPrepend).To(Equal([]string{testPixiPath}))
	})

	It("reports the exit code without copying fallback output into Built and Ready", func() {
		fixture := newEnvironmentFixture()
		Expect(k8sClient.Create(ctx, &corev1.ConfigMap{
			Name: "crash-envspec", Namespace: fixture.namespace,
			Data: map[string]string{workspacesv1alpha1.EnvironmentEnvSpecKey: testUserSpaceEnvSpec},
		})).To(Succeed())
		environment := fixture.createEnvironment("crash", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{ConfigMapRef: corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "crash-envspec"},
				Key:                  workspacesv1alpha1.EnvironmentEnvSpecKey,
			}}
		})
		fixture.reconcile(environment)

		// FallbackToLogsOnError puts the end of the log into the termination
		// message of a container that wrote no termination log.
		fixture.endBuild(environment, corev1.PodFailed, "{\"phase\":\"apply\"}\nrc-kube: error: read config: open /run/rc/build/config/apply.json: no such file or directory\n")
		failed := fixture.reconcile(environment)

		built := meta.FindStatusCondition(failed.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt)
		Expect(built.Reason).To(Equal(workspacesv1alpha1.EnvironmentReasonBuildFailed))
		Expect(built.Message).To(Equal("The build Pod failed: the apply container exited with code 1"))
		Expect(meta.FindStatusCondition(failed.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady).Message).To(Equal(built.Message))
	})

	It("reports a failed build of an Environment that only has its blank revision, and collects that revision once a build succeeds", func() {
		fixture := newEnvironmentFixture()
		environment := fixture.createEnvironment("later", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.Scope = workspacesv1alpha1.EnvironmentScopePrefix
			spec.OS = corev1.Linux
		})
		fixture.readyRevision(environment)
		blank := fixture.get(environment)
		Expect(blank.Status.CurrentRevision).To(Equal(int64(1)))
		blankClaim := blank.Status.CurrentVolumeClaimName

		By("building an EnvSpec that fails")

		source := &corev1.ConfigMap{
			Name: "later-envspec", Namespace: fixture.namespace,
			Data: map[string]string{workspacesv1alpha1.EnvironmentEnvSpecKey: testUserSpaceEnvSpec},
		}
		Expect(k8sClient.Create(ctx, source)).To(Succeed())

		current := fixture.get(environment)
		current.Spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{ConfigMapRef: corev1.ConfigMapKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: source.Name},
			Key:                  workspacesv1alpha1.EnvironmentEnvSpecKey,
		}}
		Expect(k8sClient.Update(ctx, current)).To(Succeed())
		fixture.reconcile(environment)
		fixture.failBuild(environment, builder.ApplyResult{Error: "mise ERROR xcodegen is not available on linux"})
		failed := fixture.reconcile(environment)

		ready := meta.FindStatusCondition(failed.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady)
		Expect(ready.Status).To(Equal(metav1.ConditionFalse), "the blank revision is not what the EnvSpec declares")
		Expect(ready.Reason).To(Equal(workspacesv1alpha1.EnvironmentReasonBuildFailed))
		Expect(ready.Message).To(ContainSubstring("mise ERROR xcodegen is not available on linux"))

		By("building it")
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(source), source)).To(Succeed())
		source.Data[workspacesv1alpha1.EnvironmentEnvSpecKey] = testUserSpaceEnvSpec + "    - name: more\n      run: true\n"
		Expect(k8sClient.Update(ctx, source)).To(Succeed())

		failedDigest := failed.Status.Build.EnvSpecDigest
		Eventually(func() string {
			// Stand in for the PVC protection controller, which envtest lacks.
			claims := new(corev1.PersistentVolumeClaimList)
			Expect(k8sClient.List(ctx, claims, client.InNamespace(fixture.namespace))).To(Succeed())

			for index := range claims.Items {
				if claim := &claims.Items[index]; claim.DeletionTimestamp != nil && len(claim.Finalizers) > 0 {
					claim.Finalizers = nil
					Expect(client.IgnoreNotFound(k8sClient.Update(ctx, claim))).To(Succeed())
				}
			}

			return fixture.reconcile(environment).Status.Build.EnvSpecDigest
		}).ShouldNot(Equal(failedDigest), "the changed EnvSpec starts a new build")
		fixture.finishBuild(environment, builder.ApplyResult{Steps: []report.BuildStepSummary{{Name: testCUDAStep, Status: report.StepStatusCompleted}}})
		Expect(fixture.reconcile(environment).Status.CurrentRevision).To(Equal(int64(2)))
		// The pass after the promotion is persisted collects the revision it
		// replaced.
		built := fixture.reconcile(environment)

		Expect(built.Status.CurrentRevision).To(Equal(int64(2)))
		Expect(revisionNumbers(built.Status.Revisions)).To(Equal([]int64{2}), "nothing pins the blank revision, so it is collected once the promotion is persisted")

		claim := new(corev1.PersistentVolumeClaim)
		err := k8sClient.Get(ctx, types.NamespacedName{Name: blankClaim, Namespace: fixture.namespace}, claim)
		Expect(apierrors.IsNotFound(err) || claim.DeletionTimestamp != nil).To(BeTrue(), "the blank revision's volume is deleted")
	})

	It("retries a failed build of the same EnvSpec when spec.buildRequest increases, and never a build that succeeded", func() {
		fixture := newEnvironmentFixture()
		Expect(k8sClient.Create(ctx, &corev1.ConfigMap{
			Name: "retry-envspec", Namespace: fixture.namespace,
			Data: map[string]string{workspacesv1alpha1.EnvironmentEnvSpecKey: testUserSpaceEnvSpec},
		})).To(Succeed())
		environment := fixture.createEnvironment("retry", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{ConfigMapRef: corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "retry-envspec"},
				Key:                  workspacesv1alpha1.EnvironmentEnvSpecKey,
			}}
		})
		fixture.reconcile(environment)
		fixture.failBuild(environment, builder.ApplyResult{Error: "mise ERROR xcodegen is not available on linux"})
		failed := fixture.reconcile(environment)
		first := fixture.buildPod(environment)

		Expect(meta.FindStatusCondition(failed.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt).Message).NotTo(ContainSubstring("retr"), "a failure that is not transient is not retried")
		Expect(fixture.reconcile(environment).Status.Build.Phase).To(Equal(workspacesv1alpha1.EnvironmentBuildPhaseFailed))
		Expect(fixture.buildPod(environment).UID).To(Equal(first.UID), "the same EnvSpec is not rebuilt by itself")

		By("requesting a retry")

		current := fixture.get(environment)
		current.Spec.BuildRequest = 1
		Expect(k8sClient.Update(ctx, current)).To(Succeed())

		retried := fixture.awaitNewBuild(environment, first.UID)
		building := fixture.get(environment)
		Expect(building.Status.Build.Request).To(Equal(int64(1)))
		Expect(building.Status.Build.Attempt).To(Equal(int32(1)))
		Expect(retried.Annotations[workspaceobj.EnvironmentBuildRequestAnnotation]).To(Equal("1"))
		fixture.finishBuild(environment, builder.ApplyResult{Steps: []report.BuildStepSummary{{Name: "seed", Status: report.StepStatusCompleted}}})
		built := fixture.reconcile(environment)
		Expect(built.Status.CurrentRevision).To(Equal(int64(1)))

		By("requesting another build of the EnvSpec that succeeded")

		current = fixture.get(environment)
		current.Spec.BuildRequest = 2
		Expect(k8sClient.Update(ctx, current)).To(Succeed())

		unchanged := fixture.reconcile(environment)
		Expect(unchanged.Status.CurrentRevision).To(Equal(int64(1)), "a build that succeeded is not repeated")
		Expect(meta.FindStatusCondition(unchanged.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt).Reason).To(Equal(workspacesv1alpha1.EnvironmentReasonEnvSpecCurrent))
	})

	It("retries a failure that looks transient automatically, after a backoff and a bounded number of times", func() {
		fixture := newEnvironmentFixture()
		Expect(k8sClient.Create(ctx, &corev1.ConfigMap{
			Name: "flaky-envspec", Namespace: fixture.namespace,
			Data: map[string]string{workspacesv1alpha1.EnvironmentEnvSpecKey: testUserSpaceEnvSpec},
		})).To(Succeed())
		environment := fixture.createEnvironment("flaky", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{ConfigMapRef: corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "flaky-envspec"},
				Key:                  workspacesv1alpha1.EnvironmentEnvSpecKey,
			}}
		})
		fixture.reconcile(environment)

		broken := builder.ApplyResult{
			Steps: []report.BuildStepSummary{{Name: testFailedBuildStep, Status: report.StepStatusFailed}},
			FailedStep: &report.FailedStep{
				Name:    testFailedBuildStep,
				Error:   "exit status 1",
				LogTail: "Failed to download primary link https://example.com/dotnet-sdk.tar.gz\ncurl: (56) GnuTLS recv error (-110): The TLS connection was non-properly terminated.",
			},
		}

		By("failing just now, within the backoff")
		fixture.failBuildAt(environment, broken, time.Now())
		_, err := fixture.reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(environment)})
		Expect(err).NotTo(HaveOccurred())

		waiting := fixture.get(environment)
		first := fixture.buildPod(environment)

		Expect(meta.FindStatusCondition(waiting.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt).Message).To(
			And(ContainSubstring("curl: (56)"), ContainSubstring("retried automatically"), ContainSubstring("attempt 2 of 3")))

		By("failing long enough ago")

		for attempt := int32(2); attempt <= environmentbuild.MaxAttempts; attempt++ {
			fixture.failBuildAt(environment, broken, time.Now().Add(-time.Hour))
			pod := fixture.awaitNewBuild(environment, first.UID)
			Expect(pod.Annotations[workspaceobj.EnvironmentBuildAttemptAnnotation]).To(Equal(strconv.Itoa(int(attempt))))
			Expect(fixture.get(environment).Status.Build.Attempt).To(Equal(attempt))

			first = pod
		}

		fixture.failBuildAt(environment, broken, time.Now().Add(-time.Hour))
		exhausted := fixture.reconcile(environment)
		Expect(fixture.buildPod(environment).UID).To(Equal(first.UID), "the attempts are bounded")
		Expect(meta.FindStatusCondition(exhausted.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt).Message).To(
			ContainSubstring(fmt.Sprintf("after %d attempts", environmentbuild.MaxAttempts)))
	})

	It("keeps the end of a long step log", func() {
		result := workspaceobj.EnvironmentBuildResult{Apply: &report.ApplyResult{FailedStep: &report.FailedStep{
			Name:    "setup",
			LogTail: strings.Repeat("x", 2*workspaceobj.MaxBuildErrorMessageLength) + "the last line",
		}}}

		message := result.FailedStepMessage()

		Expect(message).To(HavePrefix("Step setup failed: ..."))
		Expect(message).To(HaveSuffix("the last line"))
		Expect(len(message)).To(BeNumerically("<=", len("Step setup failed: ...")+workspaceobj.MaxBuildErrorMessageLength))
	})

	It("activates the EnvSpec's runtime on the commit and the build paths and rejects what activation cannot honor", func() {
		fixture := newEnvironmentFixture()
		environment := fixture.createEnvironment("runtime", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.PathPrepend = []string{testCompanyPath}
		})
		fixture.readyRevision(environment)
		fixture.commit(environment)
		fixture.writePendingCommit(environment, testRuntimeEnvSpec(""), workspacesv1alpha1.EnvironmentActivation{
			PathPrepend: []string{testPixiPath},
		})

		committed := fixture.reconcile(environment)

		Expect(workspaceobj.FindEnvironmentRevision(committed.Status, 2).Activation).To(Equal(&workspacesv1alpha1.EnvironmentActivation{
			Env:         []workspacesv1alpha1.EnvironmentVariable{{Name: "HF_HOME", Value: "/home/agent/.cache/hf"}},
			PathPrepend: []string{testPixiPath, "/home/agent/.local/bin", testCompanyPath},
			ShellHooks:  []workspacesv1alpha1.EnvironmentActivationShellHook{{Name: "envspec", Script: testHookScript}},
		}), "derived, then the EnvSpec's runtime, then spec")

		By("building the same EnvSpec from spec.envSpec")
		Expect(k8sClient.Create(ctx, &corev1.ConfigMap{
			Name: "built-envspec", Namespace: fixture.namespace,
			Data: map[string]string{workspacesv1alpha1.EnvironmentEnvSpecKey: testRuntimeEnvSpec("")},
		})).To(Succeed())
		built := fixture.createEnvironment("built", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{ConfigMapRef: corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "built-envspec"},
				Key:                  workspacesv1alpha1.EnvironmentEnvSpecKey,
			}}
		})
		fixture.reconcile(built)
		fixture.finishBuild(built, builder.ApplyResult{})
		promoted := fixture.reconcile(built)
		Expect(workspaceobj.FindEnvironmentRevision(promoted.Status, 1).Activation).To(Equal(&workspacesv1alpha1.EnvironmentActivation{
			Env:         []workspacesv1alpha1.EnvironmentVariable{{Name: "HF_HOME", Value: "/home/agent/.cache/hf"}},
			PathPrepend: []string{"/home/agent/.local/bin"},
			ShellHooks:  []workspacesv1alpha1.EnvironmentActivationShellHook{{Name: "envspec", Script: testHookScript}},
		}))

		By("committing an EnvSpec whose runtime sets a working directory")
		fixture.commit(environment)
		fixture.writePendingCommit(environment, testRuntimeEnvSpec("/workspace/proj"), workspacesv1alpha1.EnvironmentActivation{})
		rejected := fixture.reconcile(environment)
		rejection := meta.FindStatusCondition(rejected.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionCommitted)
		Expect(rejection.Reason).To(Equal(workspaceobj.ReasonUnsupportedRuntime))
		Expect(rejection.Message).To(ContainSubstring("runtime.workdir"))
		Expect(rejected.Status.CurrentRevision).To(Equal(int64(2)), "nothing is committed")

		By("building an EnvSpec whose runtime sets a working directory")
		Expect(k8sClient.Create(ctx, &corev1.ConfigMap{
			Name: "workdir-envspec", Namespace: fixture.namespace,
			Data: map[string]string{workspacesv1alpha1.EnvironmentEnvSpecKey: testRuntimeEnvSpec("/workspace/proj")},
		})).To(Succeed())
		workdir := fixture.createEnvironment("workdir", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{ConfigMapRef: corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "workdir-envspec"},
				Key:                  workspacesv1alpha1.EnvironmentEnvSpecKey,
			}}
		})
		refused := fixture.reconcile(workdir)
		Expect(buildPodExists(fixture, workdir)).To(BeFalse())

		condition := meta.FindStatusCondition(refused.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt)
		Expect(condition.Reason).To(Equal(workspaceobj.ReasonUnsupportedRuntime))
		Expect(condition.Message).To(ContainSubstring("runtime.workdir"))
	})

	It("reports a build that left the prefix empty and edits a Prefix environment at its prefix", func() {
		fixture := newEnvironmentFixture()
		Expect(k8sClient.Create(ctx, &corev1.ConfigMap{
			Name: "empty-envspec", Namespace: fixture.namespace,
			Data: map[string]string{workspacesv1alpha1.EnvironmentEnvSpecKey: testUserSpaceEnvSpec},
		})).To(Succeed())
		environment := fixture.createEnvironment("empty", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.Scope = workspacesv1alpha1.EnvironmentScopePrefix
			spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{ConfigMapRef: corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "empty-envspec"},
				Key:                  workspacesv1alpha1.EnvironmentEnvSpecKey,
			}}
		})
		fixture.reconcile(environment)

		fixture.failBuild(environment, report.ApplyResult{
			FailureReason: report.ApplyFailureReasonEmptyPrefix,
			Error:         "the EnvSpec left the Prefix environment's directory empty: /opt/rc/envs/empty",
		})
		failed := fixture.reconcile(environment)

		built := meta.FindStatusCondition(failed.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt)
		Expect(built.Status).To(Equal(metav1.ConditionFalse))
		Expect(built.Reason).To(Equal(workspacesv1alpha1.EnvironmentReasonEmptyPrefix))
		Expect(built.Message).To(ContainSubstring("/opt/rc/envs/empty"))

		By("editing a Prefix environment")

		pod, err := environmentEditorPod(fixture.get(environment), "environment-empty-draft-1")
		Expect(err).NotTo(HaveOccurred())
		Expect(pod.Spec.Containers[0].Env).To(ContainElement(corev1.EnvVar{Name: processwire.PrefixVariable, Value: "/opt/rc/envs/empty"}))
		Expect(pod.Spec.Containers[0].VolumeMounts).To(ContainElement(HaveField("MountPath", "/opt/rc/envs/empty")))
	})

	It("writes a committed EnvSpec back to spec.envSpec so it is never replayed stale", func() {
		fixture := newEnvironmentFixture()
		source := &corev1.ConfigMap{
			Name: "declared-envspec", Namespace: fixture.namespace,
			Data: map[string]string{workspacesv1alpha1.EnvironmentEnvSpecKey: testUserSpaceEnvSpec},
		}
		Expect(k8sClient.Create(ctx, source)).To(Succeed())

		declared := fixture.createEnvironment("declared", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{ConfigMapRef: corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: source.Name},
				Key:                  workspacesv1alpha1.EnvironmentEnvSpecKey,
			}}
		})
		fixture.reconcile(declared)
		fixture.finishBuild(declared, builder.ApplyResult{})
		fixture.reconcile(declared)
		fixture.bind(fixture.get(declared).Status.CurrentVolumeClaimName)

		edited := testUserSpaceEnvSpec + "    - name: edited\n      run: true\n"

		fixture.commit(declared)
		fixture.writePendingCommit(declared, edited, workspacesv1alpha1.EnvironmentActivation{})
		committed := fixture.reconcile(declared)
		fixture.reconcile(declared)

		Expect(committed.Status.CurrentRevision).To(Equal(int64(2)))
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(source), source)).To(Succeed())
		Expect(source.Data[workspacesv1alpha1.EnvironmentEnvSpecKey]).To(Equal(edited), "the source holds what was committed")
		Expect(meta.FindStatusCondition(fixture.get(declared).Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt).Reason).To(Equal(workspacesv1alpha1.EnvironmentReasonEnvSpecCurrent), "the committed EnvSpec is not replayed")

		By("committing an Environment without spec.envSpec")

		edit := fixture.createEnvironment("edit", nil)
		fixture.readyRevision(edit)
		fixture.commit(edit)
		fixture.writePendingCommit(edit, edited, workspacesv1alpha1.EnvironmentActivation{})
		fixture.reconcile(edit)
		fixture.reconcile(edit)

		current := fixture.get(edit)
		Expect(current.Spec.EnvSpec).NotTo(BeNil(), "the commit names the ConfigMap it wrote")
		written, err := fixture.configMap(current.Spec.EnvSpec.ConfigMapRef.Name)
		Expect(err).NotTo(HaveOccurred())
		Expect(written.Data[current.Spec.EnvSpec.ConfigMapRef.Key]).To(Equal(edited))
		Expect(buildPodExists(fixture, edit)).To(BeFalse())
	})

	It("refuses to write a committed EnvSpec into a ConfigMap of that name it does not own", func() {
		fixture := newEnvironmentFixture()
		environment := fixture.createEnvironment("taken", nil)
		foreign := &corev1.ConfigMap{
			Name: workspacesv1alpha1.EnvironmentEnvSpecName("taken"), Namespace: fixture.namespace,
			Data: map[string]string{"settings": "someone else's"},
		}
		Expect(k8sClient.Create(ctx, foreign)).To(Succeed())
		fixture.readyRevision(environment)
		fixture.commit(environment)
		fixture.writePendingCommit(environment, testUserSpaceEnvSpec, workspacesv1alpha1.EnvironmentActivation{})

		refused := fixture.reconcile(environment)

		committed := meta.FindStatusCondition(refused.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionCommitted)
		Expect(committed.Reason).To(Equal(workspacesv1alpha1.EnvironmentReasonEnvSpecConflict))
		Expect(workspacesv1alpha1.IsEnvironmentCommitRejection(committed.Reason)).To(BeTrue(), "rcctl env commit stops waiting")
		Expect(refused.Status.CurrentRevision).To(Equal(int64(1)), "nothing is committed")
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(foreign), foreign)).To(Succeed())
		Expect(foreign.Data).To(Equal(map[string]string{"settings": "someone else's"}), "the ConfigMap is left alone")
		Expect(foreign.OwnerReferences).To(BeEmpty())
	})

	It("records an activation-only revision when spec.pathPrepend changes, without a replay", func() {
		fixture := newEnvironmentFixture()
		environment := fixture.createEnvironment("activation", nil)
		fixture.readyRevision(environment)
		before := fixture.get(environment)
		claim := before.Status.CurrentVolumeClaimName

		before.Spec.PathPrepend = []string{testCompanyPath}
		Expect(k8sClient.Update(ctx, before)).To(Succeed())

		changed := fixture.reconcile(environment)

		Expect(changed.Status.CurrentRevision).To(Equal(int64(2)))
		entry := workspaceobj.FindEnvironmentRevision(changed.Status, 2)
		Expect(entry).NotTo(BeNil())
		Expect(entry.VolumeClaimName).To(Equal(claim), "the same volume, no replay")
		Expect(entry.Activation.PathPrepend).To(Equal([]string{testCompanyPath}))
		Expect(changed.Status.Activation.PathPrepend).To(Equal([]string{testCompanyPath}))
		Expect(fixture.reconcile(environment).Status.CurrentRevision).To(Equal(int64(2)), "an unchanged spec records nothing")
	})

	It("rejects overlays in a Home environment and fields nothing applies, on build and on commit", func() {
		fixture := newEnvironmentFixture()
		declare := func(name, envSpec string) *workspacesv1alpha1.WorkspaceEnvironment {
			Expect(k8sClient.Create(ctx, &corev1.ConfigMap{
				Name: name + "-source", Namespace: fixture.namespace,
				Data: map[string]string{workspacesv1alpha1.EnvironmentEnvSpecKey: envSpec},
			})).To(Succeed())

			return fixture.createEnvironment(name, func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
				spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{ConfigMapRef: corev1.ConfigMapKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: name + "-source"},
					Key:                  workspacesv1alpha1.EnvironmentEnvSpecKey,
				}}
			})
		}
		builtCondition := func(environment *workspacesv1alpha1.WorkspaceEnvironment) *metav1.Condition {
			current := fixture.reconcile(environment)
			Expect(buildPodExists(fixture, environment)).To(BeFalse(), "nothing is built")

			return meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt)
		}

		overlays := builtCondition(declare("home-overlays", testPrefixEnvSpec("", "")))
		Expect(overlays.Reason).To(Equal(workspaceobj.ReasonOverlaysNeedPrefix))
		Expect(overlays.Message).To(ContainSubstring("put them in a Prefix environment"))

		fields := builtCondition(declare("fields", testUserSpaceEnvSpec+"  maintenance:\n    - run: apt-get upgrade -y\n"))
		Expect(fields.Reason).To(Equal(workspaceobj.ReasonUnsupportedEnvSpecFields))
		Expect(fields.Message).To(ContainSubstring("userSpace.maintenance"))

		By("committing overlays to a Home environment")

		home := fixture.createEnvironment("home-commit", nil)
		fixture.readyRevision(home)
		fixture.commit(home)
		fixture.writePendingCommit(home, testPrefixEnvSpec("", ""), workspacesv1alpha1.EnvironmentActivation{})
		rejected := fixture.reconcile(home)
		committed := meta.FindStatusCondition(rejected.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionCommitted)
		Expect(committed.Reason).To(Equal(workspaceobj.ReasonOverlaysNeedPrefix))
		Expect(rejected.Status.CurrentRevision).To(Equal(int64(1)), "nothing is committed")
	})

	It("uses the controller's runner image for an Environment without spec.image and pins it", func() {
		fixture := newEnvironmentFixture()
		blank := fixture.createEnvironment("blank", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.Image = ""
		})

		reconciled := fixture.reconcile(blank)

		Expect(reconciled.Status.CurrentImage).To(Equal(testDefaultRunnerImage), "Workspaces get the image the revision was made with")
		editor, err := environmentEditorPod(reconciled, "environment-blank-draft-2")
		Expect(err).NotTo(HaveOccurred())
		Expect(editor.Spec.Containers[0].Image).To(Equal(testDefaultRunnerImage))

		By("building an EnvSpec Environment without spec.image")
		Expect(k8sClient.Create(ctx, &corev1.ConfigMap{
			Name: "default-image-envspec", Namespace: fixture.namespace,
			Data: map[string]string{workspacesv1alpha1.EnvironmentEnvSpecKey: testUserSpaceEnvSpec},
		})).To(Succeed())
		declared := fixture.createEnvironment("default-image", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.Image = ""
			spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{ConfigMapRef: corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "default-image-envspec"},
				Key:                  workspacesv1alpha1.EnvironmentEnvSpecKey,
			}}
		})
		fixture.reconcile(declared)

		pod := new(corev1.Pod)
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "default-image-build", Namespace: fixture.namespace}, pod)).To(Succeed())
		Expect(pod.Spec.Containers[0].Image).To(Equal(testDefaultRunnerImage))
		fixture.finishBuild(declared, builder.ApplyResult{})
		Expect(fixture.reconcile(declared).Status.CurrentImage).To(Equal(testDefaultRunnerImage))
	})

	It("captures the system part of a commit into an image before the revision becomes current", func() {
		fixture := newEnvironmentFixture()
		environment := fixture.createEnvironment("captured", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.Distribution = &workspacesv1alpha1.EnvironmentDistribution{Image: &workspacesv1alpha1.EnvironmentImageDistribution{
				Repository: "registry.example.com/envs/captured",
			}}
		})
		fixture.readyRevision(environment)
		draft := fixture.commit(environment)
		fixture.writePendingCommit(environment, testSystemEnvSpec, workspacesv1alpha1.EnvironmentActivation{})

		capturing := fixture.reconcile(environment)

		Expect(capturing.Status.CurrentRevision).To(Equal(int64(1)), "the commit waits for its image")
		Expect(meta.FindStatusCondition(capturing.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionCommitted).Reason).To(Equal(workspacesv1alpha1.EnvironmentReasonCapturingSystem))

		pod := new(corev1.Pod)
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "captured-build", Namespace: fixture.namespace}, pod)).To(Succeed())
		Expect(pod.Spec.InitContainers).To(ContainElement(HaveField("Name", rcplatform.BuildPublishContainerName)), "the system part is captured")
		Expect(pod.Spec.Volumes).To(ContainElement(HaveField("PersistentVolumeClaim.ClaimName", draft)), "the draft keeps the home")
		Expect(capturing.Status.Build.PodName).To(Equal("captured-build"), "rcctl env logs follows the capture")

		By("finishing the capture")

		published, err := json.Marshal(report.BuildResult{Outcome: report.OutcomeSucceeded, ResolvedEnv: &envspec.ResolvedEnv{Image: "registry.example.com/envs/captured@sha256:abc"}})
		Expect(err).NotTo(HaveOccurred())
		applied, err := json.Marshal(builder.ApplyResult{})
		Expect(err).NotTo(HaveOccurred())

		pod.Status.Phase = corev1.PodSucceeded
		pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{
			Name:  rcplatform.BuildPublishContainerName,
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Message: string(published)}},
		}}
		pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
			Name:  rcplatform.BuildApplyContainerName,
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Message: string(applied)}},
		}}
		Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())

		committed := fixture.reconcile(environment)
		fixture.reconcile(environment)

		Expect(committed.Status.CurrentRevision).To(Equal(int64(2)))
		Expect(committed.Status.CurrentImage).To(Equal("registry.example.com/envs/captured@sha256:abc"))
		entry := workspaceobj.FindEnvironmentRevision(committed.Status, 2)
		Expect(entry.Image).To(Equal("registry.example.com/envs/captured@sha256:abc"))
		Expect(entry.VolumeClaimName).To(Equal(draft))

		condition := meta.FindStatusCondition(fixture.get(environment).Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionSystemChangesNeedImage)
		Expect(condition.Status).To(Equal(metav1.ConditionFalse), "the image carries the system changes")
	})

	It("collects only unpinned revisions beyond the newest three", func() {
		fixture := newEnvironmentFixture()
		environment := fixture.createEnvironment("gc", nil)
		fixture.readyRevision(environment)
		first := fixture.get(environment).Status.CurrentVolumeClaimName

		workspace := &workspacesv1alpha1.Workspace{
			Name: "pinned", Namespace: fixture.namespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Environments: []workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: environment.Name}},
			},
		}
		Expect(k8sClient.Create(ctx, workspace)).To(Succeed())
		workspace.Status.Environments = []workspacesv1alpha1.PinnedEnvironment{{Name: environment.Name, Revision: 1}}
		Expect(k8sClient.Status().Update(ctx, workspace)).To(Succeed())
		Eventually(func(g Gomega) {
			workspaces := new(workspacesv1alpha1.WorkspaceList)
			g.Expect(fixture.reconciler.List(ctx, workspaces, client.InNamespace(fixture.namespace), environmentctrl.WorkspaceReferenceIndex.Matching(environment.Name))).To(Succeed())
			g.Expect(workspaces.Items).To(HaveLen(1))
			g.Expect(workspaces.Items[0].Status.Environments).NotTo(BeEmpty())
		}).Should(Succeed())

		for range 4 {
			fixture.commit(environment)
			fixture.writePendingCommit(environment, testUserSpaceEnvSpec, workspacesv1alpha1.EnvironmentActivation{})
			fixture.reconcile(environment)
		}

		// The pass after the last promotion is persisted collects.
		fixture.reconcile(environment)
		Expect(revisionNumbers(fixture.get(environment).Status.Revisions)).To(Equal([]int64{5, 4, 3, 1}), "the newest three and the pinned one stay")
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: first, Namespace: fixture.namespace}, new(corev1.PersistentVolumeClaim))).To(Succeed(), "a pinned revision keeps its volume")
		claim := new(corev1.PersistentVolumeClaim)
		err := k8sClient.Get(ctx, types.NamespacedName{Name: "gc-draft-2", Namespace: fixture.namespace}, claim)
		Expect(apierrors.IsNotFound(err) || (err == nil && !claim.DeletionTimestamp.IsZero())).To(BeTrue(), "a collected revision's volume is deleted")
		_, err = fixture.configMap("gc-rev-2")
		Expect(apierrors.IsNotFound(err)).To(BeTrue(), "a collected revision's ConfigMap is deleted")

		By("releasing the pin")
		Expect(k8sClient.Delete(ctx, workspace)).To(Succeed())
		Eventually(func(g Gomega) {
			_, reconcileErr := fixture.reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(environment)})
			g.Expect(reconcileErr).NotTo(HaveOccurred())
			g.Expect(revisionNumbers(fixture.get(environment).Status.Revisions)).To(Equal([]int64{5, 4, 3}))
		}).Should(Succeed())
	})

	It("warns that Workspaces cannot use system changes that no image captured", func() {
		fixture := newEnvironmentFixture()
		environment := fixture.createEnvironment("ubuntu-dev", nil)
		fixture.readyRevision(environment)
		fixture.commit(environment)
		fixture.writePendingCommit(environment, testSystemEnvSpec, workspacesv1alpha1.EnvironmentActivation{})
		fixture.reconcile(environment)
		fixture.reconcile(environment)

		condition := meta.FindStatusCondition(fixture.get(environment).Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionSystemChangesNeedImage)
		Expect(condition).NotTo(BeNil())
		Expect(condition.Status).To(Equal(metav1.ConditionTrue))
		Expect(condition.Reason).To(Equal("SystemNotCaptured"))
		Expect(condition.Message).To(ContainSubstring("Workspaces cannot use system changes without one"))
		Expect(condition.Message).To(ContainSubstring("set spec.distribution.image"))

		By("committing a Prefix environment with the same EnvSpec")

		prefix := fixture.createEnvironment("tools", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.Scope = workspacesv1alpha1.EnvironmentScopePrefix
		})
		fixture.readyRevision(prefix)
		fixture.commit(prefix)
		fixture.writePendingCommit(prefix, testSystemEnvSpec, workspacesv1alpha1.EnvironmentActivation{})
		fixture.reconcile(prefix)
		fixture.reconcile(prefix)
		condition = meta.FindStatusCondition(fixture.get(prefix).Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionSystemChangesNeedImage)
		Expect(condition).NotTo(BeNil())
		Expect(condition.Status).To(Equal(metav1.ConditionFalse), "only a Home environment provides the system")
	})

	It("promotes a build Pod using the capture mode it started with even if spec.distribution changes mid-build", func() {
		fixture := newEnvironmentFixture()
		Expect(k8sClient.Create(ctx, &corev1.ConfigMap{
			Name: "midbuild-envspec", Namespace: fixture.namespace,
			Data: map[string]string{workspacesv1alpha1.EnvironmentEnvSpecKey: testUserSpaceEnvSpec},
		})).To(Succeed())
		environment := fixture.createEnvironment("midbuild", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{ConfigMapRef: corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "midbuild-envspec"},
				Key:                  workspacesv1alpha1.EnvironmentEnvSpecKey,
			}}
		})
		fixture.reconcile(environment)

		// Enable distribution.image while the non-capturing build Pod is still running.
		current := fixture.get(environment)
		current.Spec.Distribution = &workspacesv1alpha1.EnvironmentDistribution{
			Image: &workspacesv1alpha1.EnvironmentImageDistribution{
				Repository: "registry.example.com/envs/midbuild",
			},
		}
		Expect(k8sClient.Update(ctx, current)).To(Succeed())

		fixture.finishBuild(environment, report.ApplyResult{
			Steps: []report.BuildStepSummary{{Name: "install", Status: report.StepStatusCompleted}},
		})
		promoted := fixture.reconcile(environment)
		Expect(promoted.Status.CurrentRevision).To(Equal(int64(1)))
		built := meta.FindStatusCondition(promoted.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt)
		Expect(built).NotTo(BeNil())
		Expect(built.Status).To(Equal(metav1.ConditionTrue))
	})

	It("replaces a stale unreferenced revision ConfigMap instead of promoting stale content", func() {
		fixture := newEnvironmentFixture()
		Expect(k8sClient.Create(ctx, &corev1.ConfigMap{
			Name: "stale-envspec", Namespace: fixture.namespace,
			Data: map[string]string{workspacesv1alpha1.EnvironmentEnvSpecKey: testUserSpaceEnvSpec},
		})).To(Succeed())
		environment := fixture.createEnvironment("stale", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{ConfigMapRef: corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "stale-envspec"},
				Key:                  workspacesv1alpha1.EnvironmentEnvSpecKey,
			}}
		})
		fixture.reconcile(environment)

		// Pre-create an owned immutable revision-1 ConfigMap with different
		// EnvSpec content, simulating a crash after ConfigMap creation before
		// status update followed by a spec.envSpec change.
		immutable := true
		staleConfigMap := &corev1.ConfigMap{
			Name: "stale-rev-1", Namespace: fixture.namespace,
			Immutable: &immutable,
			Data: map[string]string{
				workspacesv1alpha1.EnvironmentEnvSpecKey: testSystemEnvSpec,
			},
		}
		Expect(controllerutil.SetControllerReference(fixture.get(environment), staleConfigMap, k8sClient.Scheme())).To(Succeed())
		Expect(k8sClient.Create(ctx, staleConfigMap)).To(Succeed())

		fixture.finishBuild(environment, report.ApplyResult{
			Steps: []report.BuildStepSummary{{Name: "install", Status: report.StepStatusCompleted}},
		})
		promoted := fixture.reconcile(environment)
		Expect(promoted.Status.CurrentRevision).To(Equal(int64(1)))
		Expect(promoted.Status.Revisions[0].EnvSpecDigest).To(Equal(workspacesv1alpha1.ComputeEnvSpecDigest([]byte(testUserSpaceEnvSpec))))

		stored, err := fixture.configMap("stale-rev-1")
		Expect(err).NotTo(HaveOccurred())
		Expect(stored.Data[workspacesv1alpha1.EnvironmentEnvSpecKey]).To(Equal(testUserSpaceEnvSpec))
	})

	// ROOT CAUSE:
	//
	// WorkspaceEnvironmentReconciler.SetupWithManager omitted assigning
	// r.APIReader = mgr.GetAPIReader() (unlike the other five reconcilers in this
	// package). Any caller that registered the reconciler without manually
	// injecting APIReader silently fell back to the informer cache in
	// r.apiReader(), defeating live reads in resolveCommitContent.
	//
	// Default r.APIReader to mgr.GetAPIReader() in SetupWithManager when nil.
	It("sets APIReader from the manager during SetupWithManager", func() {
		mgr, err := ctrl.NewManager(cfg, ctrl.Options{
			Scheme:  k8sClient.Scheme(),
			Metrics: metricsserver.Options{BindAddress: "0"},
		})
		Expect(err).NotTo(HaveOccurred())

		reconciler := &environmentctrl.WorkspaceEnvironmentReconciler{
			Client: mgr.GetClient(),
			Scheme: mgr.GetScheme(),
			Config: mustTestManagerConfigStore(),
		}
		Expect(reconciler.SetupWithManager(mgr)).To(Succeed())
		Expect(reconciler.APIReader).To(Equal(mgr.GetAPIReader()))
	})

	It("provisions the draft PVC and editor Pod for an active WorkspaceExec and hands off to WorkspaceExecReconciler", func() {
		fixture := newEnvironmentFixture()
		environment := fixture.createEnvironment("handoff", nil)

		// Provision and bind the initial current revision volume.
		environment = fixture.reconcile(environment)
		fixture.bind(environment.Status.CurrentVolumeClaimName)
		environment = fixture.reconcile(environment)
		Expect(meta.IsStatusConditionTrue(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady)).To(BeTrue())
		Expect(environment.Status.DraftVolumeClaimName).To(BeEmpty())
		Expect(environment.Status.EditorPodName).To(BeEmpty())

		// Create an active WorkspaceExec targeting the Environment.
		process := &workspacesv1alpha1.WorkspaceExec{
			Name:      "edit-handoff",
			Namespace: fixture.namespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
					Name: environment.Name,
				},
				Command:      []string{"echo", "ready"},
				DesiredState: workspacesv1alpha1.WorkspaceExecDesiredStateRunning,
			},
		}
		Expect(k8sClient.Create(ctx, process)).To(Succeed())

		runningState := processwire.State{
			ID:    process.Name,
			UID:   string(process.UID),
			Phase: "Running",
			PID:   123,
		}
		runtimeClient := &recordingProcessRuntime{
			startState:   runningState,
			inspectState: runningState,
		}
		execReconciler := &execctrl.WorkspaceExecReconciler{
			Client:    k8sClient,
			APIReader: k8sClient,
			Scheme:    k8sClient.Scheme(),
			Runtime:   runtimeClient,
			Config:    mustTestManagerConfigStore(),
		}
		execReq := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(process)}

		// WorkspaceExecReconciler installs its finalizer and waits read-only without creating PVCs or Pods.
		_, err := execReconciler.Reconcile(ctx, execReq)
		Expect(err).NotTo(HaveOccurred())
		_, err = execReconciler.Reconcile(ctx, execReq)
		Expect(err).NotTo(HaveOccurred())
		Expect(runtimeClient.startedRequest.ID).To(BeEmpty())

		claims := new(corev1.PersistentVolumeClaimList)
		Expect(k8sClient.List(ctx, claims, client.InNamespace(fixture.namespace))).To(Succeed())
		Expect(claims.Items).To(HaveLen(1), "WorkspaceExecReconciler must not create the draft PVC")

		// WorkspaceEnvironmentReconciler observes the active WorkspaceExec and creates the draft PVC.
		Eventually(func(g Gomega) {
			current := fixture.reconcile(environment)
			g.Expect(current.Status.DraftVolumeClaimName).NotTo(BeEmpty())
			draftCond := meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady)
			g.Expect(draftCond).NotTo(BeNil())
			g.Expect(draftCond.Status).To(Equal(metav1.ConditionFalse))
			g.Expect(draftCond.Reason).To(Equal("Provisioning"))
		}).Should(Succeed())

		environment = fixture.get(environment)
		fixture.bind(environment.Status.DraftVolumeClaimName)

		// Once the draft PVC is bound, WorkspaceEnvironmentReconciler creates the editor Pod.
		environment = fixture.reconcile(environment)
		Expect(environment.Status.EditorPodName).To(Equal("handoff-editor"))
		draftCond := meta.FindStatusCondition(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady)
		Expect(draftCond).NotTo(BeNil())
		Expect(draftCond.Status).To(Equal(metav1.ConditionFalse))
		Expect(draftCond.Reason).To(Equal("Starting"))

		editor := new(corev1.Pod)
		Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: fixture.namespace, Name: environment.Status.EditorPodName}, editor)).To(Succeed())
		Expect(metav1.IsControlledBy(editor, environment)).To(BeTrue())

		// Mark the editor Pod Ready; WorkspaceEnvironmentReconciler publishes DraftReady=True.
		editor.Status.Phase = corev1.PodRunning
		editor.Status.Conditions = []corev1.PodCondition{
			{
				Type:   corev1.PodReady,
				Status: corev1.ConditionTrue,
			},
		}
		Expect(k8sClient.Status().Update(ctx, editor)).To(Succeed())

		environment = fixture.reconcile(environment)
		Expect(meta.IsStatusConditionTrue(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady)).To(BeTrue())

		// WorkspaceExecReconciler now reads the ready editor Pod and starts the processwire.
		_, err = execReconciler.Reconcile(ctx, execReq)
		Expect(err).NotTo(HaveOccurred())
		Expect(runtimeClient.startedRequest.ID).To(Equal(process.Name))
		Expect(runtimeClient.startedTarget.Pod).To(Equal(editor.Name))

		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(process), process)).To(Succeed())
		Expect(process.Status.Phase).To(Equal(workspacesv1alpha1.WorkspaceExecPhaseRunning))
		Expect(process.Status.RuntimePodName).To(Equal(editor.Name))
		Expect(process.Status.RuntimePodUID).To(Equal(string(editor.UID)))
	})
})
