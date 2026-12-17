//go:build integration

package workspaces

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

// testNoOpScript is a lifecycle script that does nothing and succeeds.
const testNoOpScript = "true"

var _ = Describe("Injected rc-kube", func() {
	It("builds Linux runtime and editor Pods that the API server accepts", func() {
		namespace := &corev1.Namespace{GenerateName: "rc-kube-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		workspace := &workspacesv1alpha1.Workspace{
			Name: "injected", Namespace: namespace.Name, UID: "injected-uid",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Storage: &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
				Lifecycle: &workspacesv1alpha1.WorkspaceLifecycle{
					Initialize: []workspacesv1alpha1.WorkspaceLifecycleAction{
						{
							Script: testNoOpScript,
						},
					},
					BeforeStop: []workspacesv1alpha1.WorkspaceLifecycleAction{
						{
							Script: testNoOpScript,
						},
					},
				},
			},
		}
		reconciler := &WorkspaceReconciler{Client: k8sClient, APIReader: k8sClient, RunnerImage: testRunnerImage, RCKubeImage: testRCKubeImage}
		resolved, err := reconciler.resolveWorkspaceBase(ctx, workspace, reconciler.resolveManagerConfig(ctx, workspace))
		Expect(err).NotTo(HaveOccurred())
		resolved, err = reconciler.resolveWorkspaceDependencies(ctx, workspace, resolved)
		Expect(err).NotTo(HaveOccurred())

		resolved.homeClaimName = workspace.Name

		pod, err := workspaceRuntimePod(workspace, resolved)
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Create(ctx, pod)).To(Succeed(), "the API server accepts the ImageVolume and its mounts")

		stored := new(corev1.Pod)
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(pod), stored)).To(Succeed())

		for _, ic := range stored.Spec.InitContainers {
			Expect(ic.Name).NotTo(Equal("rc-kube-install"))
		}

		var rcKubeImageRef string

		for _, v := range stored.Spec.Volumes {
			if v.Name == "rc-kube-bin" && v.Image != nil {
				rcKubeImageRef = v.Image.Reference
			}
		}

		Expect(rcKubeImageRef).To(Equal(testRCKubeImage))

		platform, err := rcplatform.FromPod(stored)
		Expect(err).NotTo(HaveOccurred())
		Expect(platform.ProcessTarget(namespace.Name, stored.Name, runtimeContainerName).Executable).To(Equal(rcplatform.RCKubeExecutable))

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name: "injected", Namespace: namespace.Name, UID: "environment-uid",
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{Image: testRunnerImage},
		}
		editor, err := environmentEditorPod(environment, "injected-draft-1", testRCKubeImage)
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Create(ctx, editor)).To(Succeed(), "the API server accepts the editor Pod")
	})
})
