//go:build integration

package worktreectrl

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	batchv1 "k8s.io/api/batch/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repoindex"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

var _ = Describe("Worktree PVC watch", func() {
	It("registers the Repository index and wakes a Pending child when its PVC binds", func() {
		// A namespace-scoped manager exercises the real informer/index wiring
		// without reconciling objects owned by the other envtest cases.
		namespace := &corev1.Namespace{GenerateName: "worktree-watch-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		scheme := runtime.NewScheme()
		Expect(clientgoscheme.AddToScheme(scheme)).To(Succeed())
		Expect(repositoriesv1alpha1.AddToScheme(scheme)).To(Succeed())
		Expect(workspacesv1alpha1.AddToScheme(scheme)).To(Succeed())
		mgr, err := ctrl.NewManager(cfg, ctrl.Options{
			Scheme:                 scheme,
			Cache:                  cache.Options{DefaultNamespaces: map[string]cache.Config{namespace.Name: {}}},
			Metrics:                metricsserver.Options{BindAddress: "0"},
			HealthProbeBindAddress: "0",
		})
		Expect(err).NotTo(HaveOccurred())

		Expect(SetupWithManager(mgr, testRunnerImage)).To(Succeed())

		managerCtx, stop := context.WithCancel(ctx)

		done := make(chan error, 1)
		go func() { done <- mgr.Start(managerCtx) }()

		DeferCleanup(func() {
			stop()
			Eventually(done, time.Second*10).Should(Receive(Succeed()))
		})
		Expect(mgr.GetCache().WaitForCacheSync(managerCtx)).To(BeTrue())

		repository := readyRepository("watch-parent")
		repository.Namespace = namespace.Name
		Expect(k8sClient.Create(ctx, repository)).To(Succeed())
		repository.Status = readyRepositoryStatus(repository.Name)
		Expect(k8sClient.Status().Update(ctx, repository)).To(Succeed())
		source := repoobj.ParentVolumeClaim(repository, repository.Status.VolumeClaimName)
		Expect(controllerutil.SetControllerReference(repository, source, scheme)).To(Succeed())
		Expect(k8sClient.Create(ctx, source)).To(Succeed())
		source.Status = corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound, Capacity: source.Spec.Resources.Requests.DeepCopy()}
		Expect(k8sClient.Status().Update(ctx, source)).To(Succeed())

		worktree := &repositoriesv1alpha1.Worktree{
			Name: "watch-child", Namespace: namespace.Name,
			Spec: repositoriesv1alpha1.WorktreeSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repository.Name}, Branch: "main"},
		}
		Expect(k8sClient.Create(ctx, worktree)).To(Succeed())
		key := client.ObjectKeyFromObject(worktree)
		sourceWorktrees := repoindex.ForClaim(mgr.GetClient(), repoindex.CloningWorktrees)
		Eventually(func() []ctrl.Request { return sourceWorktrees(ctx, source) }, time.Second*10).Should(Equal([]ctrl.Request{{NamespacedName: key}}))
		Eventually(func(g Gomega) {
			g.Expect(k8sClient.Get(ctx, key, worktree)).To(Succeed())
			ready := meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
			g.Expect(ready).NotTo(BeNil())
			g.Expect(ready.Reason).To(Equal("Provisioning"))
		}, time.Second*10).Should(Succeed())

		// Provisioning has no timer requeue; only the single PVC watch can wake
		// the child here. No manual Reconcile call participates in this test.
		child := new(corev1.PersistentVolumeClaim)
		Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: worktree.Namespace, Name: worktree.Status.VolumeClaimName}, child)).To(Succeed())
		child.Status.Phase = corev1.ClaimBound
		Expect(k8sClient.Status().Update(ctx, child)).To(Succeed())
		Eventually(func(g Gomega) {
			g.Expect(k8sClient.Get(ctx, key, worktree)).To(Succeed())
			g.Expect(meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionVolumeReady)).To(BeTrue())
		}, time.Second*10).Should(Succeed())
	})
})

