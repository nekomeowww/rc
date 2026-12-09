//go:build integration

package workspaces

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

var _ = Describe("Workspace and WorkspaceEnvironment resize API and reconciliation", func() {
	It("enforces monotonic storage size via CRD CEL validation", func() {
		namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "resize-cel-"}}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		workspace := &workspacesv1alpha1.Workspace{
			ObjectMeta: metav1.ObjectMeta{Name: "ws-cel", Namespace: namespace.Name},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("20Gi"),
				},
			},
		}
		Expect(k8sClient.Create(ctx, workspace)).To(Succeed())

		workspace.Spec.Storage.Size = resource.MustParse("40Gi")
		Expect(k8sClient.Update(ctx, workspace)).To(Succeed())

		workspace.Spec.Storage.Size = resource.MustParse("10Gi")
		Expect(apierrors.IsInvalid(k8sClient.Update(ctx, workspace))).To(BeTrue())

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			ObjectMeta: metav1.ObjectMeta{Name: "env-cel", Namespace: namespace.Name},
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("20Gi"),
				},
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("500m"),
						corev1.ResourceMemory: resource.MustParse("512Mi"),
					},
					Limits: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("1"),
						corev1.ResourceMemory: resource.MustParse("1Gi"),
					},
				},
				ResizePolicy: []corev1.ContainerResizePolicy{
					{
						ResourceName:  corev1.ResourceCPU,
						RestartPolicy: corev1.NotRequired,
					},
					{
						ResourceName:  corev1.ResourceMemory,
						RestartPolicy: corev1.NotRequired,
					},
				},
			},
		}
		Expect(k8sClient.Create(ctx, environment)).To(Succeed())

		environment.Spec.Storage.Size = resource.MustParse("40Gi")
		Expect(k8sClient.Update(ctx, environment)).To(Succeed())

		environment.Spec.Storage.Size = resource.MustParse("10Gi")
		Expect(apierrors.IsInvalid(k8sClient.Update(ctx, environment))).To(BeTrue())
	})

	It("resizes a running Workspace Pod via pods/resize and expands its Home PVC online", func() {
		namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "resize-live-"}}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		storageClass := &storagev1.StorageClass{
			ObjectMeta:           metav1.ObjectMeta{GenerateName: "expandable-sc-"},
			Provisioner:          "ebs.csi.aws.com",
			VolumeBindingMode:    ptr.To(storagev1.VolumeBindingImmediate),
			AllowVolumeExpansion: ptr.To(true),
		}
		Expect(k8sClient.Create(ctx, storageClass)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, storageClass)).To(Succeed()) })

		workspace := &workspacesv1alpha1.Workspace{
			ObjectMeta: metav1.ObjectMeta{Name: "ws-live", Namespace: namespace.Name},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS:           corev1.Linux,
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
				Image:        testResizeRunnerImageRef,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: storageClass.Name,
					Size:             resource.MustParse("20Gi"),
				},
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("500m"),
						corev1.ResourceMemory: resource.MustParse("512Mi"),
					},
					Limits: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("1"),
						corev1.ResourceMemory: resource.MustParse("1Gi"),
					},
				},
			},
		}
		Expect(k8sClient.Create(ctx, workspace)).To(Succeed())

		scheme := runtime.NewScheme()
		Expect(corev1.AddToScheme(scheme)).To(Succeed())
		Expect(rbacv1.AddToScheme(scheme)).To(Succeed())
		Expect(coordinationv1.AddToScheme(scheme)).To(Succeed())
		Expect(storagev1.AddToScheme(scheme)).To(Succeed())
		Expect(workspacesv1alpha1.AddToScheme(scheme)).To(Succeed())
		Expect(repositoriesv1alpha1.AddToScheme(scheme)).To(Succeed())
		liveClient, err := client.New(cfg, client.Options{Scheme: scheme})
		Expect(err).NotTo(HaveOccurred())

		reconciler := &WorkspaceReconciler{
			Client:      liveClient,
			APIReader:   liveClient,
			Scheme:      scheme,
			RunnerImage: testResizeRunnerImageRef,
			RCKubeImage: testRCKubeImage,
		}
		key := types.NamespacedName{Name: workspace.Name, Namespace: namespace.Name}

		// 1. Add finalizer and create home PVC.
		_, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
		_, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())

		Expect(k8sClient.Get(ctx, key, workspace)).To(Succeed())
		Expect(workspace.Status.HomeVolumeClaimName).NotTo(BeEmpty())

		homeKey := types.NamespacedName{Name: workspace.Status.HomeVolumeClaimName, Namespace: namespace.Name}
		home := new(corev1.PersistentVolumeClaim)
		Expect(k8sClient.Get(ctx, homeKey, home)).To(Succeed())
		home.Status.Phase = corev1.ClaimBound
		home.Status.Capacity = corev1.ResourceList{
			corev1.ResourceStorage: resource.MustParse("20Gi"),
		}
		Expect(k8sClient.Status().Update(ctx, home)).To(Succeed())

		// 2. Create runtime Pod and verify default ResizePolicy.
		_, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())

		pod := new(corev1.Pod)
		Expect(k8sClient.Get(ctx, key, pod)).To(Succeed())
		originalUID := pod.UID
		Expect(pod.Spec.Containers).To(HaveLen(1))
		Expect(pod.Spec.Containers[0].ResizePolicy).To(Equal([]corev1.ContainerResizePolicy{
			{
				ResourceName:  corev1.ResourceCPU,
				RestartPolicy: corev1.NotRequired,
			},
			{
				ResourceName:  corev1.ResourceMemory,
				RestartPolicy: corev1.NotRequired,
			},
		}))

		pod.Status.Phase = corev1.PodRunning
		pod.Status.Conditions = []corev1.PodCondition{
			{
				Type:   corev1.PodReady,
				Status: corev1.ConditionTrue,
			},
		}
		pod.Status.ContainerStatuses = []corev1.ContainerStatus{
			{
				Name:  runtimeContainerName,
				Ready: true,
				Resources: &corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("500m"),
						corev1.ResourceMemory: resource.MustParse("512Mi"),
					},
					Limits: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("1"),
						corev1.ResourceMemory: resource.MustParse("1Gi"),
					},
				},
			},
		}
		Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())

		_, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())

		// 3. Scale CPU/memory up and expand Home PVC online.
		Expect(k8sClient.Get(ctx, key, workspace)).To(Succeed())
		workspace.Spec.Resources = corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("1"),
				corev1.ResourceMemory: resource.MustParse("1Gi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("2"),
				corev1.ResourceMemory: resource.MustParse("2Gi"),
			},
		}
		workspace.Spec.Storage.Size = resource.MustParse("50Gi")
		Expect(k8sClient.Update(ctx, workspace)).To(Succeed())

		_, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())

		// Verify Pod was resized in place without deletion/recreation.
		Expect(k8sClient.Get(ctx, key, pod)).To(Succeed())
		Expect(pod.UID).To(Equal(originalUID))
		Expect(pod.Spec.Containers[0].Resources.Requests[corev1.ResourceCPU]).To(Equal(resource.MustParse("1")))
		Expect(pod.Spec.Containers[0].Resources.Limits[corev1.ResourceCPU]).To(Equal(resource.MustParse("2")))
		Expect(pod.Spec.Containers[0].Resources.Limits[corev1.ResourceMemory]).To(Equal(resource.MustParse("2Gi")))

		// Verify Home PVC was expanded online and Workspace status reflects progress.
		Expect(k8sClient.Get(ctx, homeKey, home)).To(Succeed())
		Expect(home.Spec.Resources.Requests[corev1.ResourceStorage]).To(Equal(resource.MustParse("50Gi")))

		Expect(k8sClient.Get(ctx, key, workspace)).To(Succeed())
		Expect(workspace.Status.HomeStorageCapacity).NotTo(BeNil())
		Expect(*workspace.Status.HomeStorageCapacity).To(Equal(resource.MustParse("20Gi")))
		storageResizing := meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionStorageResizing)
		Expect(storageResizing).NotTo(BeNil())
		Expect(storageResizing.Status).To(Equal(metav1.ConditionTrue))

		// 4. Complete PVC expansion and verify StorageResizing clears.
		home.Status.Capacity[corev1.ResourceStorage] = resource.MustParse("50Gi")
		Expect(k8sClient.Status().Update(ctx, home)).To(Succeed())

		_, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())

		Expect(k8sClient.Get(ctx, key, workspace)).To(Succeed())
		Expect(workspace.Status.HomeStorageCapacity).NotTo(BeNil())
		Expect(*workspace.Status.HomeStorageCapacity).To(Equal(resource.MustParse("50Gi")))
		Expect(meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionStorageResizing)).To(BeNil())
	})
})
