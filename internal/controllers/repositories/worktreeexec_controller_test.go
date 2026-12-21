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

package repositories

import (
	"context"
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	batchv1 "k8s.io/api/batch/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

const (
	testWorktreeExecName = "feature-exec"
	testWorktreeExecTree = "feature"
	testWorktreeExecGit  = "git"
	testWorktreeExecArg  = "--short"
	testWorktreeUID      = "worktree-uid"
	testExecUID          = "exec-uid"
	testWorkspaceUID     = "workspace-uid"
	testRunnerImage      = "runner:test"
	testReadyReason      = "WorktreeReady"
)

var _ = Describe("WorktreeExec Job", func() {
	It("executes the exact argv in the native Worktree child volume", func() {
		exec := &repositoriesv1alpha1.WorktreeExec{
			Name: testWorktreeExecName, Namespace: testNamespace,
			Spec: repositoriesv1alpha1.WorktreeExecSpec{
				WorktreeRef: repositoriesv1alpha1.WorktreeReference{Name: testWorktreeExecTree},
				Command:     []string{testWorktreeExecGit, testStatusArgument, testWorktreeExecArg},
			},
		}
		worktree := &repositoriesv1alpha1.Worktree{
			Name: testWorktreeExecTree, Namespace: testNamespace,
			Status: repositoriesv1alpha1.WorktreeStatus{
				VolumeClaimName: "feature-pvc", WorktreePath: "/repository/worktree/feature",
			},
		}

		job := repoobj.BuildWorktreeExecJob(exec, worktree, testRunnerImage)
		container := job.Spec.Template.Spec.Containers[0]
		Expect(container.Command).To(Equal([]string{testWorktreeExecGit}))
		Expect(container.Args).To(Equal([]string{testStatusArgument, testWorktreeExecArg}))
		Expect(container.WorkingDir).To(Equal(worktrees.NativeWorktreeMountPath(worktree.Name)))
		Expect(container.VolumeMounts[0].MountPath).To(Equal(worktrees.VolumeRootMountPath(worktree.Name)))
		Expect(job.Spec.Template.Spec.Volumes[0].PersistentVolumeClaim.ClaimName).To(Equal("feature-pvc"))
	})

	It("uses the volume root for an in-place generated Worktree", func() {
		exec := &repositoriesv1alpha1.WorktreeExec{
			Spec: repositoriesv1alpha1.WorktreeExecSpec{Command: []string{"pwd"}},
		}
		worktree := &repositoriesv1alpha1.Worktree{
			Name:   "generated",
			Status: repositoriesv1alpha1.WorktreeStatus{WorktreePath: repoobj.WorkerMountPath},
		}

		job := repoobj.BuildWorktreeExecJob(exec, worktree, testRunnerImage)
		Expect(job.Spec.Template.Spec.Containers[0].WorkingDir).To(Equal(worktrees.VolumeRootMountPath(worktree.Name)))
	})

	It("waits when a Workspace holds the Worktree for writing", func() {
		scheme := runtime.NewScheme()
		Expect(repositoriesv1alpha1.AddToScheme(scheme)).To(Succeed())
		Expect(coordinationv1.AddToScheme(scheme)).To(Succeed())

		worktree := withHolders(readyWorktreeForExec(), workspaceWriter())
		exec := worktreeExecWithRecordedJob()
		client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(worktree, exec).Build()
		reconciler := &WorktreeExecReconciler{Client: client, APIReader: client, Scheme: scheme}

		acquired, err := reconciler.acquireClaim(context.Background(), exec, worktree)

		Expect(err).NotTo(HaveOccurred())
		Expect(acquired).To(BeFalse())
	})

	It("waits while a legacy write Lease from an older rcctl has another holder", func() {
		scheme := runtime.NewScheme()
		Expect(repositoriesv1alpha1.AddToScheme(scheme)).To(Succeed())
		Expect(coordinationv1.AddToScheme(scheme)).To(Succeed())

		worktree := readyWorktreeForExec()
		exec := worktreeExecWithRecordedJob()
		workspaceHolder := testWorkspaceUID
		lease := &coordinationv1.Lease{
			Name: worktrees.LegacyWriteLeaseName(worktree), Namespace: testNamespace,
			Spec: coordinationv1.LeaseSpec{HolderIdentity: &workspaceHolder},
		}
		client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(worktree, exec, lease).Build()
		reconciler := &WorktreeExecReconciler{Client: client, APIReader: client, Scheme: scheme}

		acquired, err := reconciler.acquireClaim(context.Background(), exec, worktree)

		Expect(err).NotTo(HaveOccurred())
		Expect(acquired).To(BeFalse())
		Expect(client.Delete(context.Background(), lease)).To(Succeed())
		acquired, err = reconciler.acquireClaim(context.Background(), exec, worktree)
		Expect(err).NotTo(HaveOccurred())
		Expect(acquired).To(BeTrue(), "garbage collection of the legacy Lease releases the writer")
	})

	It("releases its writer holder and legacy Lease after execution", func() {
		scheme := runtime.NewScheme()
		Expect(repositoriesv1alpha1.AddToScheme(scheme)).To(Succeed())
		Expect(coordinationv1.AddToScheme(scheme)).To(Succeed())

		exec := worktreeExecWithRecordedJob()
		worktree := withHolders(readyWorktreeForExec(), repoobj.ExecHolder(exec))
		holder := string(exec.UID)
		lease := &coordinationv1.Lease{
			Name: worktrees.LegacyWriteLeaseName(worktree), Namespace: testNamespace, Labels: map[string]string{worktrees.LegacyHolderLabel: exec.Name},
			Spec: coordinationv1.LeaseSpec{HolderIdentity: &holder},
		}
		client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(worktree, lease).Build()
		reconciler := &WorktreeExecReconciler{Client: client, APIReader: client, Scheme: scheme}

		Expect(reconciler.releaseClaim(context.Background(), exec)).To(Succeed())

		persisted := new(coordinationv1.Lease)
		err := client.Get(context.Background(), types.NamespacedName{Name: lease.Name, Namespace: lease.Namespace}, persisted)
		Expect(apierrors.IsNotFound(err)).To(BeTrue())
		Expect(worktreeHolders(client, worktree)).To(BeEmpty())
	})

	It("marks a recorded missing Job lost instead of executing the command again", func() {
		scheme := runtime.NewScheme()
		Expect(clientgoscheme.AddToScheme(scheme)).To(Succeed())
		Expect(repositoriesv1alpha1.AddToScheme(scheme)).To(Succeed())

		worktree := readyWorktreeForExec()
		exec := worktreeExecWithRecordedJob()
		client := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&repositoriesv1alpha1.WorktreeExec{}).WithObjects(worktree, exec).Build()
		reconciler := &WorktreeExecReconciler{Client: client, APIReader: client, Scheme: scheme, RunnerImage: testRunnerImage}

		_, err := reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: clientObjectKey(exec)})

		Expect(err).NotTo(HaveOccurred())

		job := new(batchv1.Job)
		Expect(apierrors.IsNotFound(client.Get(context.Background(), clientObjectKey(exec), job))).To(BeTrue())

		persisted := new(repositoriesv1alpha1.WorktreeExec)
		Expect(client.Get(context.Background(), clientObjectKey(exec), persisted)).To(Succeed())
		condition := meta.FindStatusCondition(persisted.Status.Conditions, repositoriesv1alpha1.WorktreeExecConditionSucceeded)
		Expect(condition).NotTo(BeNil())
		Expect(condition.Status).To(Equal(metav1.ConditionFalse))
		Expect(condition.Reason).To(Equal("JobLost"))
	})

	It("restores a missing writer holder while a Job is running", func() {
		scheme := runtime.NewScheme()
		Expect(clientgoscheme.AddToScheme(scheme)).To(Succeed())
		Expect(repositoriesv1alpha1.AddToScheme(scheme)).To(Succeed())

		worktree := readyWorktreeForExec()
		exec := worktreeExecWithRecordedJob()
		job := runningWorktreeExecJob(scheme, exec)
		client := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&repositoriesv1alpha1.WorktreeExec{}, &batchv1.Job{}).WithObjects(worktree, exec, job).Build()
		reconciler := &WorktreeExecReconciler{Client: client, APIReader: client, Scheme: scheme, RunnerImage: testRunnerImage}

		_, err := reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: clientObjectKey(exec)})

		Expect(err).NotTo(HaveOccurred())

		holders := worktreeHolders(client, worktree)
		Expect(holders).To(HaveLen(1))
		Expect(holders[0].UID).To(Equal(exec.UID))
		Expect(holders[0].Mode).To(Equal(worktrees.Write))
	})

	It("stops a running Job when another writer holds its Worktree", func() {
		scheme := runtime.NewScheme()
		Expect(clientgoscheme.AddToScheme(scheme)).To(Succeed())
		Expect(repositoriesv1alpha1.AddToScheme(scheme)).To(Succeed())

		worktree := withHolders(readyWorktreeForExec(), workspaceWriter())
		exec := worktreeExecWithRecordedJob()
		job := runningWorktreeExecJob(scheme, exec)
		client := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&repositoriesv1alpha1.WorktreeExec{}, &batchv1.Job{}).WithObjects(worktree, exec, job).Build()
		reconciler := &WorktreeExecReconciler{Client: client, APIReader: client, Scheme: scheme, RunnerImage: testRunnerImage}

		_, err := reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: clientObjectKey(exec)})

		Expect(err).NotTo(HaveOccurred())

		persistedJob := new(batchv1.Job)
		Expect(apierrors.IsNotFound(client.Get(context.Background(), clientObjectKey(exec), persistedJob))).To(BeTrue())

		persisted := new(repositoriesv1alpha1.WorktreeExec)
		Expect(client.Get(context.Background(), clientObjectKey(exec), persisted)).To(Succeed())
		condition := meta.FindStatusCondition(persisted.Status.Conditions, repositoriesv1alpha1.WorktreeExecConditionSucceeded)
		Expect(condition).NotTo(BeNil())
		Expect(condition.Status).To(Equal(metav1.ConditionUnknown))
		Expect(condition.Reason).To(Equal("StoppingAfterWriterLost"))

		_, err = reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: clientObjectKey(exec)})

		Expect(err).NotTo(HaveOccurred())
		Expect(client.Get(context.Background(), clientObjectKey(exec), persisted)).To(Succeed())
		condition = meta.FindStatusCondition(persisted.Status.Conditions, repositoriesv1alpha1.WorktreeExecConditionSucceeded)
		Expect(condition).NotTo(BeNil())
		Expect(condition.Status).To(Equal(metav1.ConditionFalse))
		Expect(condition.Reason).To(Equal("WriterLost"))
	})

	It("records the execution before an ambiguous Job creation failure", func() {
		scheme := runtime.NewScheme()
		Expect(clientgoscheme.AddToScheme(scheme)).To(Succeed())
		Expect(repositoriesv1alpha1.AddToScheme(scheme)).To(Succeed())

		worktree := readyWorktreeForExec()
		exec := worktreeExecWithRecordedJob()
		exec.Status = repositoriesv1alpha1.WorktreeExecStatus{}
		baseClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&repositoriesv1alpha1.WorktreeExec{}).WithObjects(worktree, exec).Build()
		createErr := errors.New("injected ambiguous Job creation error")
		observingClient := &failingJobCreateClient{Client: baseClient, createErr: createErr, beforeFailure: func() {
			persisted := new(repositoriesv1alpha1.WorktreeExec)
			Expect(baseClient.Get(context.Background(), clientObjectKey(exec), persisted)).To(Succeed())
			Expect(persisted.Status.JobName).To(Equal(exec.Name))
			condition := meta.FindStatusCondition(persisted.Status.Conditions, repositoriesv1alpha1.WorktreeExecConditionSucceeded)
			Expect(condition).NotTo(BeNil())
			Expect(condition.Reason).To(Equal("JobScheduled"))
		}}
		reconciler := &WorktreeExecReconciler{Client: observingClient, APIReader: observingClient, Scheme: scheme, RunnerImage: testRunnerImage}

		_, err := reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: clientObjectKey(exec)})

		Expect(err).To(MatchError(ContainSubstring(createErr.Error())))
		Expect(worktreeHolders(baseClient, worktree)).To(HaveLen(1), "keep the holder while Job creation is ambiguous")
		reconciler.Client = baseClient
		_, err = reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: clientObjectKey(exec)})
		Expect(err).NotTo(HaveOccurred())
		Expect(worktreeHolders(baseClient, worktree)).To(BeEmpty())

		persisted := new(repositoriesv1alpha1.WorktreeExec)
		Expect(baseClient.Get(context.Background(), clientObjectKey(exec), persisted)).To(Succeed())
		condition := meta.FindStatusCondition(persisted.Status.Conditions, repositoriesv1alpha1.WorktreeExecConditionSucceeded)
		Expect(condition).NotTo(BeNil())
		Expect(condition.Reason).To(Equal("JobLost"))
	})

	It("maps a Worktree holder change to waiting WorktreeExec resources", func() {
		scheme := runtime.NewScheme()
		Expect(repositoriesv1alpha1.AddToScheme(scheme)).To(Succeed())

		worktree := readyWorktreeForExec()
		exec := worktreeExecWithRecordedJob()
		exec.Status = repositoriesv1alpha1.WorktreeExecStatus{}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(worktree, exec).Build()
		reconciler := &WorktreeExecReconciler{Client: kubeClient, APIReader: kubeClient}
		requests := reconciler.execsForWorktree(context.Background(), worktree)

		Expect(requests).To(ConsistOf(reconcile.Request{NamespacedName: clientObjectKey(exec)}))
	})

	It("keeps its holder until Pods from a lost Job are gone", func() {
		scheme := runtime.NewScheme()
		Expect(clientgoscheme.AddToScheme(scheme)).To(Succeed())
		Expect(repositoriesv1alpha1.AddToScheme(scheme)).To(Succeed())

		exec := worktreeExecWithRecordedJob()
		worktree := withHolders(readyWorktreeForExec(), repoobj.ExecHolder(exec))
		pod := &corev1.Pod{
			Name: "orphaned-command-pod", Namespace: exec.Namespace, Labels: map[string]string{"job-name": exec.Status.JobName}}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&repositoriesv1alpha1.WorktreeExec{}).WithObjects(exec, worktree, pod).Build()
		reconciler := &WorktreeExecReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, RunnerImage: testRunnerImage}
		request := reconcile.Request{NamespacedName: clientObjectKey(exec)}

		Expect(reconciler.execsForJobPod(context.Background(), pod)).To(ConsistOf(request))
		_, err := reconciler.Reconcile(context.Background(), request)

		Expect(err).NotTo(HaveOccurred())
		Expect(worktreeHolders(kubeClient, worktree)).To(HaveLen(1))

		persisted := new(repositoriesv1alpha1.WorktreeExec)
		Expect(kubeClient.Get(context.Background(), clientObjectKey(exec), persisted)).To(Succeed())
		condition := meta.FindStatusCondition(persisted.Status.Conditions, repositoriesv1alpha1.WorktreeExecConditionSucceeded)
		Expect(condition).NotTo(BeNil())
		Expect(condition.Status).To(Equal(metav1.ConditionUnknown))
		Expect(condition.Reason).To(Equal("StoppingAfterJobLost"))

		_, err = reconciler.Reconcile(context.Background(), request)

		Expect(err).NotTo(HaveOccurred())
		Expect(worktreeHolders(kubeClient, worktree)).To(BeEmpty())
		Expect(kubeClient.Get(context.Background(), clientObjectKey(exec), persisted)).To(Succeed())
		condition = meta.FindStatusCondition(persisted.Status.Conditions, repositoriesv1alpha1.WorktreeExecConditionSucceeded)
		Expect(condition).NotTo(BeNil())
		Expect(condition.Status).To(Equal(metav1.ConditionFalse))
		Expect(condition.Reason).To(Equal("JobLost"))
	})

	// ROOT CAUSE:
	//
	// WorktreeExec objects applied directly without rcctl lacked an
	// OwnerReference to their parent Worktree. Deleting the Worktree left the
	// exec and its Job/Pods behind, which could strand the child PVC in
	// Terminating under kubernetes.io/pvc-protection.
	//
	// WorktreeExecReconciler.prepareCreate now patches a non-controller
	// OwnerReference to the parent Worktree when absent and avoids redundant
	// patches on re-reconcile.
	It("attaches a non-controller OwnerReference to the parent Worktree idempotently", func() {
		ctx := context.Background()
		scheme := runtime.NewScheme()
		Expect(clientgoscheme.AddToScheme(scheme)).To(Succeed())
		Expect(repositoriesv1alpha1.AddToScheme(scheme)).To(Succeed())

		writer := workspaceWriter()
		worktree := withHolders(readyWorktreeForExec(), writer)
		exec := worktreeExecWithRecordedJob()
		exec.Status = repositoriesv1alpha1.WorktreeExecStatus{}

		execPatchCount := 0
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(&repositoriesv1alpha1.WorktreeExec{}).
			WithObjects(worktree, exec).
			WithInterceptorFuncs(interceptor.Funcs{
				Patch: func(ctx context.Context, kube ctrlclient.WithWatch, obj ctrlclient.Object, patch ctrlclient.Patch, opts ...ctrlclient.PatchOption) error {
					if _, ok := obj.(*repositoriesv1alpha1.WorktreeExec); ok {
						execPatchCount++
					}

					return kube.Patch(ctx, obj, patch, opts...)
				},
			}).
			Build()
		reconciler := &WorktreeExecReconciler{
			Client:      kubeClient,
			APIReader:   kubeClient,
			Scheme:      scheme,
			RunnerImage: testRunnerImage,
		}
		request := reconcile.Request{NamespacedName: clientObjectKey(exec)}

		// First reconcile runs prepareCreate while another writer holds the
		// Worktree: OwnerReference is attached before waiting.
		_, err := reconciler.Reconcile(ctx, request)
		Expect(err).NotTo(HaveOccurred())
		Expect(execPatchCount).To(Equal(1))

		persisted := new(repositoriesv1alpha1.WorktreeExec)
		Expect(kubeClient.Get(ctx, request.NamespacedName, persisted)).To(Succeed())
		Expect(persisted.OwnerReferences).To(HaveLen(1))

		owner := persisted.OwnerReferences[0]
		Expect(owner.APIVersion).To(Equal(repositoriesv1alpha1.GroupVersion.String()))
		Expect(owner.Kind).To(Equal("Worktree"))
		Expect(owner.Name).To(Equal(worktree.Name))
		Expect(owner.UID).To(Equal(worktree.UID))
		Expect(owner.Controller).To(BeNil())
		Expect(owner.BlockOwnerDeletion).To(BeNil())

		// Re-entering prepareCreate while still waiting does not re-patch or
		// duplicate the OwnerReference.
		_, err = reconciler.Reconcile(ctx, request)
		Expect(err).NotTo(HaveOccurred())
		Expect(execPatchCount).To(Equal(1))

		Expect(kubeClient.Get(ctx, request.NamespacedName, persisted)).To(Succeed())
		Expect(persisted.OwnerReferences).To(HaveLen(1))

		// Once the other writer releases the Worktree, Job creation succeeds
		// without duplicating the OwnerReference.
		Expect((worktrees.MountAccess{Client: kubeClient, Reader: kubeClient}).Release(ctx, clientObjectKey(worktree), worktree.UID, writer.Key())).To(Succeed())

		_, err = reconciler.Reconcile(ctx, request)
		Expect(err).NotTo(HaveOccurred())
		Expect(execPatchCount).To(Equal(1))

		job := new(batchv1.Job)
		Expect(kubeClient.Get(ctx, request.NamespacedName, job)).To(Succeed())
		Expect(metav1.IsControlledBy(job, persisted)).To(BeTrue())
	})
})

