//go:build integration

package workspaces_test

import (
	"context"
	"net/http"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	nodev1 "k8s.io/api/node/v1"
	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/common/hotmount"
	workspacectrl "github.com/nekomeowww/rc/internal/controllers/workspaces/workspace"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/carrierpods"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
)

const testUpgradedImage = "ghcr.io/example/rc/runner:upgraded"

var _ = Describe("Workspace image upgrades", func() {
	It("starts a suspended Workspace on a changed image and keeps a running Pod", func() {
		Expect(repositoriesv1alpha1.AddToScheme(k8sClient.Scheme())).To(Succeed())

		namespace := &corev1.Namespace{GenerateName: "image-upgrade-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		workspace := &workspacesv1alpha1.Workspace{
			Name: "upgrade", Namespace: namespace.Name,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image:   testRuntimeImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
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
		runtimePod := func() *corev1.Pod {
			pod := new(corev1.Pod)
			Expect(k8sClient.Get(ctx, key, pod)).To(Succeed())

			return pod
		}
		runtimeImage := func(pod *corev1.Pod) string {
			for _, container := range pod.Spec.Containers {
				if container.Name == workspaceobj.RuntimeContainerName {
					return container.Image
				}
			}

			return ""
		}
		setDesiredState := func(state workspacesv1alpha1.WorkspaceDesiredState) {
			Expect(k8sClient.Get(ctx, key, workspace)).To(Succeed())
			workspace.Spec.DesiredState = state
			Expect(k8sClient.Update(ctx, workspace)).To(Succeed())
		}

		// Bind the home volume: envtest has no provisioner.
		reconcileWorkspace()
		reconcileWorkspace()

		home := new(corev1.PersistentVolumeClaim)
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: workspace.Status.HomeVolumeClaimName, Namespace: namespace.Name}, home)).To(Succeed())
		home.Status.Phase = corev1.ClaimBound
		Expect(k8sClient.Status().Update(ctx, home)).To(Succeed())

		reconcileWorkspace()

		first := runtimePod()
		Expect(runtimeImage(first)).To(Equal(testRuntimeImage))
		Expect(workspace.Status.RuntimeImage).To(Equal(testRuntimeImage))

		By("changing spec.image while the runtime Pod runs")

		workspace.Spec.Image = testUpgradedImage
		Expect(k8sClient.Update(ctx, workspace)).To(Succeed())
		reconcileWorkspace()

		running := runtimePod()
		Expect(running.UID).To(Equal(first.UID), "an image change does not replace the running Pod")
		Expect(runtimeImage(running)).To(Equal(testRuntimeImage))
		Expect(workspace.Status.RuntimeImage).To(Equal(testRuntimeImage))
		outdated := meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionOutdated)
		Expect(outdated).NotTo(BeNil())
		Expect(outdated.Status).To(Equal(metav1.ConditionTrue))
		Expect(outdated.Reason).To(Equal(workspacesv1alpha1.WorkspaceReasonImageChangePending))

		By("suspending the Workspace")
		setDesiredState(workspacesv1alpha1.WorkspaceDesiredStateSuspended)
		Eventually(func() bool {
			reconcileWorkspace()
			return apierrors.IsNotFound(k8sClient.Get(ctx, key, new(corev1.Pod)))
		}).Should(BeTrue())
		reconcileWorkspace()
		Expect(workspace.Status.RuntimeImage).To(Equal(testRuntimeImage))

		By("starting the Workspace again")
		setDesiredState(workspacesv1alpha1.WorkspaceDesiredStateRunning)
		reconcileWorkspace()

		started := runtimePod()
		Expect(runtimeImage(started)).To(Equal(testUpgradedImage))
		Expect(workspace.Status.RuntimeImage).To(Equal(testUpgradedImage))
		outdated = meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionOutdated)
		Expect(outdated).NotTo(BeNil())
		Expect(outdated.Status).To(Equal(metav1.ConditionFalse))

		By("reconciling the new Pod again")
		reconcileWorkspace()
		Expect(runtimePod().UID).To(Equal(started.UID), "the recorded image matches the topology of the new Pod")
	})
})

// testNoOpScript is a lifecycle script that does nothing and succeeds.
const testNoOpScript = "true"

