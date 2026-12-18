//go:build integration

package workspaces

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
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
		reconciler := &WorkspaceReconciler{Client: k8sClient, APIReader: k8sClient, Scheme: k8sClient.Scheme(), RunnerImage: testRunnerImage}
		reconcileWorkspace := func() {
			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			Expect(err).NotTo(HaveOccurred())
			Expect(k8sClient.Get(ctx, key, workspace)).To(Succeed())
		}
		runtimeImage := func() string {
			pod := new(corev1.Pod)
			Expect(k8sClient.Get(ctx, key, pod)).To(Succeed())

			for _, container := range pod.Spec.Containers {
				if container.Name == runtimeContainerName {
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
