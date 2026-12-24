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

package repositorysyncctrl

import (
	"context"
	"strings"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	repositoryctrl "github.com/nekomeowww/rc/internal/controllers/repositories/repository"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repotest"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
)

var _ = Describe("RepositorySync retention", func() {
	It("defaults to three days and rejects negative retention", func() {
		ctx := context.Background()
		request := &repositoriesv1alpha1.RepositorySync{Name: "sync-retention-default", Namespace: testNamespace, Spec: repositoriesv1alpha1.RepositorySyncSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: "retention-source"}}}
		Expect(k8sClient.Create(ctx, request)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, request)).To(Succeed()) })
		Expect(request.Spec.TTLSecondsAfterFinished).To(HaveValue(Equal(int32(259200))))
		invalid := &repositoriesv1alpha1.RepositorySync{Name: "sync-retention-negative", Namespace: testNamespace, Spec: repositoriesv1alpha1.RepositorySyncSpec{RepositoryRef: request.Spec.RepositoryRef, TTLSecondsAfterFinished: new(int32(-1))}}
		Expect(apierrors.IsInvalid(k8sClient.Create(ctx, invalid))).To(BeTrue())
	})
	It("deletes an expired request after removing its access finalizer", func() {
		ctx := context.Background()
		request := &repositoriesv1alpha1.RepositorySync{Name: "sync-retention-zero", Namespace: testNamespace, Finalizers: []string{Finalizer}, Spec: repositoriesv1alpha1.RepositorySyncSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: "retention-source"}, TTLSecondsAfterFinished: new(int32(0))}}
		Expect(k8sClient.Create(ctx, request)).To(Succeed())

		now := metav1.Now()
		request.Status.CompletedAt = &now
		request.Status.Conditions = []metav1.Condition{{Type: repositoriesv1alpha1.RepositorySyncConditionSucceeded, Status: metav1.ConditionFalse, Reason: "RepositoryNotFound", Message: "Repository does not exist", LastTransitionTime: now, ObservedGeneration: request.Generation}}
		Expect(k8sClient.Status().Update(ctx, request)).To(Succeed())
		r, err := New(repotest.Kube(k8sClient), testRunnerImage)
		Expect(err).NotTo(HaveOccurred())
		// One pass deletes the expired request and the next releases its
		// finalizer.
		for range 2 {
			_, err = r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(request)})
			Expect(err).NotTo(HaveOccurred())
		}

		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, client.ObjectKeyFromObject(request), new(repositoriesv1alpha1.RepositorySync)))).To(BeTrue())
	})
	// ROOT CAUSE:
	//
	// The test above persists a terminal result before the first pass, so it
	// never ran the pass that records a result and expires the request at
	// once. That pass deleted the request before its status write, and the
	// next pass failed the Repository for a sync that succeeded.
	//
	// This test runs a request from a running Job to its deletion.
	It("records a successful result before a zero retention deletes the request", func() {
		ctx := context.Background()
		now := metav1.Now()
		repository := &repositoriesv1alpha1.Repository{Name: "retention-zero-source", Namespace: testNamespace, Spec: repositoriesv1alpha1.RepositorySpec{
			Remote:  repositoriesv1alpha1.RepositoryRemoteSpec{URL: testRemoteURL},
			Storage: repositoriesv1alpha1.RepositoryStorageSpec{StorageClassName: testStorageClassName, Size: resource.MustParse("1Gi")},
		}}
		Expect(k8sClient.Create(ctx, repository)).To(Succeed())
		DeferCleanup(func() { Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, repository))).To(Succeed()) })

		repository.Status = repositoriesv1alpha1.RepositoryStatus{ObservedGeneration: repository.Generation, VolumeClaimName: repository.Name, Conditions: []metav1.Condition{{
			Type: repositoriesv1alpha1.RepositoryConditionStorageReady, Status: metav1.ConditionTrue, Reason: "RepositoryReady", Message: "ready", ObservedGeneration: repository.Generation, LastTransitionTime: now,
		}}}
		Expect(k8sClient.Status().Update(ctx, repository)).To(Succeed())

		// The bound parent volume and the completed bootstrap of a ready
		// Repository.
		claim := repoobj.ParentVolumeClaim(repository, repository.Name)
		Expect(controllerutil.SetControllerReference(repository, claim, k8sClient.Scheme())).To(Succeed())
		Expect(k8sClient.Create(ctx, claim)).To(Succeed())
		claim.Status.Phase = corev1.ClaimBound
		Expect(k8sClient.Status().Update(ctx, claim)).To(Succeed())

		bootstrap := repoobj.BuildCheckoutJob(repository, repoobj.RepositoryBootstrapJobName(repository), testRunnerImage, nil)
		Expect(controllerutil.SetControllerReference(repository, bootstrap, k8sClient.Scheme())).To(Succeed())
		Expect(k8sClient.Create(ctx, bootstrap)).To(Succeed())
		bootstrap.Status = completedJobStatus(now)
		Expect(k8sClient.Status().Update(ctx, bootstrap)).To(Succeed())

		request := &repositoriesv1alpha1.RepositorySync{Name: "sync-retention-zero-success", Namespace: testNamespace, Spec: repositoriesv1alpha1.RepositorySyncSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repository.Name}, TTLSecondsAfterFinished: new(int32(0))}}
		Expect(k8sClient.Create(ctx, request)).To(Succeed())

		r, err := New(repotest.Kube(k8sClient), testRunnerImage)
		Expect(err).NotTo(HaveOccurred())

		parent, err := repositoryctrl.New(repotest.Kube(k8sClient), testRunnerImage)
		Expect(err).NotTo(HaveOccurred())

		// A sync pass, then the Repository pass its change starts in a manager.
		reconcileRequest := func() {
			_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(request)})
			Expect(err).NotTo(HaveOccurred())
			_, err = parent.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(repository)})
			Expect(err).NotTo(HaveOccurred())
		}

		reconcileRequest()

		job := new(batchv1.Job)
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(request), job)).To(Succeed())

		pod := &corev1.Pod{Name: "sync-retention-zero-success-pod", Namespace: testNamespace, Labels: map[string]string{batchv1.JobNameLabel: job.Name}, Spec: corev1.PodSpec{
			RestartPolicy: corev1.RestartPolicyNever,
			Containers:    []corev1.Container{{Name: repoobj.RepositoryCheckoutContainer, Image: testRunnerImage}},
		}}
		Expect(controllerutil.SetControllerReference(job, pod, k8sClient.Scheme())).To(Succeed())
		Expect(k8sClient.Create(ctx, pod)).To(Succeed())
		pod.Status = corev1.PodStatus{Phase: corev1.PodSucceeded, ContainerStatuses: []corev1.ContainerStatus{{
			Name: repoobj.RepositoryCheckoutContainer, Image: testRunnerImage, ImageID: testRunnerImage,
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0, Message: strings.Repeat("a", 40) + "\n", StartedAt: now, FinishedAt: now}},
		}}}
		Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())

		job.Status = completedJobStatus(now)
		Expect(k8sClient.Status().Update(ctx, job)).To(Succeed())

		for range 8 {
			if apierrors.IsNotFound(k8sClient.Get(ctx, client.ObjectKeyFromObject(request), new(repositoriesv1alpha1.RepositorySync))) {
				break
			}

			reconcileRequest()

			// envtest runs no garbage collector: remove the stopped Job the
			// way foreground deletion would.
			current := new(batchv1.Job)
			if k8sClient.Get(ctx, client.ObjectKeyFromObject(job), current) == nil && !current.DeletionTimestamp.IsZero() {
				current.Finalizers = nil
				Expect(k8sClient.Update(ctx, current)).To(Succeed())
			}
		}

		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, client.ObjectKeyFromObject(request), new(repositoriesv1alpha1.RepositorySync)))).To(BeTrue())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(repository), repository)).To(Succeed())
		Expect(meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)).To(HaveField("Status", metav1.ConditionTrue))
	})
})

// completedJobStatus is the status the Job controller writes for a Job whose
// one Pod succeeded at now.
func completedJobStatus(now metav1.Time) batchv1.JobStatus {
	return batchv1.JobStatus{
		StartTime:      &now,
		CompletionTime: &now,
		Succeeded:      1,
		Conditions: []batchv1.JobCondition{
			{Type: batchv1.JobSuccessCriteriaMet, Status: corev1.ConditionTrue, LastTransitionTime: now},
			{Type: batchv1.JobComplete, Status: corev1.ConditionTrue, LastTransitionTime: now},
		},
	}
}
