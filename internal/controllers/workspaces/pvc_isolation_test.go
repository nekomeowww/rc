//go:build integration

package workspaces

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	repositorycontrollers "github.com/nekomeowww/rc/internal/controllers/repositories"
)

const (
	isolationRepository   = "Repository"
	isolationWorktree     = "Worktree"
	isolationWorkspace    = "Workspace"
	isolationEnvironment  = "Environment"
	isolationStorageClass = "test"
	isolationSourceClaim  = "source-volume"
)

// The real API assigns different UIDs across kinds. Fake-client-only tests
// previously missed the shared PVC namespace and the persistent conflict.
// envtest has no CSI provisioner: assert independent ownership and recorded
// identities, without requiring storage provisioning or Pod readiness.
var _ = Describe("PVC isolation", func() {
	var namespace *corev1.Namespace

	BeforeEach(func() {
		Expect(repositoriesv1alpha1.AddToScheme(k8sClient.Scheme())).To(Succeed())

		namespace = &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "pvc-isolation-"}}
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
			ObjectMeta: metav1.ObjectMeta{Name: isolationSourceClaim, Namespace: namespace.Name},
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
		Expect(reason).To(Equal(reasonStarting))
		Expect(homeName).To(Equal(legacy.Name))

		pods := new(corev1.PodList)
		Expect(k8sClient.List(ctx, pods, client.InNamespace(namespace.Name))).To(Succeed())
		Expect(pods.Items).To(HaveLen(1))
		Expect(pods.Items[0].Spec.Volumes).To(ContainElement(HaveField(persistentVolumeClaimKind, HaveField("ClaimName", Equal(legacy.Name)))))

		process := &workspacesv1alpha1.WorkspaceExec{ObjectMeta: metav1.ObjectMeta{Namespace: namespace.Name}, Spec: workspacesv1alpha1.WorkspaceExecSpec{TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Name: environment.Name}}}

		execController := &WorkspaceExecReconciler{Client: k8sClient, APIReader: k8sClient, Scheme: k8sClient.Scheme()}
		for range 2 {
			_, reason, _, err := execController.resolveEnvironmentProcessTarget(ctx, process)
			Expect(err).NotTo(HaveOccurred())
			Expect(reason).To(Equal(reasonTargetNotReady))
		}

		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(environment), environment)).To(Succeed())
		Expect(environment.Status.DraftVolumeClaimName).To(Equal("environment-shared-draft-2"))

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
	request := reconcile.Request{NamespacedName: client.ObjectKey{Name: name, Namespace: namespace}}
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
		controller = &WorkspaceReconciler{Client: k8sClient, APIReader: k8sClient, Scheme: k8sClient.Scheme(), RunnerImage: testRunnerImage}
	default:
		object = &workspacesv1alpha1.WorkspaceEnvironment{ObjectMeta: metadata, Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{Image: testRunnerImage, Storage: storage}}
		controller = &WorkspaceEnvironmentReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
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