var _ = Describe("Injected rc-kube", func() {
	It("builds Linux runtime and editor Pods that the API server accepts", func() {
		Expect(repositoriesv1alpha1.AddToScheme(k8sClient.Scheme())).To(Succeed())

		namespace := &corev1.Namespace{GenerateName: "rc-kube-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		workspace := &workspacesv1alpha1.Workspace{
			Name:      "injected",
			Namespace: namespace.Name,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Storage: &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
				Lifecycle: &workspacesv1alpha1.WorkspaceLifecycle{
					Initialize: []workspacesv1alpha1.WorkspaceLifecycleAction{
						{
							Script: testNoOpScript,
						},
					},
					BeforeStop: []workspacesv1alpha1.WorkspaceLifecycleAction{
						{
							Script: testNoOpScript,
						},
					},
				},
			},
		}
		Expect(k8sClient.Create(ctx, workspace)).To(Succeed())

		key := client.ObjectKeyFromObject(workspace)
		reconciler := &workspacectrl.WorkspaceReconciler{
			Client:    k8sClient,
			APIReader: k8sClient,
			Scheme:    k8sClient.Scheme(),
			Config: mustTestManagerConfigStore(func(cfg *managerconfig.ManagerConfig) {
				cfg.Runtime.RCKubeImage = testRCKubeImage
			}),
		}

		// Install finalizer and create home PVC, then bind it so the controller creates the runtime Pod.
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Get(ctx, key, workspace)).To(Succeed())

		home := new(corev1.PersistentVolumeClaim)
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: workspace.Status.HomeVolumeClaimName, Namespace: namespace.Name}, home)).To(Succeed())
		home.Status.Phase = corev1.ClaimBound
		Expect(k8sClient.Status().Update(ctx, home)).To(Succeed())

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())

		stored := new(corev1.Pod)
		Expect(k8sClient.Get(ctx, key, stored)).To(Succeed(), "the API server accepts the ImageVolume and its mounts")

		for _, ic := range stored.Spec.InitContainers {
			Expect(ic.Name).NotTo(Equal("rc-kube-install"))
		}

		var rcKubeImageRef string

		for _, v := range stored.Spec.Volumes {
			if v.Name == "rc-kube-bin" && v.Image != nil {
				rcKubeImageRef = v.Image.Reference
			}
		}

		Expect(rcKubeImageRef).To(Equal(testRCKubeImage))

		busDrivers := make([]string, 0, 2)

		for _, v := range stored.Spec.Volumes {
			if v.CSI != nil {
				busDrivers = append(busDrivers, v.CSI.Driver)
			}
		}

		Expect(busDrivers).To(Equal([]string{hotmount.DriverName, hotmount.DriverName}), "the API server accepts the inline CSI hot-mount bus")

		platform, err := podspec.FromPod(stored)
		Expect(err).NotTo(HaveOccurred())
		Expect(platform.ProcessTarget(namespace.Name, stored.Name, workspaceobj.RuntimeContainerName).Executable).To(Equal(podspec.RCKubeExecutable))

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name: "injected", Namespace: namespace.Name, UID: "environment-uid",
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{Image: testRunnerImage},
		}
		editor, err := environmentEditorPod(environment, "injected-draft-1")
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Create(ctx, editor)).To(Succeed(), "the API server accepts the editor Pod")
	})
})

var _ = Describe("Worktree hot-mount carriers", func() {
	It("passes the restricted Pod Security level", func() {
		namespace := &corev1.Namespace{
			GenerateName: "hot-mount-",
			Labels: map[string]string{
				"pod-security.kubernetes.io/enforce": "restricted",
			},
		}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		workspace := &workspacesv1alpha1.Workspace{Name: "carrier", Namespace: namespace.Name, UID: "workspace-uid"}
		runtimePod := &corev1.Pod{
			Name:      "carrier",
			Namespace: namespace.Name,
			UID:       "runtime-pod-uid",
			Spec:      corev1.PodSpec{NodeName: "node-a"},
		}
		claims := []string{
			"worktree-a",
			"worktree-b",
		}
		carrier := carrierpods.New(workspace, runtimePod, carrierpods.Inputs{
			Name:   workspaceobj.HotMountCarrierName(workspace.Name, claims),
			Claims: claims,
			Image:  testRCKubeImage,
		})

		Expect(k8sClient.Create(ctx, carrier)).To(Succeed(), "Pod Security admission accepts the carrier in a restricted namespace")

		withCapability := carrier.DeepCopy()
		withCapability.ResourceVersion = ""
		withCapability.Name += "-cap"
		withCapability.Spec.Containers[0].SecurityContext.Capabilities.Add = []corev1.Capability{"SYS_ADMIN"}
		err := k8sClient.Create(ctx, withCapability)
		Expect(apierrors.IsForbidden(err)).To(BeTrue(), "the namespace enforces the restricted level: %v", err)
	})
})

type countingWriteRoundTripper struct {
	base   http.RoundTripper
	writes *atomic.Int64
}

func (rt *countingWriteRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	switch req.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		rt.writes.Add(1)
	default:
	}

	return rt.base.RoundTrip(req)
}

