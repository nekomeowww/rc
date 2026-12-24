//go:build integration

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

package repositoryctrl

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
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
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/internal/repositoryaccess"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

// ROOT CAUSE:
//
// The holder sweep keeps the reservation of a force-deleted Worktree while
// its clone is pending, because the pending clone still reads the parent
// volume. The Repository controller watched only the PersistentVolumeClaims
// it controls, and a clone is controlled by its Worktree, so the clone
// binding woke nothing and the stale reservation kept blocking writers.
//
// A claim that clones a parent volume now also wakes its Repository.
var _ = Describe("Repository PersistentVolumeClaim watch", func() {
	It("sweeps a gone Worktree's reservation once its pending clone binds", func() {
		namespace := &corev1.Namespace{GenerateName: "repository-claim-watch-"}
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

		// A ready Repository: its bound parent volume and completed bootstrap.
		now := metav1.Now()
		repository := &repositoriesv1alpha1.Repository{Name: "claim-watch-parent", Namespace: namespace.Name, Spec: repositoriesv1alpha1.RepositorySpec{
			Remote:  repositoriesv1alpha1.RepositoryRemoteSpec{URL: testRemoteURL},
			Storage: repositoriesv1alpha1.RepositoryStorageSpec{StorageClassName: testStorageClassName, Size: resource.MustParse("1Gi")},
		}}
		Expect(k8sClient.Create(ctx, repository)).To(Succeed())

		claim := repoobj.ParentVolumeClaim(repository, repository.Name)
		Expect(controllerutil.SetControllerReference(repository, claim, scheme)).To(Succeed())
		Expect(k8sClient.Create(ctx, claim)).To(Succeed())
		claim.Status.Phase = corev1.ClaimBound
		Expect(k8sClient.Status().Update(ctx, claim)).To(Succeed())

		repository.Status = repositoriesv1alpha1.RepositoryStatus{ObservedGeneration: repository.Generation, VolumeClaimName: claim.Name, LastUpdatedAt: &now, Conditions: []metav1.Condition{{
			Type: repositoriesv1alpha1.RepositoryConditionStorageReady, Status: metav1.ConditionTrue, Reason: "RepositoryReady", Message: "Repository Git content is ready", ObservedGeneration: repository.Generation, LastTransitionTime: now,
		}}}
		bootstrap := repoobj.BuildCheckoutJob(repository, repoobj.RepositoryBootstrapJobName(repository), testRunnerImage, nil)
		Expect(controllerutil.SetControllerReference(repository, bootstrap, scheme)).To(Succeed())
		Expect(k8sClient.Create(ctx, bootstrap)).To(Succeed())
		bootstrap.Status = batchv1.JobStatus{StartTime: &now, CompletionTime: &now, Succeeded: 1, Conditions: []batchv1.JobCondition{
			{Type: batchv1.JobSuccessCriteriaMet, Status: corev1.ConditionTrue, LastTransitionTime: now},
			{Type: batchv1.JobComplete, Status: corev1.ConditionTrue, LastTransitionTime: now},
		}}
		Expect(k8sClient.Status().Update(ctx, bootstrap)).To(Succeed())

		Expect(k8sClient.Status().Update(ctx, repository)).To(Succeed())

		// A Worktree that was force-deleted while its clone was pending.
		gone := holdset.Holder{Kind: repositoryaccess.KindWorktree, Name: "gone", UID: "gone-uid", Mode: repositoryaccess.Clone}
		gate := repositoryaccess.Gate{Client: k8sClient, Reader: k8sClient}
		_, err = holdset.Update(ctx, gate.Store(repository), func(_ client.Object, state *holdset.State) (bool, error) {
			state.Put(gone)
			return true, nil
		})
		Expect(err).NotTo(HaveOccurred())

		child := &corev1.PersistentVolumeClaim{Name: "gone-clone", Namespace: namespace.Name, Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			StorageClassName: new(testStorageClassName),
			DataSource:       &corev1.TypedLocalObjectReference{Kind: "PersistentVolumeClaim", Name: claim.Name},
			Resources:        corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")}},
		}}
		Expect(k8sClient.Create(ctx, child)).To(Succeed())

		managerCtx, stop := context.WithCancel(ctx)

		done := make(chan error, 1)
		go func() { done <- mgr.Start(managerCtx) }()

		DeferCleanup(func() {
			stop()
			Eventually(done, time.Second*10).Should(Receive(Succeed()))
		})
		Expect(mgr.GetCache().WaitForCacheSync(managerCtx)).To(BeTrue())

		held := func() bool {
			busy, err := gate.Busy(ctx, repository, "next-writer")
			Expect(err).NotTo(HaveOccurred())

			return busy
		}
		Consistently(held, time.Second*2).Should(BeTrue(), "a pending clone keeps its reservation")

		child.Status.Phase = corev1.ClaimBound
		Expect(k8sClient.Status().Update(ctx, child)).To(Succeed())
		Eventually(held, time.Second*10).Should(BeFalse(), "the bound clone wakes the sweep")
	})
})
