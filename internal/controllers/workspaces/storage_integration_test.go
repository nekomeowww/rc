//go:build integration

package workspaces_test

import (
	"context"
	"errors"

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
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	repositorycontrollers "github.com/nekomeowww/rc/internal/controllers/repositories"
	environmentcontroller "github.com/nekomeowww/rc/internal/controllers/workspaces/environment"
	execcontroller "github.com/nekomeowww/rc/internal/controllers/workspaces/exec"
	workspacecontroller "github.com/nekomeowww/rc/internal/controllers/workspaces/workspace"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	isolationRepository      = "Repository"
	isolationWorktree        = "Worktree"
	isolationWorkspace       = "Workspace"
	isolationEnvironment     = "Environment"
	isolationStorageClass    = "test"
	isolationSourceClaim     = "source-volume"
	testResizeRunnerImageRef = "resize-runner:latest"
)

// The real API assigns different UIDs across kinds. Fake-client-only tests
// previously missed the shared PVC namespace and the persistent conflict.
// envtest has no CSI provisioner: assert independent ownership and recorded
// identities, without requiring storage provisioning or Pod readiness.
var _ = Describe("PVC isolation", func() {
	var namespace *corev1.Namespace

	BeforeEach(func() {
		Expect(repositoriesv1alpha1.AddToScheme(k8sClient.Scheme())).To(Succeed())

		namespace = &corev1.Namespace{GenerateName: "pvc-isolation-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
	})

	It("allocates four independently owned PVCs for four same-name CR kinds", func() {
		source, _ := isolationResource(ctx, isolationRepository, "clone-source", namespace.Name)
		repository := source.(*repositoriesv1alpha1.Repository)
		repository.Status = repositoriesv1alpha1.RepositoryStatus{ObservedGeneration: repository.Generation, VolumeClaimName: isolationSourceClaim, Conditions: []metav1.Condition{{
			Type: repositoriesv1alpha1.RepositoryConditionStorageReady, Status: metav1.ConditionTrue, Reason: "RepositoryReady", LastTransitionTime: metav1.Now(), ObservedGeneration: repository.Generation,
		}}}
		Expect(k8sClient.Status().Update(ctx, repository)).To(Succeed())

		filesystem := corev1.PersistentVolumeFilesystem
		storageClass := isolationStorageClass
		sourceClaim := &corev1.PersistentVolumeClaim{
			Name: isolationSourceClaim, Namespace: namespace.Name,
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: &storageClass,
				AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				VolumeMode:       &filesystem,
				Resources:        corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")}},
			},
		}
		Expect(controllerutil.SetControllerReference(repository, sourceClaim, k8sClient.Scheme())).To(Succeed())
		Expect(k8sClient.Create(ctx, sourceClaim)).To(Succeed())
		sourceClaim.Status = corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound, Capacity: sourceClaim.Spec.Resources.Requests.DeepCopy()}
		Expect(k8sClient.Status().Update(ctx, sourceClaim)).To(Succeed())

		claimNames := make([]string, 0, 4)

		for _, kind := range []string{isolationRepository, isolationWorktree, isolationWorkspace, isolationEnvironment} {
			owner, reconcileOwner := isolationResource(ctx, kind, "shared", namespace.Name)
			// Repeat reconciliation to catch persistent ownership conflicts.
			for range 2 {
				Expect(reconcileOwner()).To(Succeed())
			}

			claimName, reason := isolationStatus(ctx, owner)
			Expect(reason).To(BeElementOf("Provisioning", "Initializing"))
			Expect(claimName).NotTo(BeEmpty())
			Expect(claimNames).NotTo(ContainElement(claimName))
			claimNames = append(claimNames, claimName)
			claim := new(corev1.PersistentVolumeClaim)
			Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace.Name, Name: claimName}, claim)).To(Succeed())
			Expect(metav1.IsControlledBy(claim, owner)).To(BeTrue())
		}

		claims := new(corev1.PersistentVolumeClaimList)
		Expect(k8sClient.List(ctx, claims, client.InNamespace(namespace.Name))).To(Succeed())
		Expect(claims.Items).To(HaveLen(5), "include the separate clone source plus four same-name resource claims")
	})

	It("recovers a legacy Workspace home without adopting it as an Environment draft", func() {
		object, reconcileEnvironment := isolationResource(ctx, isolationEnvironment, "shared", namespace.Name)
		environment := object.(*workspacesv1alpha1.WorkspaceEnvironment)

		Expect(reconcileEnvironment()).To(Succeed())

		currentName, _ := isolationStatus(ctx, environment)
		current := new(corev1.PersistentVolumeClaim)
		Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace.Name, Name: currentName}, current)).To(Succeed())
		current.Status.Phase = corev1.ClaimBound
		Expect(k8sClient.Status().Update(ctx, current)).To(Succeed())
		Expect(reconcileEnvironment()).To(Succeed())

		object, reconcileWorkspace := isolationResource(ctx, isolationWorkspace, "shared-draft-2", namespace.Name)
		workspace := object.(*workspacesv1alpha1.Workspace)
		workspace.Spec.Environments = []workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: environment.Name}}
		workspace.Spec.Image, workspace.Spec.Storage = "", nil
		Expect(k8sClient.Update(ctx, workspace)).To(Succeed())
		// ROOT CAUSE:
		// A legacy Workspace home can have exactly the draft's derived name AND
		// clone spec. Spec-only checks allowed a foreign owner's PVC to be used.
		// Typed allocation and ownership checks must keep these volumes separate.
		legacy := environmentVolumeClaim(environment, workspace.Name, currentName)
		Expect(controllerutil.SetControllerReference(workspace, legacy, k8sClient.Scheme())).To(Succeed())
		Expect(k8sClient.Create(ctx, legacy)).To(Succeed())
		legacy.Status.Phase = corev1.ClaimBound
		Expect(k8sClient.Status().Update(ctx, legacy)).To(Succeed())
		originalUID := legacy.UID

		// Empty status models a crash between legacy PVC creation and recording it.
		Expect(workspace.Status.HomeVolumeClaimName).To(BeEmpty())

		for range 2 {
			Expect(reconcileWorkspace()).To(Succeed())
		}

		homeName, reason := isolationStatus(ctx, workspace)
		Expect(reason).To(Equal(workspaceobj.ReasonStarting))
		Expect(homeName).To(Equal(legacy.Name))

		pods := new(corev1.PodList)
		Expect(k8sClient.List(ctx, pods, client.InNamespace(namespace.Name))).To(Succeed())
		Expect(pods.Items).To(HaveLen(1))
		Expect(pods.Items[0].Spec.Volumes).To(ContainElement(HaveField(workspaceobj.PersistentVolumeClaimKind, HaveField("ClaimName", Equal(legacy.Name)))))

		process := &workspacesv1alpha1.WorkspaceExec{
			Name:      "edit-shared",
			Namespace: namespace.Name,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
					Name: environment.Name,
				},
				Command: []string{"/bin/true"},
			},
		}
		Expect(k8sClient.Create(ctx, process)).To(Succeed())

		execSession := reconcilex.NewSession(
			ctx,
			reconcilex.NewKube(k8sClient, reconcilex.WithLiveReader(k8sClient), reconcilex.WithScheme(k8sClient.Scheme())),
		)

		var condErr *reconcilex.ConditionError

		_, err := execcontroller.ResolveTarget(execSession, process)
		Expect(errors.As(err, &condErr)).To(BeTrue())
		Expect(condErr.Reason).To(Equal(execcontroller.ReasonTargetNotReady))

		Eventually(func(g Gomega) {
			g.Expect(reconcileEnvironment()).To(Succeed())
			g.Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(environment), environment)).To(Succeed())
			g.Expect(environment.Status.DraftVolumeClaimName).To(Equal("environment-shared-draft-2"))
		}).Should(Succeed())

		condErr = nil
		_, err = execcontroller.ResolveTarget(execSession, process)
		Expect(errors.As(err, &condErr)).To(BeTrue())
		Expect(condErr.Reason).To(Equal(execcontroller.ReasonTargetNotReady))

		draft := new(corev1.PersistentVolumeClaim)
		Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace.Name, Name: environment.Status.DraftVolumeClaimName}, draft)).To(Succeed())
		Expect(metav1.IsControlledBy(draft, environment)).To(BeTrue())
		Expect(draft.Spec).To(Equal(legacy.Spec), "matching clone specs must not permit foreign PVC adoption")
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(legacy), legacy)).To(Succeed())
		Expect(legacy.UID).To(Equal(originalUID))
		Expect(metav1.IsControlledBy(legacy, workspace)).To(BeTrue())

		claims := new(corev1.PersistentVolumeClaimList)
		Expect(k8sClient.List(ctx, claims, client.InNamespace(namespace.Name))).To(Succeed())
		Expect(claims.Items).To(HaveLen(3), "retain current, new draft and the original legacy home")
	})
})

