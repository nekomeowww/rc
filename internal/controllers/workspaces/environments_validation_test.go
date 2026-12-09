//go:build integration

package workspaces

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

const testShellHookName = "aliases"

var _ = Describe("Environments API", func() {
	It("defaults an Environment's scope to Home and keeps it immutable", func() {
		namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "environment-scope-"}}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			ObjectMeta: metav1.ObjectMeta{Name: "py", Namespace: namespace.Name},
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image:   testLinuxImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
				ShellHooks: []workspacesv1alpha1.EnvironmentShellHook{{
					Name:   testShellHookName,
					Script: "alias ll='ls -l'",
				}},
			},
		}
		Expect(k8sClient.Create(ctx, environment)).To(Succeed())
		Expect(environment.Spec.Scope).To(Equal(workspacesv1alpha1.EnvironmentScopeHome))

		environment.Spec.Scope = workspacesv1alpha1.EnvironmentScopePrefix
		Expect(apierrors.IsInvalid(k8sClient.Update(ctx, environment))).To(BeTrue(), "scope is immutable")
	})

	It("requires every activation shell hook to set exactly one of path and name", func() {
		namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "environment-activation-"}}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			ObjectMeta: metav1.ObjectMeta{Name: "py", Namespace: namespace.Name},
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image:   testLinuxImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
			},
		}
		Expect(k8sClient.Create(ctx, environment)).To(Succeed())

		environment.Status.Activation = &workspacesv1alpha1.EnvironmentActivation{ShellHooks: []workspacesv1alpha1.EnvironmentActivationShellHook{{
			Path: "/home/user/.rc/hooks/pixi.sh",
			Name: testShellHookName,
		}}}
		Expect(apierrors.IsInvalid(k8sClient.Status().Update(ctx, environment))).To(BeTrue(), "path and name together are rejected")

		environment.Status.Activation.ShellHooks[0].Name = ""
		Expect(k8sClient.Status().Update(ctx, environment)).To(Succeed())

		environment.Status.Revisions = []workspacesv1alpha1.EnvironmentRevision{{
			Revision: 1,
			Activation: &workspacesv1alpha1.EnvironmentActivation{ShellHooks: []workspacesv1alpha1.EnvironmentActivationShellHook{{
				Path: "/home/user/.rc/hooks/pixi.sh",
				Name: testShellHookName,
			}}},
		}}
		Expect(apierrors.IsInvalid(k8sClient.Status().Update(ctx, environment))).To(BeTrue(), "a revision's activation follows the same rule")

		environment.Status.Revisions[0].Activation.ShellHooks[0].Path = ""
		Expect(k8sClient.Status().Update(ctx, environment)).To(Succeed())
	})

	It("accepts unique environment names with at most one default per Workspace", func() {
		namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "workspace-environments-"}}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		workspace := &workspacesv1alpha1.Workspace{
			ObjectMeta: metav1.ObjectMeta{Name: "dev", Namespace: namespace.Name},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Environments: []workspacesv1alpha1.WorkspaceEnvironmentReference{
					{Name: testHomeEnvironment},
					{Name: "py", Default: true},
					{Name: "node", Default: true},
				},
			},
		}
		Expect(apierrors.IsInvalid(k8sClient.Create(ctx, workspace))).To(BeTrue(), "two defaults are rejected")

		workspace.Spec.Environments[2].Name = "py"
		workspace.Spec.Environments[2].Default = false
		Expect(apierrors.IsInvalid(k8sClient.Create(ctx, workspace))).To(BeTrue(), "duplicate names are rejected")

		workspace.Spec.Environments[2].Name = "node"
		Expect(k8sClient.Create(ctx, workspace)).To(Succeed())
	})
})
