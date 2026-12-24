//go:build integration

package worktreectrl

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repoindex"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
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
