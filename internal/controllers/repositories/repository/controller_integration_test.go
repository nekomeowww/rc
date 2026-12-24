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
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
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
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	repositorysyncctrl "github.com/nekomeowww/rc/internal/controllers/repositories/repositorysync"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repotest"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

const (
	repositoryTestRunnerImage = "ghcr.io/example/rc/runner:test"
	testBackoffLimitMessage   = "Job has reached the specified backoff limit"
)

var _ = Describe("Repository Controller", func() {
	It("creates and reports the parent PersistentVolumeClaim", func() {
		const repositoryName = "repository-parent-volume"

		ctx := context.Background()
		key := types.NamespacedName{Name: repositoryName, Namespace: testNamespace}
		repository := &repositoriesv1alpha1.Repository{
			Name: repositoryName, Namespace: testNamespace,
			Spec: repositoriesv1alpha1.RepositorySpec{
				Remote: repositoriesv1alpha1.RepositoryRemoteSpec{URL: testRemoteURL},
				Storage: repositoriesv1alpha1.RepositoryStorageSpec{
					StorageClassName: testStorageClassName,
					Size:             resource.MustParse("1Gi"),
				},
			},
		}
		Expect(k8sClient.Create(ctx, repository)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, repository)).To(Succeed()) })

		reconciler, err := New(repotest.Kube(k8sClient), repositoryTestRunnerImage)
		Expect(err).NotTo(HaveOccurred())
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())

		claim := new(corev1.PersistentVolumeClaim)
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: "repository-" + repositoryName}, claim)).To(Succeed())
		Expect(claim.Spec.StorageClassName).To(HaveValue(Equal(testStorageClassName)))
		Expect(claim.Spec.AccessModes).To(Equal([]corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}))
		Expect(claim.Spec.Resources.Requests[corev1.ResourceStorage]).To(Equal(resource.MustParse("1Gi")))
		Expect(metav1.IsControlledBy(claim, repository)).To(BeTrue())

		persisted := new(repositoriesv1alpha1.Repository)
		Expect(k8sClient.Get(ctx, key, persisted)).To(Succeed())
		ready := meta.FindStatusCondition(persisted.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)
		Expect(ready).NotTo(BeNil())
		Expect(ready.Status).To(Equal(metav1.ConditionFalse))
		Expect(persisted.Status.VolumeClaimName).To(Equal(claim.Name))

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())

		bootstrapJob := new(batchv1.Job)
		Expect(k8sClient.Get(ctx, keyWithName(repoobj.RepositoryBootstrapJobName(repository)), bootstrapJob)).To(Succeed())
		Expect(bootstrapJob.Spec.Template.Spec.Containers[0].Image).To(Equal(repositoryTestRunnerImage))
		Expect(bootstrapJob.Spec.Template.Spec.Volumes[0].PersistentVolumeClaim.ClaimName).To(Equal(claim.Name))
		Expect(bootstrapJob.Spec.Template.Spec.Containers[0].Args).To(ContainElement(testRemoteURL))
		Expect(bootstrapJob.Spec.Template.Spec.SecurityContext.RunAsUser).To(HaveValue(Equal(int64(1000))))
		Expect(bootstrapJob.Spec.Template.Spec.SecurityContext.RunAsGroup).To(HaveValue(Equal(int64(1000))))
		Expect(bootstrapJob.Spec.Template.Spec.SecurityContext.FSGroup).To(HaveValue(Equal(int64(1000))))
		Expect(bootstrapJob.Spec.Template.Spec.SecurityContext.FSGroupChangePolicy).To(HaveValue(Equal(corev1.FSGroupChangeOnRootMismatch)))
		Expect(bootstrapJob.Spec.Template.Spec.Containers[0].Args[1]).To(ContainSubstring("checkout.workers 8"))

		claim.Status.Phase = corev1.ClaimBound
		Expect(k8sClient.Status().Update(ctx, claim)).To(Succeed())

		completedAt := metav1.Now()
		bootstrapJob.Status.StartTime = &completedAt
		bootstrapJob.Status.CompletionTime = &completedAt
		bootstrapJob.Status.Succeeded = 1
		bootstrapJob.Status.Conditions = []batchv1.JobCondition{
			{Type: batchv1.JobSuccessCriteriaMet, Status: corev1.ConditionTrue, LastTransitionTime: completedAt},
			{Type: batchv1.JobComplete, Status: corev1.ConditionTrue, LastTransitionTime: completedAt},
		}
		Expect(k8sClient.Status().Update(ctx, bootstrapJob)).To(Succeed())

		persistedJob := new(batchv1.Job)
		Expect(k8sClient.Get(ctx, keyWithName(repoobj.RepositoryBootstrapJobName(repository)), persistedJob)).To(Succeed())
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Get(ctx, key, persisted)).To(Succeed())
		ready = meta.FindStatusCondition(persisted.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)
		Expect(ready.Status).To(Equal(metav1.ConditionTrue))
		Expect(ready.Reason).To(Equal("RepositoryReady"))
		Expect(persisted.Status.LastUpdatedAt).NotTo(BeNil())
		Expect(persistedJob.Status.CompletionTime).NotTo(BeNil())
		Expect(persisted.Status.LastUpdatedAt.Time).To(Equal(persistedJob.Status.CompletionTime.Time))

		// A controller upgrade should backfill the timestamp from the existing
		// successful Job without re-running the Git bootstrap.
		persisted.Status.LastUpdatedAt = nil
		Expect(k8sClient.Status().Update(ctx, persisted)).To(Succeed())
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Get(ctx, key, persisted)).To(Succeed())
		Expect(persisted.Status.LastUpdatedAt).NotTo(BeNil())
		Expect(persisted.Status.LastUpdatedAt.Time).To(Equal(persistedJob.Status.CompletionTime.Time))
	})

	// ROOT CAUSE:
	//
	// A legacy checkout may report its log tail in the termination message.
	// Copying the tail into retry and failure conditions exposed arbitrary
	// credential-bearing text. Only known diagnostic labels may be repeated.
	It("retries a failed bootstrap and reports the latest attempt's error", func() {
		const repositoryName = "repository-bootstrap-retries"

		ctx := context.Background()
		key := types.NamespacedName{Name: repositoryName, Namespace: testNamespace}
		repository := &repositoriesv1alpha1.Repository{
			Name: repositoryName, Namespace: testNamespace,
			Spec: repositoriesv1alpha1.RepositorySpec{
				Remote: repositoriesv1alpha1.RepositoryRemoteSpec{URL: testRemoteURL},
				Storage: repositoriesv1alpha1.RepositoryStorageSpec{
					StorageClassName: testStorageClassName,
					Size:             resource.MustParse("1Gi"),
				},
			},
		}
		Expect(k8sClient.Create(ctx, repository)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, repository)).To(Succeed()) })

		reconciler, err := New(repotest.Kube(k8sClient), repositoryTestRunnerImage)
		Expect(err).NotTo(HaveOccurred())
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())

		job := new(batchv1.Job)
		Expect(k8sClient.Get(ctx, keyWithName(repoobj.RepositoryBootstrapJobName(repository)), job)).To(Succeed())
		Expect(job.Spec.BackoffLimit).To(HaveValue(BeNumerically(">", 0)), "a transient network error must not be fatal")
		Expect(job.Spec.PodFailurePolicy).NotTo(BeNil())

		failAttempt := func(name, message string, finished time.Time) {
			pod := &corev1.Pod{
				Name: name, Namespace: testNamespace, Labels: map[string]string{batchv1.JobNameLabel: job.Name},
				Spec: *job.Spec.Template.Spec.DeepCopy(),
			}
			Expect(controllerutil.SetControllerReference(job, pod, k8sClient.Scheme())).To(Succeed())
			Expect(k8sClient.Create(ctx, pod)).To(Succeed())
			DeferCleanup(func() { Expect(k8sClient.Delete(ctx, pod)).To(Succeed()) })

			pod.Status.Phase = corev1.PodFailed
			pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
				Name:  repoobj.RepositoryCheckoutContainer,
				Image: job.Spec.Template.Spec.Containers[0].Image,
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
					ExitCode:   128,
					FinishedAt: metav1.NewTime(finished),
					Message:    message,
				}},
			}}
			Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())
		}
		started := metav1.NewTime(time.Now().Add(-time.Hour).Truncate(time.Second))
		failAttempt("repository-bootstrap-retries-a", "error: RPC failed; curl 56 recv error private-marker\nfatal: early EOF\n", started.Add(time.Minute))
		job.Status.StartTime = &started
		job.Status.Failed = 1
		Expect(k8sClient.Status().Update(ctx, job)).To(Succeed())
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())

		persisted := new(repositoriesv1alpha1.Repository)
		Expect(k8sClient.Get(ctx, key, persisted)).To(Succeed())
		ready := meta.FindStatusCondition(persisted.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)
		Expect(ready.Status).To(Equal(metav1.ConditionFalse))
		Expect(ready.Reason).To(Equal("Initializing"), "a retrying bootstrap is still in progress")
		Expect(ready.Message).To(ContainSubstring("fatal: early EOF"))
		Expect(ready.Message).NotTo(ContainSubstring("private-marker"))

		failAttempt("repository-bootstrap-retries-b", "fatal: unable to access remote: Could not resolve host private-marker\n", started.Add(2*time.Minute))
		Expect(k8sClient.Get(ctx, keyWithName(job.Name), job)).To(Succeed())

		failedAt := metav1.NewTime(started.Add(3 * time.Minute))
		job.Status.Failed = 2
		job.Status.Conditions = []batchv1.JobCondition{
			{Type: batchv1.JobFailureTarget, Status: corev1.ConditionTrue, Reason: batchv1.JobReasonBackoffLimitExceeded, LastTransitionTime: failedAt},
			{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: batchv1.JobReasonBackoffLimitExceeded, Message: testBackoffLimitMessage, LastTransitionTime: failedAt},
		}
		Expect(k8sClient.Status().Update(ctx, job)).To(Succeed())
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Get(ctx, key, persisted)).To(Succeed())
		ready = meta.FindStatusCondition(persisted.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)
		Expect(ready.Status).To(Equal(metav1.ConditionFalse))
		Expect(ready.Reason).To(Equal("BootstrapFailed"))
		Expect(ready.Message).To(ContainSubstring("2 attempt(s)"))
		Expect(ready.Message).NotTo(ContainSubstring("private-marker"))
		Expect(ready.Message).To(ContainSubstring("Could not resolve host"), "report the latest attempt, not the generic Job message")
	})

	It("waits for a terminating parent PersistentVolumeClaim of a deleted Repository", func() {
		const repositoryName = "repository-recloned"

		ctx := context.Background()
		key := types.NamespacedName{Name: repositoryName, Namespace: testNamespace}
		newRepository := func() *repositoriesv1alpha1.Repository {
			return &repositoriesv1alpha1.Repository{
				Name: repositoryName, Namespace: testNamespace,
				Spec: repositoriesv1alpha1.RepositorySpec{
					Remote: repositoriesv1alpha1.RepositoryRemoteSpec{URL: testRemoteURL},
					Storage: repositoriesv1alpha1.RepositoryStorageSpec{
						StorageClassName: testStorageClassName,
						Size:             resource.MustParse("1Gi"),
					},
				},
			}
		}
		reconciler, err := New(repotest.Kube(k8sClient), repositoryTestRunnerImage)
		Expect(err).NotTo(HaveOccurred())

		previous := newRepository()
		Expect(k8sClient.Create(ctx, previous)).To(Succeed())
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())

		claimKey := keyWithName("repository-" + repositoryName)
		claim := new(corev1.PersistentVolumeClaim)
		Expect(k8sClient.Get(ctx, claimKey, claim)).To(Succeed())
		// envtest runs no garbage collector or PVC protection controller, so a
		// finalizer holds the old claim in Terminating like a slow volume would.
		claim.Finalizers = append(claim.Finalizers, "example.com/hold")
		Expect(k8sClient.Update(ctx, claim)).To(Succeed())
		Expect(k8sClient.Delete(ctx, claim)).To(Succeed())
		Expect(k8sClient.Delete(ctx, previous)).To(Succeed())

		current := newRepository()
		Expect(k8sClient.Create(ctx, current)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, current)).To(Succeed()) })

		result, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
		// The claim's deletion event starts the next pass; there is no poll.
		Expect(result.RequeueAfter).To(BeZero())

		persisted := new(repositoriesv1alpha1.Repository)
		Expect(k8sClient.Get(ctx, key, persisted)).To(Succeed())
		ready := meta.FindStatusCondition(persisted.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)
		Expect(ready.Status).To(Equal(metav1.ConditionFalse))
		Expect(ready.Reason).To(Equal("VolumeClaimTerminating"), "an old claim that is going away is not a conflict")
		Expect(ready.Message).To(ContainSubstring(claim.Name))

		Expect(k8sClient.Get(ctx, claimKey, claim)).To(Succeed())
		claim.Finalizers = nil
		Expect(k8sClient.Update(ctx, claim)).To(Succeed())
		Eventually(func() bool {
			return apierrors.IsNotFound(k8sClient.Get(ctx, claimKey, new(corev1.PersistentVolumeClaim)))
		}).Should(BeTrue())

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Get(ctx, claimKey, claim)).To(Succeed())
		Expect(metav1.IsControlledBy(claim, current)).To(BeTrue())
		Expect(k8sClient.Get(ctx, key, persisted)).To(Succeed())
		ready = meta.FindStatusCondition(persisted.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)
		Expect(ready.Reason).To(Equal("Provisioning"))
	})

	It("fails a sync request at once when the Repository bootstrap failed", func() {
		const repositoryName = "repository-sync-after-failure"

		ctx := context.Background()
		repository := &repositoriesv1alpha1.Repository{
			Name: repositoryName, Namespace: testNamespace,
			Spec: repositoriesv1alpha1.RepositorySpec{
				Remote: repositoriesv1alpha1.RepositoryRemoteSpec{URL: testRemoteURL},
				Storage: repositoriesv1alpha1.RepositoryStorageSpec{
					StorageClassName: testStorageClassName,
					Size:             resource.MustParse("1Gi"),
				},
			},
		}
		Expect(k8sClient.Create(ctx, repository)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, repository)).To(Succeed()) })

		repository.Status.ObservedGeneration = repository.Generation
		repository.Status.VolumeClaimName = "repository-" + repositoryName
		repository.Status.Conditions = []metav1.Condition{{
			Type:               repositoriesv1alpha1.RepositoryConditionStorageReady,
			Status:             metav1.ConditionFalse,
			ObservedGeneration: repository.Generation,
			Reason:             "BootstrapFailed",
			Message:            "fatal: early EOF",
			LastTransitionTime: metav1.Now(),
		}}
		Expect(k8sClient.Status().Update(ctx, repository)).To(Succeed())

		request := &repositoriesv1alpha1.RepositorySync{
			Name: repositoryName + "-sync", Namespace: testNamespace,
			Spec: repositoriesv1alpha1.RepositorySyncSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repositoryName}},
		}
		Expect(k8sClient.Create(ctx, request)).To(Succeed())
		reconciler, err := repositorysyncctrl.New(repotest.Kube(k8sClient), repositoryTestRunnerImage)
		Expect(err).NotTo(HaveOccurred())

		requestKey := client.ObjectKeyFromObject(request)
		for range 3 {
			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: requestKey})
			Expect(err).NotTo(HaveOccurred())
		}

		Expect(k8sClient.Get(ctx, requestKey, request)).To(Succeed())
		succeeded := meta.FindStatusCondition(request.Status.Conditions, repositoriesv1alpha1.RepositorySyncConditionSucceeded)
		Expect(succeeded).NotTo(BeNil())
		Expect(succeeded.Status).To(Equal(metav1.ConditionFalse))
		Expect(succeeded.Message).To(ContainSubstring("fatal: early EOF"))
		// The finalizer stays until deletion; a failed request is deleted at
		// once because it never held the Repository.
		Expect(k8sClient.Delete(ctx, request)).To(Succeed())
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: requestKey})
		Expect(err).NotTo(HaveOccurred())
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, requestKey, new(repositoriesv1alpha1.RepositorySync)))).To(BeTrue(), "a failed request releases the Repository and can expire")
	})

	It("rejects a non-positive parent volume size", func() {
		repository := &repositoriesv1alpha1.Repository{
			Name: "repository-zero-size", Namespace: testNamespace,
			Spec: repositoriesv1alpha1.RepositorySpec{
				Remote: repositoriesv1alpha1.RepositoryRemoteSpec{URL: testRemoteURL},
				Storage: repositoriesv1alpha1.RepositoryStorageSpec{
					StorageClassName: testStorageClassName,
					Size:             resource.MustParse("0"),
				},
			},
		}
		Expect(k8sClient.Create(context.Background(), repository)).NotTo(Succeed())
	})

	It("mounts SSH credential references into the bootstrap Job", func() {
		const credentialName = "git-ssh"

		repository := &repositoriesv1alpha1.Repository{
			Name: "repository-bootstrap-ssh", Namespace: testNamespace, Generation: 1,
			Spec: repositoriesv1alpha1.RepositorySpec{
				Remote: repositoriesv1alpha1.RepositoryRemoteSpec{
					URL: "ssh://git@example.test/repository.git",
					CredentialRef: &repositoriesv1alpha1.RepositoryCredentialReference{
						Name: credentialName,
					},
				},
				Storage: repositoriesv1alpha1.RepositoryStorageSpec{
					StorageClassName: testStorageClassName,
					Size:             resource.MustParse("1Gi"),
				},
			},
		}
		credential := &configsv1alpha1.Credential{
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeSSHPrivateKey,
				SSHPrivateKey: &configsv1alpha1.SSHPrivateKeyCredential{
					PrivateKeyRef: configsv1alpha1.SecretKeyReference{Name: credentialName, Key: "private-key"},
					KnownHostsRef: configsv1alpha1.SecretKeyReference{Name: credentialName, Key: "known-hosts"},
				},
			},
		}

		job := repoobj.BuildCheckoutJob(repository, repoobj.RepositoryBootstrapJobName(repository), repositoryTestRunnerImage, credential)
		container := job.Spec.Template.Spec.Containers[0]
		Expect(container.Env).To(ContainElement(corev1.EnvVar{
			Name:  "GIT_SSH_COMMAND",
			Value: "ssh -i /run/rc/credentials/ssh-private-key -o UserKnownHostsFile=/run/rc/credentials/ssh-known-hosts -o IdentitiesOnly=yes",
		}))
		Expect(job.Spec.Template.Spec.Volumes[1].Secret.SecretName).To(Equal(credentialName))
		Expect(job.Spec.Template.Spec.Volumes[2].Secret.SecretName).To(Equal(credentialName))
		Expect(container.Args).To(ContainElement("ssh"))
	})

	It("does not initialize submodules unless requested", func() {
		repository := &repositoriesv1alpha1.Repository{
			Name: "repository-bootstrap-without-submodules", Namespace: testNamespace, Generation: 1,
			Spec: repositoriesv1alpha1.RepositorySpec{
				Remote: repositoriesv1alpha1.RepositoryRemoteSpec{URL: testRemoteURL},
				Storage: repositoriesv1alpha1.RepositoryStorageSpec{
					StorageClassName: testStorageClassName,
					Size:             resource.MustParse("1Gi"),
				},
			},
		}

		job := repoobj.BuildCheckoutJob(repository, repoobj.RepositoryBootstrapJobName(repository), repositoryTestRunnerImage, nil)
		args := job.Spec.Template.Spec.Containers[0].Args

		Expect(args[5]).To(Equal(string(repoobj.RepositorySubmoduleModeNone)))
	})

	It("initializes direct submodules when requested", func() {
		repository := &repositoriesv1alpha1.Repository{
			Name: "repository-bootstrap-direct-submodules", Namespace: testNamespace, Generation: 1,
			Spec: repositoriesv1alpha1.RepositorySpec{
				Remote:     repositoriesv1alpha1.RepositoryRemoteSpec{URL: testRemoteURL},
				Submodules: &repositoriesv1alpha1.RepositorySubmodulesSpec{},
				Storage: repositoriesv1alpha1.RepositoryStorageSpec{
					StorageClassName: testStorageClassName,
					Size:             resource.MustParse("1Gi"),
				},
			},
		}

		job := repoobj.BuildCheckoutJob(repository, repoobj.RepositoryBootstrapJobName(repository), repositoryTestRunnerImage, nil)
		args := job.Spec.Template.Spec.Containers[0].Args

		Expect(args[5]).To(Equal(string(repoobj.RepositorySubmoduleModeDirect)))
	})

	It("initializes nested submodules recursively after synchronizing the checkout", func() {
		repository := &repositoriesv1alpha1.Repository{
			Name: "repository-bootstrap-submodules", Namespace: testNamespace, Generation: 1,
			Spec: repositoriesv1alpha1.RepositorySpec{
				Remote: repositoriesv1alpha1.RepositoryRemoteSpec{URL: testRemoteURL},
				Submodules: &repositoriesv1alpha1.RepositorySubmodulesSpec{
					Recursive: true,
				},
				Storage: repositoriesv1alpha1.RepositoryStorageSpec{
					StorageClassName: testStorageClassName,
					Size:             resource.MustParse("1Gi"),
				},
			},
		}

		job := repoobj.BuildCheckoutJob(repository, repoobj.RepositoryBootstrapJobName(repository), repositoryTestRunnerImage, nil)
		args := job.Spec.Template.Spec.Containers[0].Args
		script := args[1]
		resetIndex := strings.Index(script, "git -C /repository reset --hard")
		syncIndex := strings.Index(script, "git -C /repository submodule sync $recursive")
		updateIndex := strings.Index(script, "git -C /repository submodule update --init $recursive")
		verifyIndex := strings.Index(script, "git -C /repository rev-parse --verify HEAD")

		Expect(args[5]).To(Equal(string(repoobj.RepositorySubmoduleModeRecursive)))
		Expect(args[6]).To(Equal(string(repositoriesv1alpha1.RepositorySubmoduleFailurePolicyFail)), "fail on a submodule by default")
		Expect(resetIndex).To(BeNumerically(">=", 0), "reset the parent checkout")
		Expect(syncIndex).To(BeNumerically(">", resetIndex), "sync nested submodule URLs after reset")
		Expect(updateIndex).To(BeNumerically(">", syncIndex), "initialize nested submodules after syncing URLs")
		Expect(verifyIndex).To(BeNumerically(">", updateIndex), "report success only after submodules are ready")
	})

	It("accepts a full Git ref or commit and rejects a shorthand ref", func() {
		ctx := context.Background()

		validRefs := []string{
			"refs/heads/main",
			"refs/tags/v1.0.0",
			"refs/pull/42/head",
			"0123456789abcdef0123456789abcdef01234567",
			"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		}
		for index, ref := range validRefs {
			repository := &repositoriesv1alpha1.Repository{
				Name: fmt.Sprintf("repository-valid-ref-%d", index), Namespace: testNamespace,
				Spec: repositoriesv1alpha1.RepositorySpec{
					Remote: repositoriesv1alpha1.RepositoryRemoteSpec{URL: testRemoteURL},
					Ref:    ref,
					Storage: repositoriesv1alpha1.RepositoryStorageSpec{
						StorageClassName: testStorageClassName,
						Size:             resource.MustParse("1Gi"),
					},
				},
			}
			Expect(k8sClient.Create(ctx, repository)).To(Succeed())
			Expect(k8sClient.Delete(ctx, repository)).To(Succeed())
		}

		repository := &repositoriesv1alpha1.Repository{
			Name: "repository-shorthand-ref", Namespace: testNamespace,
			Spec: repositoriesv1alpha1.RepositorySpec{
				Remote: repositoriesv1alpha1.RepositoryRemoteSpec{URL: testRemoteURL},
				Ref:    "main",
				Storage: repositoriesv1alpha1.RepositoryStorageSpec{
					StorageClassName: testStorageClassName,
					Size:             resource.MustParse("1Gi"),
				},
			},
		}
		Expect(k8sClient.Create(ctx, repository)).NotTo(Succeed())
	})

	It("requires an explicit opt-in for an unencrypted HTTP remote", func() {
		ctx := context.Background()
		insecureRemote := repositoriesv1alpha1.RepositoryRemoteSpec{URL: "http://git.example.test/repository.git"}
		repository := &repositoriesv1alpha1.Repository{
			Name: "repository-insecure-http", Namespace: testNamespace,
			Spec: repositoriesv1alpha1.RepositorySpec{
				Remote: insecureRemote,
				Storage: repositoriesv1alpha1.RepositoryStorageSpec{
					StorageClassName: testStorageClassName,
					Size:             resource.MustParse("1Gi"),
				},
			},
		}
		Expect(k8sClient.Create(ctx, repository)).NotTo(Succeed())

		repository.Name = "repository-allowed-http"
		repository.Spec.Remote.AllowInsecureHTTP = true
		Expect(k8sClient.Create(ctx, repository)).To(Succeed())
		Expect(k8sClient.Delete(ctx, repository)).To(Succeed())

		repository.Name = "repository-uppercase-http"
		repository.Spec.Remote.URL = "HTTP://git.example.test/repository.git"
		repository.Spec.Remote.AllowInsecureHTTP = false
		Expect(k8sClient.Create(ctx, repository)).NotTo(Succeed())
	})

	It("rejects a Repository without a remote URL", func() {
		repository := &repositoriesv1alpha1.Repository{
			Name: "repository-missing-remote-url", Namespace: testNamespace,
			Spec: repositoriesv1alpha1.RepositorySpec{
				Storage: repositoriesv1alpha1.RepositoryStorageSpec{
					StorageClassName: testStorageClassName,
					Size:             resource.MustParse("1Gi"),
				},
			},
		}
		Expect(k8sClient.Create(context.Background(), repository)).NotTo(Succeed())
	})
})

func keyWithName(name string) types.NamespacedName {
	return types.NamespacedName{Name: name, Namespace: testNamespace}
}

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
		gone := holdset.Holder{Kind: volumeaccess.KindWorktree, Name: "gone", UID: "gone-uid", Mode: volumeaccess.Clone}
		gate := volumeaccess.Gate{Client: k8sClient, Reader: k8sClient}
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