func isolationResource(ctx context.Context, kind, name, namespace string) (client.Object, func() error) {
	metadata := metav1.ObjectMeta{Name: name, Namespace: namespace}
	request := reconcile.Request{Name: name, Namespace: namespace}
	storage := workspacesv1alpha1.PersistentStorageSpec{StorageClassName: isolationStorageClass, Size: resource.MustParse("1Gi")}

	var (
		object     client.Object
		controller reconcile.Reconciler
	)

	switch kind {
	case isolationRepository:
		object = &repositoriesv1alpha1.Repository{ObjectMeta: metadata, Spec: repositoriesv1alpha1.RepositorySpec{
			Remote:  repositoriesv1alpha1.RepositoryRemoteSpec{URL: "https://example.test/repository.git"},
			Storage: repositoriesv1alpha1.RepositoryStorageSpec{StorageClassName: isolationStorageClass, Size: resource.MustParse("1Gi")},
		}}
		controller = &repositorycontrollers.RepositoryReconciler{Client: k8sClient, APIReader: k8sClient, Scheme: k8sClient.Scheme(), RunnerImage: testRunnerImage}
	case isolationWorktree:
		object = &repositoriesv1alpha1.Worktree{ObjectMeta: metadata, Spec: repositoriesv1alpha1.WorktreeSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: "clone-source"}, Branch: isolationStorageClass}}
		controller = &repositorycontrollers.WorktreeReconciler{Client: k8sClient, APIReader: k8sClient, Scheme: k8sClient.Scheme(), RunnerImage: testRunnerImage}
	case isolationWorkspace:
		object = &workspacesv1alpha1.Workspace{ObjectMeta: metadata, Spec: workspacesv1alpha1.WorkspaceSpec{Image: testRunnerImage, Storage: &storage}}
		controller = &workspacecontroller.WorkspaceReconciler{Client: k8sClient, APIReader: k8sClient, Scheme: k8sClient.Scheme(), Config: mustTestManagerConfigStore()}
	default:
		object = &workspacesv1alpha1.WorkspaceEnvironment{ObjectMeta: metadata, Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{Image: testRunnerImage, Storage: storage}}
		informers, err := cache.New(cfg, cache.Options{Scheme: k8sClient.Scheme()})
		Expect(err).NotTo(HaveOccurred())
		Expect(environmentcontroller.WorkspaceReferenceIndex.RegisterIndexer(ctx, informers)).To(Succeed())
		Expect(informers.IndexField(ctx, &workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames)).To(Succeed())

		cacheContext, stop := context.WithCancel(ctx)
		DeferCleanup(stop)

		go func() { _ = informers.Start(cacheContext) }()

		Expect(informers.WaitForCacheSync(cacheContext)).To(BeTrue())

		reader, err := client.New(cfg, client.Options{
			Scheme: k8sClient.Scheme(),
			Cache: &client.CacheOptions{
				Reader: informers,
				DisableFor: []client.Object{
					&workspacesv1alpha1.WorkspaceEnvironment{},
					&corev1.ConfigMap{},
					&corev1.PersistentVolumeClaim{},
					&corev1.Pod{},
				},
			},
		})
		Expect(err).NotTo(HaveOccurred())

		controller = &environmentcontroller.WorkspaceEnvironmentReconciler{
			Client:    reader,
			APIReader: k8sClient,
			Scheme:    k8sClient.Scheme(),
			Config:    mustTestManagerConfigStore(),
		}
	}

	Expect(k8sClient.Create(ctx, object)).To(Succeed())

	return object, func() error { _, err := controller.Reconcile(ctx, request); return err }
}