var _ = Describe("Workspace watch-driven convergence", func() {
	It("converges Home PVC -> runtime Pod -> Ready purely via watches with zero steady-state writes", func() {
		mgrScheme := runtime.NewScheme()
		Expect(clientgoscheme.AddToScheme(mgrScheme)).To(Succeed())
		Expect(resourcev1.AddToScheme(mgrScheme)).To(Succeed())
		Expect(configsv1alpha1.AddToScheme(mgrScheme)).To(Succeed())
		Expect(repositoriesv1alpha1.AddToScheme(mgrScheme)).To(Succeed())
		Expect(workspacesv1alpha1.AddToScheme(mgrScheme)).To(Succeed())

		var mgrWrites atomic.Int64

		mgrCfg := rest.CopyConfig(cfg)
		mgrCfg.WrapTransport = func(rt http.RoundTripper) http.RoundTripper {
			return &countingWriteRoundTripper{
				base:   rt,
				writes: &mgrWrites,
			}
		}

		namespace := &corev1.Namespace{GenerateName: "watch-converge-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		mgr, err := ctrl.NewManager(mgrCfg, ctrl.Options{
			Scheme:  mgrScheme,
			Metrics: metricsserver.Options{BindAddress: "0"},
			Cache: cache.Options{
				DefaultNamespaces: map[string]cache.Config{
					namespace.Name: {},
				},
			},
			Controller: config.Controller{SkipNameValidation: new(true)},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(mgr.GetFieldIndexer().IndexField(ctx, &workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames)).To(Succeed())

		reconciler := &workspacectrl.WorkspaceReconciler{
			Client: mgr.GetClient(),
			Scheme: mgr.GetScheme(),
			Config: mustTestManagerConfigStore(),
		}
		Expect(reconciler.SetupWithManager(mgr)).To(Succeed())

		mgrCtx, stopMgr := context.WithCancel(ctx)
		mgrDone := make(chan error, 1)

		go func() {
			mgrDone <- mgr.Start(mgrCtx)
		}()

		DeferCleanup(func() {
			stopMgr()
			Eventually(mgrDone, 10*time.Second).Should(Receive(BeNil()))
		})

		ws := &workspacesv1alpha1.Workspace{
			Name:      "watch-ws",
			Namespace: namespace.Name,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image: testRuntimeImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("1Gi"),
				},
			},
		}
		Expect(k8sClient.Create(ctx, ws)).To(Succeed())

		wsKey := client.ObjectKeyFromObject(ws)

		By("waiting for watch-driven Home PVC creation")
		Eventually(func(g Gomega) {
			current := new(workspacesv1alpha1.Workspace)
			g.Expect(k8sClient.Get(ctx, wsKey, current)).To(Succeed())
			g.Expect(current.Status.HomeVolumeClaimName).NotTo(BeEmpty())

			ready := meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
			g.Expect(ready).NotTo(BeNil())
			g.Expect(ready.Reason).To(Equal("Provisioning"))
		}, 10*time.Second, 100*time.Millisecond).Should(Succeed())

		By("binding the Home PVC to trigger Owns(PVC) watch wakeup")
		Expect(k8sClient.Get(ctx, wsKey, ws)).To(Succeed())

		home := new(corev1.PersistentVolumeClaim)
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: namespace.Name, Name: ws.Status.HomeVolumeClaimName}, home)).To(Succeed())
		home.Status.Phase = corev1.ClaimBound
		Expect(k8sClient.Status().Update(ctx, home)).To(Succeed())

		By("waiting for watch-driven runtime Pod creation")
		Eventually(func(g Gomega) {
			pod := new(corev1.Pod)
			g.Expect(k8sClient.Get(ctx, wsKey, pod)).To(Succeed())

			current := new(workspacesv1alpha1.Workspace)
			g.Expect(k8sClient.Get(ctx, wsKey, current)).To(Succeed())
			ready := meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
			g.Expect(ready).NotTo(BeNil())
			g.Expect(ready.Reason).To(Equal(workspaceobj.ReasonStarting))
		}, 10*time.Second, 100*time.Millisecond).Should(Succeed())

		By("marking the runtime Pod Ready to trigger Owns(Pod) watch wakeup")

		pod := new(corev1.Pod)
		Expect(k8sClient.Get(ctx, wsKey, pod)).To(Succeed())
		pod.Status.Phase = corev1.PodRunning
		pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())

		Eventually(func(g Gomega) {
			current := new(workspacesv1alpha1.Workspace)
			g.Expect(k8sClient.Get(ctx, wsKey, current)).To(Succeed())
			g.Expect(meta.IsStatusConditionTrue(current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)).To(BeTrue())
		}, 10*time.Second, 100*time.Millisecond).Should(Succeed())

		By("asserting zero mutating API requests during a steady-state quiet window")
		// Wait briefly for the final watch echo from the Ready=True status patch to settle.
		time.Sleep(250 * time.Millisecond)

		writesAtSteadyState := mgrWrites.Load()
		Consistently(func() int64 {
			return mgrWrites.Load() - writesAtSteadyState
		}, 1500*time.Millisecond, 100*time.Millisecond).Should(Equal(int64(0)), "steady-state Workspace must emit zero writes and zero polling")
	})
})