func readyWorktreeForExec() *repositoriesv1alpha1.Worktree {
	return &repositoriesv1alpha1.Worktree{
		Name: testWorktreeExecTree, Namespace: testNamespace, UID: testWorktreeUID, Generation: 1,
		Status: repositoriesv1alpha1.WorktreeStatus{ObservedGeneration: 1, VolumeClaimName: "feature-pvc", Conditions: []metav1.Condition{{
			Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue, ObservedGeneration: 1, Reason: testReadyReason,
		}}},
	}
}

func workspaceWriter() holdset.Holder {
	return holdset.Holder{Kind: worktrees.KindWorkspace, Name: testDeveloperName, UID: testWorkspaceUID, Mode: worktrees.Write}
}

func withHolders(worktree *repositoriesv1alpha1.Worktree, holders ...holdset.Holder) *repositoriesv1alpha1.Worktree {
	Expect(holdset.Encode(worktree, worktrees.HoldersAnnotation, holdset.State{Holders: holders})).To(Succeed())
	return worktree
}

func worktreeHolders(reader ctrlclient.Reader, worktree *repositoriesv1alpha1.Worktree) []holdset.Holder {
	current := new(repositoriesv1alpha1.Worktree)
	ExpectWithOffset(1, reader.Get(context.Background(), clientObjectKey(worktree), current)).To(Succeed())
	state, err := worktrees.Decode(current)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())

	return state.Holders
}