// ROOT CAUSE:
//
// A Job of another owner with the Worktree's bootstrap Job name made the
// Worktree report BootstrapJobConflict. The controller watched only the Jobs
// it controls, so deleting the conflicting Job woke nothing, and the checkout
// stayed blocked until an unrelated event.
//
// Jobs are now also mapped to the Worktree whose bootstrap Job name they
// carry.
var _ = Describe("Worktree bootstrap Job watch", func() {
	It("resumes the checkout once a conflicting Job is deleted", func() {
		namespace := &corev1.Namespace{GenerateName: "worktree-job-watch-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		scheme := runtime.NewScheme()
		Expect(clientgoscheme.AddToScheme(scheme)).To(Succeed())
		Expect(repositoriesv1alpha1.AddToScheme(scheme)).To(Succeed())
		Expect(workspacesv1alpha1.AddToScheme(scheme)).To(Succeed())
		mgr, err := ctrl.NewManager(cfg, ctrl.Options{
			Scheme:                 scheme,
			Cache:                  cache.Options{DefaultNamespaces: map[string]cache.Config{namespace.Name: {}}},
			Metrics:                metricsserver.Options{BindAddress: "0"},
			HealthProbeBindAddress: "0",
			Controller:             config.Controller{SkipNameValidation: new(true)},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(SetupWithManager(mgr, testRunnerImage)).To(Succeed())

		managerCtx, stop := context.WithCancel(ctx)

		done := make(chan error, 1)
		go func() { done <- mgr.Start(managerCtx) }()

		DeferCleanup(func() {
			stop()
			Eventually(done, time.Second*10).Should(Receive(Succeed()))
		})
		Expect(mgr.GetCache().WaitForCacheSync(managerCtx)).To(BeTrue())

		repository := readyRepository("job-watch-parent")
		repository.Namespace = namespace.Name
		Expect(k8sClient.Create(ctx, repository)).To(Succeed())
		repository.Status = readyRepositoryStatus(repository.Name)
		Expect(k8sClient.Status().Update(ctx, repository)).To(Succeed())
		source := repoobj.ParentVolumeClaim(repository, repository.Status.VolumeClaimName)
		Expect(controllerutil.SetControllerReference(repository, source, scheme)).To(Succeed())
		Expect(k8sClient.Create(ctx, source)).To(Succeed())
		source.Status = corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound, Capacity: source.Spec.Resources.Requests.DeepCopy()}
		Expect(k8sClient.Status().Update(ctx, source)).To(Succeed())

		worktree := &repositoriesv1alpha1.Worktree{
			Name: "job-watch-child", Namespace: namespace.Name,
			Spec: repositoriesv1alpha1.WorktreeSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repository.Name}, Branch: "main"},
		}
		foreign := &batchv1.Job{Name: repoobj.WorktreeBootstrapJobName(worktree), Namespace: namespace.Name, Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			RestartPolicy: corev1.RestartPolicyNever,
			Containers:    []corev1.Container{{Name: "other", Image: testRunnerImage}},
		}}}}
		Expect(k8sClient.Create(ctx, foreign)).To(Succeed())
		Expect(k8sClient.Create(ctx, worktree)).To(Succeed())
		key := client.ObjectKeyFromObject(worktree)

		Eventually(func(g Gomega) {
			g.Expect(k8sClient.Get(ctx, key, worktree)).To(Succeed())
			g.Expect(worktree.Status.VolumeClaimName).NotTo(BeEmpty())
		}, time.Second*10).Should(Succeed())

		child := new(corev1.PersistentVolumeClaim)
		Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: worktree.Namespace, Name: worktree.Status.VolumeClaimName}, child)).To(Succeed())
		child.Status.Phase = corev1.ClaimBound
		Expect(k8sClient.Status().Update(ctx, child)).To(Succeed())
		Eventually(func(g Gomega) {
			g.Expect(k8sClient.Get(ctx, key, worktree)).To(Succeed())
			checkout := meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionCheckoutReady)
			g.Expect(checkout).NotTo(BeNil())
			g.Expect(checkout.Reason).To(Equal("BootstrapJobConflict"))
		}, time.Second*10).Should(Succeed())

		Expect(k8sClient.Delete(ctx, foreign, client.PropagationPolicy(metav1.DeletePropagationBackground))).To(Succeed())
		Eventually(func(g Gomega) {
			job := new(batchv1.Job)
			g.Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(foreign), job)).To(Succeed())
			g.Expect(metav1.IsControlledBy(job, worktree)).To(BeTrue())
		}, time.Second*10).Should(Succeed())
	})
})

var _ = Describe("Worktree clone expansion", func() {
	It("clones at the source size and expands the bound claim through the API server's resize admission", func() {
		namespace := &corev1.Namespace{GenerateName: "worktree-expand-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		class := &storagev1.StorageClass{
			GenerateName:         "expandable-",
			Provisioner:          testCSIProvisioner,
			AllowVolumeExpansion: new(true),
		}
		Expect(k8sClient.Create(ctx, class)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, class)).To(Succeed()) })

		scheme := runtime.NewScheme()
		Expect(clientgoscheme.AddToScheme(scheme)).To(Succeed())
		Expect(repositoriesv1alpha1.AddToScheme(scheme)).To(Succeed())
		Expect(workspacesv1alpha1.AddToScheme(scheme)).To(Succeed())
		mgr, err := ctrl.NewManager(cfg, ctrl.Options{
			Scheme:                 scheme,
			Cache:                  cache.Options{DefaultNamespaces: map[string]cache.Config{namespace.Name: {}}},
			Metrics:                metricsserver.Options{BindAddress: "0"},
			HealthProbeBindAddress: "0",
			// The PVC watch test registers the same controller name in this process.
			Controller: config.Controller{SkipNameValidation: new(true)},
		})
		Expect(err).NotTo(HaveOccurred())

		Expect(SetupWithManager(mgr, testRunnerImage)).To(Succeed())

		managerCtx, stop := context.WithCancel(ctx)

		done := make(chan error, 1)
		go func() { done <- mgr.Start(managerCtx) }()

		DeferCleanup(func() {
			stop()
			Eventually(done, time.Second*10).Should(Receive(Succeed()))
		})
		Expect(mgr.GetCache().WaitForCacheSync(managerCtx)).To(BeTrue())

		repository := readyRepository("expand-parent")
		repository.Namespace = namespace.Name
		repository.Spec.Storage.StorageClassName = class.Name
		Expect(k8sClient.Create(ctx, repository)).To(Succeed())
		repository.Status = readyRepositoryStatus(repository.Name)
		Expect(k8sClient.Status().Update(ctx, repository)).To(Succeed())
		source := repoobj.ParentVolumeClaim(repository, repository.Status.VolumeClaimName)
		Expect(controllerutil.SetControllerReference(repository, source, scheme)).To(Succeed())
		Expect(k8sClient.Create(ctx, source)).To(Succeed())
		source.Status = corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound, Capacity: source.Spec.Resources.Requests.DeepCopy()}
		Expect(k8sClient.Status().Update(ctx, source)).To(Succeed())

		size := resource.MustParse("3Gi")
		worktree := &repositoriesv1alpha1.Worktree{
			Name: "expand-child", Namespace: namespace.Name,
			Spec: repositoriesv1alpha1.WorktreeSpec{
				RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repository.Name},
				Storage:       &repositoriesv1alpha1.WorktreeStorageSpec{Size: &size},
			},
		}
		Expect(k8sClient.Create(ctx, worktree)).To(Succeed())
		key := client.ObjectKeyFromObject(worktree)

		Eventually(func(g Gomega) {
			g.Expect(k8sClient.Get(ctx, key, worktree)).To(Succeed())
			g.Expect(worktree.Status.VolumeClaimName).NotTo(BeEmpty())
		}, time.Second*10).Should(Succeed())

		child := new(corev1.PersistentVolumeClaim)
		childKey := client.ObjectKey{Namespace: namespace.Name, Name: worktree.Status.VolumeClaimName}
		Expect(k8sClient.Get(ctx, childKey, child)).To(Succeed())
		Expect(child.Spec.Resources.Requests.Storage().String()).To(Equal("1Gi"), "clone at the source size")

		// Bind the clone the way a CSI provisioner would; the API server then
		// accepts a larger request only because the class allows expansion.
		child.Status.Phase = corev1.ClaimBound
		child.Status.Capacity = corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")}
		Expect(k8sClient.Status().Update(ctx, child)).To(Succeed())
		Eventually(func(g Gomega) {
			g.Expect(k8sClient.Get(ctx, childKey, child)).To(Succeed())
			g.Expect(child.Spec.Resources.Requests.Storage().String()).To(Equal("3Gi"))
			g.Expect(k8sClient.Get(ctx, key, worktree)).To(Succeed())
			ready := meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
			g.Expect(ready).NotTo(BeNil())
			g.Expect(ready.Reason).To(Equal("Expanding"))
		}, time.Second*10).Should(Succeed())

		child.Status.Capacity = corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("3Gi")}
		Expect(k8sClient.Status().Update(ctx, child)).To(Succeed())
		Eventually(func(g Gomega) {
			g.Expect(k8sClient.Get(ctx, key, worktree)).To(Succeed())
			g.Expect(meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionVolumeReady)).To(BeTrue())
		}, time.Second*10).Should(Succeed())
	})
})