// ROOT CAUSE:
//
// Default rules could not select the OS or supply tolerations, so Windows
// inherited Linux Block storage. Blank Workspaces also stopped before the
// manager could apply a configured home class. Exercise both paths through
// admission and reconciliation with no storage or placement overrides.
var _ = Describe("Workspace OS defaults", func() {
	It("selects storage and placement for blank Windows and Linux Workspaces", func() {
		Expect(repositoriesv1alpha1.AddToScheme(k8sClient.Scheme())).To(Succeed())

		namespace := &corev1.Namespace{GenerateName: "os-defaults-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		kata := &nodev1.RuntimeClass{
			Name:    "kata",
			Handler: "kata",
		}
		Expect(k8sClient.Create(ctx, kata)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, kata)).To(Succeed()) })

		store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, []byte(`
runtime:
  runnerImage: registry.example.com/runner:linux
  windowsRunnerImage: registry.example.com/runner:windows
defaults:
  workspace:
    runtimeClassName: kata
    storage:
      storageClassName: block-sc
      volumeMode: Block
  rules:
    - name: windows
      when: 'os == "windows"'
      workspace:
        storage:
          storageClassName: windows-smb
          volumeMode: Filesystem
        tolerations:
          - key: os
            operator: Equal
            value: windows
            effect: NoSchedule
`), "")
		Expect(err).NotTo(HaveOccurred())

		reconciler := &workspacectrl.WorkspaceReconciler{
			Client:    k8sClient,
			APIReader: k8sClient,
			Scheme:    k8sClient.Scheme(),
			Config:    store,
		}
		for _, tc := range []struct {
			name  string
			os    corev1.OSName
			class string
			mode  corev1.PersistentVolumeMode
		}{
			{"windows", corev1.Windows, "windows-smb", corev1.PersistentVolumeFilesystem},
			{"linux", "", "block-sc", corev1.PersistentVolumeBlock},
		} {
			By("creating a " + tc.name + " Workspace")
			ws := &workspacesv1alpha1.Workspace{
				Name:      tc.name,
				Namespace: namespace.Name,
				Spec:      workspacesv1alpha1.WorkspaceSpec{OS: tc.os},
			}
			Expect(k8sClient.Create(ctx, ws)).To(Succeed())
			key := client.ObjectKeyFromObject(ws)
			startWorkspaceRuntime(reconciler, key)
			Expect(k8sClient.Get(ctx, key, ws)).To(Succeed())
			Expect(ws.Spec.Tolerations).To(BeEmpty())
			Expect(ws.Spec.Storage).To(BeNil())

			claim := new(corev1.PersistentVolumeClaim)
			Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace.Name, Name: ws.Status.HomeVolumeClaimName}, claim)).To(Succeed())
			Expect(claim.Spec.StorageClassName).To(HaveValue(Equal(tc.class)))
			Expect(claim.Spec.VolumeMode).To(HaveValue(Equal(tc.mode)))
			Expect(claim.Spec.Resources.Requests.Storage().Cmp(resource.MustParse("20Gi"))).To(BeZero())

			pod := new(corev1.Pod)
			Expect(k8sClient.Get(ctx, key, pod)).To(Succeed())
			Expect(pod.Spec.NodeSelector).To(HaveKeyWithValue(corev1.LabelOSStable, tc.name))
			Expect(pod.Spec.Containers).To(ContainElement(And(
				HaveField("Name", workspaceobj.RuntimeContainerName),
				HaveField("Image", "registry.example.com/runner:"+tc.name),
			)))

			toleration := corev1.Toleration{
				Key:      "os",
				Operator: corev1.TolerationOpEqual,
				Value:    "windows",
				Effect:   corev1.TaintEffectNoSchedule,
			}
			if tc.os == corev1.Windows {
				Expect(pod.Spec.RuntimeClassName).To(BeNil())
				Expect(pod.Spec.Tolerations).To(ContainElement(toleration))
			} else {
				Expect(pod.Spec.RuntimeClassName).To(HaveValue(Equal("kata")))
				Expect(pod.Spec.Tolerations).NotTo(ContainElement(toleration))
			}
		}
	})
})