func worktreeExecWithRecordedJob() *repositoriesv1alpha1.WorktreeExec {
	return &repositoriesv1alpha1.WorktreeExec{
		Name: testWorktreeExecName, Namespace: testNamespace, UID: testExecUID, Generation: 1,
		Spec: repositoriesv1alpha1.WorktreeExecSpec{
			WorktreeRef: repositoriesv1alpha1.WorktreeReference{Name: testWorktreeExecTree}, Command: []string{"true"},
		},
		Status: repositoriesv1alpha1.WorktreeExecStatus{JobName: testWorktreeExecName, Conditions: []metav1.Condition{{
			Type: repositoriesv1alpha1.WorktreeExecConditionSucceeded, Status: metav1.ConditionUnknown, ObservedGeneration: 1, Reason: "JobCreated",
		}}},
	}
}

func runningWorktreeExecJob(scheme *runtime.Scheme, exec *repositoriesv1alpha1.WorktreeExec) *batchv1.Job {
	job := &batchv1.Job{Name: exec.Name, Namespace: exec.Namespace}
	Expect(controllerutil.SetControllerReference(exec, job, scheme)).To(Succeed())

	return job
}

func clientObjectKey(object metav1.Object) types.NamespacedName {
	return types.NamespacedName{Name: object.GetName(), Namespace: object.GetNamespace()}
}