func isolationStatus(ctx context.Context, object client.Object) (string, string) {
	Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(object), object)).To(Succeed())

	var (
		claimName, conditionType string
		conditions               []metav1.Condition
	)

	switch current := object.(type) {
	case *repositoriesv1alpha1.Repository:
		claimName, conditionType, conditions = current.Status.VolumeClaimName, repositoriesv1alpha1.RepositoryConditionStorageReady, current.Status.Conditions
	case *repositoriesv1alpha1.Worktree:
		claimName, conditionType, conditions = current.Status.VolumeClaimName, repositoriesv1alpha1.WorktreeConditionReady, current.Status.Conditions
	case *workspacesv1alpha1.Workspace:
		claimName, conditionType, conditions = current.Status.HomeVolumeClaimName, workspacesv1alpha1.WorkspaceConditionReady, current.Status.Conditions
	case *workspacesv1alpha1.WorkspaceEnvironment:
		claimName, conditionType, conditions = current.Status.CurrentVolumeClaimName, workspacesv1alpha1.WorkspaceEnvironmentConditionReady, current.Status.Conditions
	}

	condition := meta.FindStatusCondition(conditions, conditionType)
	Expect(condition).NotTo(BeNil())

	return claimName, condition.Reason
}

var _ = Describe("Workspace and WorkspaceEnvironment resize API and reconciliation", func() {
	It("enforces monotonic storage size via CRD CEL validation", func() {
		namespace := &corev1.Namespace{GenerateName: "resize-cel-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		workspace := &workspacesv1alpha1.Workspace{
			Name: "ws-cel", Namespace: namespace.Name,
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
			Name: "env-cel", Namespace: namespace.Name,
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
		namespace := &corev1.Namespace{GenerateName: "resize-live-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		storageClass := &storagev1.StorageClass{
			GenerateName:         "expandable-sc-",
			Provisioner:          "ebs.csi.aws.com",
			VolumeBindingMode:    ptr.To(storagev1.VolumeBindingImmediate),
			AllowVolumeExpansion: ptr.To(true),
		}
		Expect(k8sClient.Create(ctx, storageClass)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, storageClass)).To(Succeed()) })

		workspace := &workspacesv1alpha1.Workspace{
			Name: "ws-live", Namespace: namespace.Name,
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

		reconciler := &workspacecontroller.WorkspaceReconciler{
			Client:    liveClient,
			APIReader: liveClient,
			Scheme:    scheme,
			Config: mustTestManagerConfigStore(func(cfg *managerconfig.ManagerConfig) {
				cfg.Runtime.RunnerImage = testResizeRunnerImageRef
				cfg.Runtime.RCKubeImage = testRCKubeImage
			}),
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
				Name:  workspaceobj.RuntimeContainerName,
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