const (
	generatedWorkspaceTestName = "generated-workspace"
	worktreeVolumeTestName     = "worktree"
	testMountName              = "source"
	testDeveloperName          = "developer"
)

var _ = Describe("Worktree Controller", func() {
	It("defers generated checkout to the consuming Workspace runtime", func() {
		ctx := context.Background()

		const (
			repositoryName = "deferred-parent"
			worktreeName   = "deferred-child"
		)

		repository := readyRepository(repositoryName)
		Expect(k8sClient.Create(ctx, repository)).To(Succeed())
		repository.Status = readyRepositoryStatus(repositoryName)
		Expect(k8sClient.Status().Update(ctx, repository)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, repository)).To(Succeed()) })

		// A ready Repository alone is not storage evidence. Model the observed
		// Bound source PVC that the controller now reads before planning a clone.
		source := repoobj.ParentVolumeClaim(repository, repository.Status.VolumeClaimName)
		Expect(k8sClient.Create(ctx, source)).To(Succeed())
		source.Status = corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound, Capacity: source.Spec.Resources.Requests.DeepCopy()}
		Expect(k8sClient.Status().Update(ctx, source)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, source)).To(Succeed()) })

		worktree := &repositoriesv1alpha1.Worktree{
			Name: worktreeName, Namespace: testNamespace,
			Labels: map[string]string{worktreeobj.GeneratedForLabel: generatedWorkspaceTestName},
			Spec: repositoriesv1alpha1.WorktreeSpec{
				RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repositoryName},
				Branch:        "rc/generated-workspace/repository",
			},
		}
		Expect(k8sClient.Create(ctx, worktree)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, worktree)).To(Succeed()) })

		key := types.NamespacedName{Name: worktreeName, Namespace: testNamespace}
		reconciler := newReconciler(GinkgoT(), k8sClient, k8sClient)

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())

		claim := new(corev1.PersistentVolumeClaim)
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: "worktree-" + worktreeName}, claim)).To(Succeed())
		claim.Status.Phase = corev1.ClaimBound
		Expect(k8sClient.Status().Update(ctx, claim)).To(Succeed())
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())

		persisted := new(repositoriesv1alpha1.Worktree)
		Expect(k8sClient.Get(ctx, key, persisted)).To(Succeed())
		Expect(meta.IsStatusConditionTrue(persisted.Status.Conditions, repositoriesv1alpha1.WorktreeConditionVolumeReady)).To(BeTrue())
		ready := meta.FindStatusCondition(persisted.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
		Expect(ready).NotTo(BeNil())
		Expect(ready.Status).To(Equal(metav1.ConditionFalse))
		Expect(ready.Reason).To(Equal("WaitingForWorkspace"))

		job := new(batchv1.Job)
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, types.NamespacedName{Name: repoobj.WorktreeBootstrapJobName(worktree), Namespace: testNamespace}, job))).To(BeTrue())

		containerName := worktreeobj.ContainerName(persisted.Namespace, persisted.Name, persisted.UID)
		pod := &corev1.Pod{
			Name: generatedWorkspaceTestName, Namespace: testNamespace,
			Spec: corev1.PodSpec{
				InitContainers: []corev1.Container{{Name: containerName, Image: testRunnerImage, Command: []string{"true"}}},
				Containers:     []corev1.Container{{Name: "runtime", Image: testRunnerImage, Command: []string{"sleep", "3600"}}},
				Volumes: []corev1.Volume{{Name: worktreeVolumeTestName,
					PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim.Name}}},
			},
		}
		Expect(k8sClient.Create(ctx, pod)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, pod)).To(Succeed()) })

		pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{
			Name: containerName, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0}},
		}}
		Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Get(ctx, key, persisted)).To(Succeed())
		Expect(meta.IsStatusConditionTrue(persisted.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)).To(BeTrue())
		Expect(persisted.Status.JobName).To(BeEmpty())
	})

	It("reuses the cloned Repository root for temporary Workspace Worktrees", func() {
		worktree := &repositoriesv1alpha1.Worktree{
			Name:      "generated-worktree",
			Namespace: testNamespace,
			Labels:    map[string]string{worktreeobj.GeneratedForLabel: generatedWorkspaceTestName},
			Spec: repositoriesv1alpha1.WorktreeSpec{
				RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: "repository-parent"},
				Branch:        "rc/generated-workspace/repository-parent",
			},
		}

		action := worktreeobj.Action(worktree.Spec.Branch, repoobj.WorkerMountPath)
		Expect(repoobj.WorktreePath(worktree)).To(Equal(repoobj.WorkerMountPath))
		Expect(action.Command).To(ContainElement(worktree.Spec.Branch))
		Expect(action.Command[2]).To(ContainSubstring("checkout -b"))
		Expect(action.Command[2]).NotTo(ContainSubstring("worktree add"))
	})

	It("reports a failed Repository and resumes once it recovers", func() {
		ctx := context.Background()

		const (
			repositoryName = "worktree-failed-parent"
			worktreeName   = "worktree-failed-child"
		)

		repository := readyRepository(repositoryName)
		Expect(k8sClient.Create(ctx, repository)).To(Succeed())
		repository.Status = failedRepositoryStatus(repositoryName)
		Expect(k8sClient.Status().Update(ctx, repository)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, repository)).To(Succeed()) })

		source := repoobj.ParentVolumeClaim(repository, repository.Status.VolumeClaimName)
		Expect(k8sClient.Create(ctx, source)).To(Succeed())
		source.Status = corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound, Capacity: source.Spec.Resources.Requests.DeepCopy()}
		Expect(k8sClient.Status().Update(ctx, source)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, source)).To(Succeed()) })

		worktree := &repositoriesv1alpha1.Worktree{
			ObjectMeta: metav1Object(worktreeName),
			Spec:       repositoriesv1alpha1.WorktreeSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repositoryName}, Branch: "feature/failed"},
		}
		Expect(k8sClient.Create(ctx, worktree)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, worktree)).To(Succeed()) })

		reconciler := newReconciler(GinkgoT(), k8sClient, k8sClient)
		key := types.NamespacedName{Name: worktreeName, Namespace: testNamespace}
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())

		persisted := new(repositoriesv1alpha1.Worktree)
		Expect(k8sClient.Get(ctx, key, persisted)).To(Succeed())
		ready := meta.FindStatusCondition(persisted.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
		Expect(ready).NotTo(BeNil())
		Expect(ready.Status).To(Equal(metav1.ConditionFalse))
		Expect(ready.Reason).To(Equal(volumeaccess.FailedReason))
		Expect(ready.Message).To(ContainSubstring("not our ref"))

		claimKey := types.NamespacedName{Namespace: testNamespace, Name: "worktree-" + worktreeName}
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, claimKey, new(corev1.PersistentVolumeClaim)))).To(BeTrue(), "create no clone from a failed parent")

		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(repository), repository)).To(Succeed())
		repository.Status = readyRepositoryStatus(repositoryName)
		Expect(k8sClient.Status().Update(ctx, repository)).To(Succeed())
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Get(ctx, claimKey, new(corev1.PersistentVolumeClaim))).To(Succeed(), "clone once the parent recovers")
	})

	It("clones the Repository PVC and checks out the requested branch in its root", func() {
		ctx := context.Background()

		const (
			repositoryName = "worktree-parent"
			worktreeName   = "worktree-child"
			runnerImage    = "ghcr.io/example/rc/runner:test"
		)

		repository := readyRepository(repositoryName)
		Expect(k8sClient.Create(ctx, repository)).To(Succeed())
		repository.Status = readyRepositoryStatus(repositoryName)
		Expect(k8sClient.Status().Update(ctx, repository)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, repository)).To(Succeed()) })

		// A ready Repository alone is not storage evidence. Model the observed
		// Bound source PVC that the controller now reads before planning a clone.
		source := repoobj.ParentVolumeClaim(repository, repository.Status.VolumeClaimName)
		Expect(k8sClient.Create(ctx, source)).To(Succeed())
		source.Status = corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound, Capacity: source.Spec.Resources.Requests.DeepCopy()}
		Expect(k8sClient.Status().Update(ctx, source)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, source)).To(Succeed()) })

		worktree := &repositoriesv1alpha1.Worktree{
			ObjectMeta: metav1Object(worktreeName),
			Spec: repositoriesv1alpha1.WorktreeSpec{
				RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repositoryName},
				Branch:        "feature/worktree",
			},
		}
		Expect(k8sClient.Create(ctx, worktree)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, worktree)).To(Succeed()) })

		reconciler, err := New(reconcilex.NewKube(k8sClient, reconcilex.WithLiveReader(k8sClient), reconcilex.WithScheme(k8sClient.Scheme())), runnerImage)
		Expect(err).NotTo(HaveOccurred())

		key := types.NamespacedName{Name: worktreeName, Namespace: testNamespace}
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())

		claim := new(corev1.PersistentVolumeClaim)
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: "worktree-" + worktreeName}, claim)).To(Succeed())
		Expect(claim.Spec.DataSource.Kind).To(Equal("PersistentVolumeClaim"))
		Expect(claim.Spec.DataSource.Name).To(Equal(repositoryName))
		Expect(claim.Spec.AccessModes).To(Equal([]corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}))

		claim.Status.Phase = corev1.ClaimBound
		Expect(k8sClient.Status().Update(ctx, claim)).To(Succeed())

		workloadPod := &corev1.Pod{
			Name: "worktree-workload", Namespace: testNamespace,
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{{
					Name:    "workload",
					Image:   "busybox:latest",
					Command: []string{"sleep", "3600"},
				}},
				Volumes: []corev1.Volume{{
					Name: worktreeVolumeTestName,
					PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
						ClaimName: claim.Name,
					},
				}},
			},
		}
		Expect(k8sClient.Create(ctx, workloadPod)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, workloadPod)).To(Succeed()) })

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())

		persistedPod := new(corev1.Pod)
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: workloadPod.Name, Namespace: testNamespace}, persistedPod)).To(Succeed())
		Expect(persistedPod.Labels[repoobj.WorktreeUIDLabel]).To(Equal(string(worktree.UID)))

		job := new(batchv1.Job)
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: repoobj.WorktreeBootstrapJobName(worktree), Namespace: testNamespace}, job)).To(Succeed())
		Expect(job.Spec.TTLSecondsAfterFinished).To(BeNil())
		container := job.Spec.Template.Spec.Containers[0]
		Expect(container.Image).To(Equal(runnerImage))
		Expect(container.Args).To(ContainElement(repoobj.GitCheckoutSubcommand))
		Expect(container.Args).To(ContainElement("-b"))
		Expect(container.Args).To(ContainElement("feature/worktree"))
		Expect(container.Args).NotTo(ContainElement("worktree"))
		Expect(container.Args).NotTo(ContainElement("add"))
		Expect(container.Args[1]).To(ContainSubstring("checkout.workers=8"))
		Expect(container.WorkingDir).To(Equal("/mnt/rc/worktrees/worktree-child"))
		Expect(job.Annotations[repoobj.WorktreePathAnnotation]).To(Equal(repoobj.WorkerMountPath))
		Expect(container.VolumeMounts).To(ConsistOf(corev1.VolumeMount{Name: repoobj.WorkerVolumeName, MountPath: "/mnt/rc/worktrees/worktree-child"}))
		Expect(job.Spec.Template.Spec.SecurityContext.RunAsUser).To(HaveValue(Equal(int64(1000))))
		Expect(job.Spec.Template.Spec.SecurityContext.RunAsGroup).To(HaveValue(Equal(int64(1000))))
		Expect(job.Spec.Template.Spec.SecurityContext.FSGroup).To(HaveValue(Equal(int64(1000))))
		Expect(job.Spec.Template.Spec.SecurityContext.FSGroupChangePolicy).To(HaveValue(Equal(corev1.FSGroupChangeOnRootMismatch)))
		Expect(job.Spec.Template.Spec.Volumes[0].PersistentVolumeClaim.ClaimName).To(Equal(claim.Name))
		Expect(job.Spec.Template.Labels[repoobj.WorktreeUIDLabel]).To(Equal(string(worktree.UID)))
		Expect(metav1.IsControlledBy(job, worktree)).To(BeTrue())

		completedAt := metav1.Now()
		job.Status.StartTime = &completedAt
		job.Status.CompletionTime = &completedAt
		job.Status.Succeeded = 1
		job.Status.Conditions = []batchv1.JobCondition{
			{Type: batchv1.JobSuccessCriteriaMet, Status: corev1.ConditionTrue, LastTransitionTime: completedAt},
			{Type: batchv1.JobComplete, Status: corev1.ConditionTrue, LastTransitionTime: completedAt},
		}
		Expect(k8sClient.Status().Update(ctx, job)).To(Succeed())
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())

		persisted := new(repositoriesv1alpha1.Worktree)
		Expect(k8sClient.Get(ctx, key, persisted)).To(Succeed())
		ready := meta.FindStatusCondition(persisted.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
		Expect(ready).NotTo(BeNil())
		Expect(ready.Status).To(Equal(metav1.ConditionTrue))
		Expect(persisted.Status.VolumeClaimName).To(Equal(claim.Name))
		Expect(persisted.Status.WorktreePath).To(Equal(repoobj.WorkerMountPath))

		// The Job expires only on a pass that reads the recorded result.
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(job), job)).To(Succeed())
		Expect(job.Spec.TTLSecondsAfterFinished).To(HaveValue(Equal(bootstrapJobTTLSeconds)))

		// Kubernetes deletes the completed bootstrap Job after its TTL. The
		// Worktree Ready condition is the durable record that initialization
		// succeeded, so reconciliation must not run Git checkout again.
		Expect(k8sClient.Delete(ctx, job, client.PropagationPolicy(metav1.DeletePropagationBackground))).To(Succeed())
		Eventually(func() bool {
			err := k8sClient.Get(ctx, types.NamespacedName{Name: repoobj.WorktreeBootstrapJobName(worktree), Namespace: testNamespace}, new(batchv1.Job))
			return apierrors.IsNotFound(err)
		}).Should(BeTrue())

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())

		recreatedJob := new(batchv1.Job)
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, types.NamespacedName{Name: repoobj.WorktreeBootstrapJobName(worktree), Namespace: testNamespace}, recreatedJob))).To(BeTrue())
		Expect(k8sClient.Get(ctx, key, persisted)).To(Succeed())
		ready = meta.FindStatusCondition(persisted.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
		Expect(ready).NotTo(BeNil())
		Expect(ready.Status).To(Equal(metav1.ConditionTrue))
	})

	It("checks out a detached commit in the cloned Repository root", func() {
		// ROOT CAUSE:
		//
		// A CSI clone already contains an independent complete Git repository.
		// Creating a linked worktree inside that clone materialized the repository
		// a second time on network storage. Checking out the requested commit in the
		// clone root preserves volume isolation without the duplicate working tree.
		temporaryDirectory := GinkgoT().TempDir()
		stableRoot := filepath.Join(temporaryDirectory, "stable-root")

		runGitCommand(temporaryDirectory, "init", stableRoot)
		runGitCommand(stableRoot, "config", "user.name", "RC Test")
		runGitCommand(stableRoot, "config", "user.email", "rc@example.invalid")
		Expect(os.WriteFile(filepath.Join(stableRoot, "README.md"), []byte("portable worktree\n"), 0o600)).To(Succeed())
		runGitCommand(stableRoot, "add", "README.md")
		runGitCommand(stableRoot, "-c", "commit.gpgsign=false", "commit", "-m", "initial")
		target := strings.TrimSpace(runGitCommandOutput(stableRoot, "rev-parse", "HEAD"))
		Expect(os.WriteFile(filepath.Join(stableRoot, "README.md"), []byte("new parent state\n"), 0o600)).To(Succeed())
		runGitCommand(stableRoot, "-c", "commit.gpgsign=false", "commit", "-am", "parent advanced")

		testHome := filepath.Join(temporaryDirectory, "home")
		Expect(os.Mkdir(testHome, 0o700)).To(Succeed())

		command := exec.Command("sh", "-ceu", repoobj.WorktreeBootstrapScript, "worktree-bootstrap", "uid-test", "false", repoobj.GitCheckoutSubcommand, "--detach", target)
		command.Dir = stableRoot

		command.Env = append(os.Environ(), "HOME="+testHome)
		output, err := command.CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(output))
		gitInfo, err := os.Stat(filepath.Join(stableRoot, ".git"))
		Expect(err).NotTo(HaveOccurred())
		Expect(gitInfo.IsDir()).To(BeTrue())
		Expect(strings.TrimSpace(runGitCommandOutput(stableRoot, "rev-parse", "HEAD"))).To(Equal(target))
		Expect(filepath.Join(stableRoot, "worktree")).NotTo(BeADirectory())

		status := exec.Command("git", "status", "--short")
		status.Dir = stableRoot

		status.Env = append(os.Environ(), "HOME="+testHome)
		output, err = status.CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(output))
	})

	It("keeps no-checkout mode without creating a linked worktree", func() {
		temporaryDirectory := GinkgoT().TempDir()
		repositoryRoot := filepath.Join(temporaryDirectory, "repository")
		runGitCommand(temporaryDirectory, "init", repositoryRoot)
		runGitCommand(repositoryRoot, "config", "user.name", "RC Test")
		runGitCommand(repositoryRoot, "config", "user.email", "rc@example.invalid")
		Expect(os.WriteFile(filepath.Join(repositoryRoot, "README.md"), []byte("no checkout\n"), 0o600)).To(Succeed())
		runGitCommand(repositoryRoot, "add", "README.md")
		runGitCommand(repositoryRoot, "-c", "commit.gpgsign=false", "commit", "-m", "initial")

		testHome := filepath.Join(temporaryDirectory, "home")
		Expect(os.Mkdir(testHome, 0o700)).To(Succeed())

		command := exec.Command("sh", "-ceu", repoobj.WorktreeBootstrapScript, "worktree-bootstrap", "uid-test", "true", repoobj.GitCheckoutSubcommand, "-b", "isolated")
		command.Dir = repositoryRoot

		command.Env = append(os.Environ(), "HOME="+testHome)
		output, err := command.CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(output))

		entries, err := os.ReadDir(repositoryRoot)
		Expect(err).NotTo(HaveOccurred())
		Expect(entries).To(HaveLen(1))
		Expect(entries[0].Name()).To(Equal(".git"))
		Expect(strings.TrimSpace(runGitCommandOutput(repositoryRoot, "status", "--short"))).To(Equal("D  README.md"))
	})

	It("accepts an unborn HEAD for orphan checkouts", func() {
		temporaryDirectory := GinkgoT().TempDir()
		repositoryRoot := filepath.Join(temporaryDirectory, "repository")
		runGitCommand(temporaryDirectory, "init", repositoryRoot)
		runGitCommand(repositoryRoot, "config", "user.name", "RC Test")
		runGitCommand(repositoryRoot, "config", "user.email", "rc@example.invalid")
		Expect(os.WriteFile(filepath.Join(repositoryRoot, "README.md"), []byte("orphan\n"), 0o600)).To(Succeed())
		runGitCommand(repositoryRoot, "add", "README.md")
		runGitCommand(repositoryRoot, "-c", "commit.gpgsign=false", "commit", "-m", "initial")

		testHome := filepath.Join(temporaryDirectory, "home")
		Expect(os.Mkdir(testHome, 0o700)).To(Succeed())

		command := exec.Command("sh", "-ceu", repoobj.WorktreeBootstrapScript, "worktree-bootstrap", "uid-test", "false", repoobj.GitCheckoutSubcommand, "--orphan", "isolated", "HEAD")
		command.Dir = repositoryRoot

		command.Env = append(os.Environ(), "HOME="+testHome)
		output, err := command.CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(output))
		Expect(strings.TrimSpace(runGitCommandOutput(repositoryRoot, "symbolic-ref", "HEAD"))).To(Equal("refs/heads/isolated"))

		head := exec.Command("git", "rev-parse", "--verify", "HEAD")
		head.Dir = repositoryRoot
		Expect(head.Run()).NotTo(Succeed())
	})

	It("keeps a Pending typed clone reserved during Worktree deletion", func() {
		ctx := context.Background()

		Expect(workspacesv1alpha1.AddToScheme(k8sClient.Scheme())).To(Succeed())

		repository := readyRepository("deletion-clone-parent")
		Expect(k8sClient.Create(ctx, repository)).To(Succeed())
		repository.Status = readyRepositoryStatus(repository.Name)
		Expect(k8sClient.Status().Update(ctx, repository)).To(Succeed())
		source := repoobj.ParentVolumeClaim(repository, repository.Status.VolumeClaimName)
		Expect(controllerutil.SetControllerReference(repository, source, k8sClient.Scheme())).To(Succeed())
		Expect(k8sClient.Create(ctx, source)).To(Succeed())
		source.Status = corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound, Capacity: source.Spec.Resources.Requests.DeepCopy()}
		Expect(k8sClient.Status().Update(ctx, source)).To(Succeed())

		worktree := &repositoriesv1alpha1.Worktree{
			ObjectMeta: metav1Object("deletion-clone-child"),
			Spec:       repositoriesv1alpha1.WorktreeSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repository.Name}, Branch: "pending"},
		}
		Expect(k8sClient.Create(ctx, worktree)).To(Succeed())
		reconciler := newReconciler(GinkgoT(), k8sClient, k8sClient)
		request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(worktree)}
		_, err := reconciler.Reconcile(ctx, request)
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Get(ctx, request.NamespacedName, worktree)).To(Succeed())
		Expect(worktree.Status.VolumeClaimName).To(Equal(volumeclaim.Name(volumeclaim.Worktree, worktree.Name, 0)))

		claim := new(corev1.PersistentVolumeClaim)
		Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: worktree.Namespace, Name: worktree.Status.VolumeClaimName}, claim)).To(Succeed())
		claim.Status.Phase = corev1.ClaimPending
		Expect(k8sClient.Status().Update(ctx, claim)).To(Succeed())
		Expect(k8sClient.Delete(ctx, worktree)).To(Succeed())
		gate := volumeaccess.Gate{Client: k8sClient, Reader: k8sClient}

		for range 2 {
			result, err := reconciler.Reconcile(ctx, request)
			Expect(err).NotTo(HaveOccurred())
			// The claim's events wake the next pass; nothing polls it.
			Expect(result.RequeueAfter).To(BeZero())
			Expect(k8sClient.Get(ctx, request.NamespacedName, worktree)).To(Succeed())
			Expect(worktree.Finalizers).To(ContainElement(worktreeobj.DeletionFinalizer))

			busy, err := gate.Busy(ctx, repository, "another-writer")
			Expect(err).NotTo(HaveOccurred())
			Expect(busy).To(BeTrue())
		}

		claim.Status.Phase = corev1.ClaimBound
		Expect(k8sClient.Status().Update(ctx, claim)).To(Succeed())
		// One pass clears DeletionBlocked, the next removes the finalizer.
		for range 2 {
			_, err = reconciler.Reconcile(ctx, request)
			Expect(err).NotTo(HaveOccurred())
		}

		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, request.NamespacedName, worktree))).To(BeTrue())
		busy, err := gate.Busy(ctx, repository, "another-writer")
		Expect(err).NotTo(HaveOccurred())
		Expect(busy).To(BeFalse())
	})

	It("keeps deletion protected while a Workspace references the Worktree", func() {
		scheme := runtime.NewScheme()
		Expect(repositoriesv1alpha1.AddToScheme(scheme)).To(Succeed())
		Expect(workspacesv1alpha1.AddToScheme(scheme)).To(Succeed())
		Expect(coordinationv1.AddToScheme(scheme)).To(Succeed())

		now := metav1.Now()
		worktree := &repositoriesv1alpha1.Worktree{
			Name: "delete-referenced", Namespace: testNamespace, UID: testWorktreeUID, DeletionTimestamp: &now, Finalizers: []string{worktreeobj.DeletionFinalizer}}
		workspace := &workspacesv1alpha1.Workspace{
			Name: testDeveloperName, Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{Mounts: []workspacesv1alpha1.WorkspaceMount{{
				Name: testMountName, Path: testMountName, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name},
			}}},
		}
		client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(worktree, workspace).Build()
		reconciler := newReconciler(GinkgoT(), client, client)

		result, err := reconciler.Reconcile(context.Background(), reconcile.Request{Name: worktree.Name, Namespace: worktree.Namespace})

		Expect(err).NotTo(HaveOccurred())
		// The wait ends with a watch event, not a timer.
		Expect(result.RequeueAfter).To(BeZero())

		persisted := new(repositoriesv1alpha1.Worktree)
		Expect(client.Get(context.Background(), types.NamespacedName{Name: worktree.Name, Namespace: worktree.Namespace}, persisted)).To(Succeed())
		Expect(persisted.Finalizers).To(ContainElement(worktreeobj.DeletionFinalizer))
	})

	It("keeps deletion protected while an active writer holds the Worktree", func() {
		scheme := runtime.NewScheme()
		Expect(repositoriesv1alpha1.AddToScheme(scheme)).To(Succeed())
		Expect(workspacesv1alpha1.AddToScheme(scheme)).To(Succeed())
		Expect(coordinationv1.AddToScheme(scheme)).To(Succeed())

		now := metav1.Now()
		worktree := &repositoriesv1alpha1.Worktree{
			Name: "delete-in-use", Namespace: testNamespace, UID: testWorktreeUID, DeletionTimestamp: &now, Finalizers: []string{worktreeobj.DeletionFinalizer}}
		writer := holdset.Holder{Kind: worktreeobj.KindWorkspace, Name: testDeveloperName, UID: testWorkspaceUID, Mode: worktreeobj.Write}
		Expect(holdset.Encode(worktree, worktreeobj.HoldersAnnotation, holdset.State{Holders: []holdset.Holder{writer}})).To(Succeed())
		// The writer's owner exists, so its holder is not stale.
		owner := &workspacesv1alpha1.Workspace{Name: writer.Name, Namespace: testNamespace, UID: writer.UID}
		client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(worktree, owner).Build()
		reconciler := newReconciler(GinkgoT(), client, client)

		result, err := reconciler.Reconcile(context.Background(), reconcile.Request{Name: worktree.Name, Namespace: worktree.Namespace})

		Expect(err).NotTo(HaveOccurred())
		// The wait ends with a watch event, not a timer.
		Expect(result.RequeueAfter).To(BeZero())

		persisted := new(repositoriesv1alpha1.Worktree)
		Expect(client.Get(context.Background(), types.NamespacedName{Name: worktree.Name, Namespace: worktree.Namespace}, persisted)).To(Succeed())
		Expect(persisted.Finalizers).To(ContainElement(worktreeobj.DeletionFinalizer))
	})

	It("completes protected deletion once the closed Worktree has no holders", func() {
		scheme := runtime.NewScheme()
		Expect(corev1.AddToScheme(scheme)).To(Succeed())
		Expect(repositoriesv1alpha1.AddToScheme(scheme)).To(Succeed())
		Expect(workspacesv1alpha1.AddToScheme(scheme)).To(Succeed())
		Expect(coordinationv1.AddToScheme(scheme)).To(Succeed())

		now := metav1.Now()
		worktree := &repositoriesv1alpha1.Worktree{
			Name: "delete-available", Namespace: testNamespace, UID: testWorktreeUID, DeletionTimestamp: &now, Finalizers: []string{worktreeobj.DeletionFinalizer}}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(worktree).Build()
		reconciler := newReconciler(GinkgoT(), kubeClient, kubeClient)

		result, err := reconciler.Reconcile(context.Background(), reconcile.Request{Name: worktree.Name, Namespace: worktree.Namespace})

		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(Equal(reconcile.Result{}))

		persisted := new(repositoriesv1alpha1.Worktree)

		err = kubeClient.Get(context.Background(), types.NamespacedName{Name: worktree.Name, Namespace: worktree.Namespace}, persisted)
		if err == nil {
			Expect(persisted.Finalizers).NotTo(ContainElement(worktreeobj.DeletionFinalizer))
		} else {
			Expect(apierrors.IsNotFound(err)).To(BeTrue())
		}
	})

	It("keeps deletion protected when a Workspace mount races the deletion fence", func() {
		scheme := runtime.NewScheme()
		Expect(repositoriesv1alpha1.AddToScheme(scheme)).To(Succeed())
		Expect(workspacesv1alpha1.AddToScheme(scheme)).To(Succeed())
		Expect(coordinationv1.AddToScheme(scheme)).To(Succeed())

		now := metav1.Now()
		worktree := &repositoriesv1alpha1.Worktree{
			Name: "delete-mount-race", Namespace: testNamespace, UID: testWorktreeUID, DeletionTimestamp: &now, Finalizers: []string{worktreeobj.DeletionFinalizer}}
		workspace := &workspacesv1alpha1.Workspace{
			Name: "racing-developer", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{Mounts: []workspacesv1alpha1.WorkspaceMount{{
				Name: testMountName, Path: testMountName, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name},
			}}},
		}
		baseClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(worktree).Build()
		raceClient := &workspaceMountRaceClient{Client: baseClient, workspace: workspace}
		reconciler := newReconciler(GinkgoT(), raceClient, raceClient)

		result, err := reconciler.Reconcile(context.Background(), reconcile.Request{Name: worktree.Name, Namespace: worktree.Namespace})

		Expect(err).NotTo(HaveOccurred())
		// The wait ends with a watch event, not a timer.
		Expect(result.RequeueAfter).To(BeZero())

		persisted := new(repositoriesv1alpha1.Worktree)
		Expect(baseClient.Get(context.Background(), types.NamespacedName{Name: worktree.Name, Namespace: worktree.Namespace}, persisted)).To(Succeed())
		Expect(persisted.Finalizers).To(ContainElement(worktreeobj.DeletionFinalizer))
	})

	It("maps Workspace changes back to the referenced Worktrees, before and after the change", func() {
		mounting := func(name string) *workspacesv1alpha1.Workspace {
			return &workspacesv1alpha1.Workspace{
				Name: testDeveloperName, Namespace: testNamespace,
				Spec: workspacesv1alpha1.WorkspaceSpec{Mounts: []workspacesv1alpha1.WorkspaceMount{{
					Name: testMountName, Path: testMountName, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: name},
				}}},
			}
		}

		// A deleting Worktree waits for the mount that was removed, so the old
		// object of an update must wake it too.
		Expect(worktreesOfWorkspaces(context.Background(), mounting("removed"), mounting("added"))).To(ConsistOf(
			reconcile.Request{Name: "removed", Namespace: testNamespace},
			reconcile.Request{Name: "added", Namespace: testNamespace},
		))
	})
})

type workspaceMountRaceClient struct {
	client.Client

	workspace *workspacesv1alpha1.Workspace
	injected  bool
}

// Patch injects a Workspace mount right after the deletion fence commits.
func (c *workspaceMountRaceClient) Patch(ctx context.Context, object client.Object, patch client.Patch, options ...client.PatchOption) error {
	err := c.Client.Patch(ctx, object, patch, options...)
	if err != nil {
		return err
	}

	if _, ok := object.(*repositoriesv1alpha1.Worktree); !ok || c.injected {
		return nil
	}

	c.injected = true

	return c.Create(ctx, c.workspace.DeepCopy())
}

func runGitCommand(directory string, arguments ...string) {
	command := exec.Command("git", arguments...)
	command.Dir = directory
	output, err := command.CombinedOutput()
	ExpectWithOffset(1, err).NotTo(HaveOccurred(), string(output))
}

func runGitCommandOutput(directory string, arguments ...string) string {
	command := exec.Command("git", arguments...)
	command.Dir = directory
	output, err := command.CombinedOutput()
	ExpectWithOffset(1, err).NotTo(HaveOccurred(), string(output))

	return string(output)
}

func metav1Object(name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: name, Namespace: testNamespace}
}
