//go:build integration

package workspaces

import (
	"context"
	"time"

	"github.com/nekomeowww/rc/internal/executorlease"
	workspaceadmission "github.com/nekomeowww/rc/internal/workspaceadmission"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

var _ = Describe("Workspace lifecycle API", func() {
	It("keeps both clocks disabled by default and validates explicit durations", func() {
		namespace := &corev1.Namespace{GenerateName: "lifecycle-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		workspace := &workspacesv1alpha1.Workspace{Name: "default-retained", Namespace: namespace.Name}
		Expect(k8sClient.Create(ctx, workspace)).To(Succeed())
		Expect(workspace.Spec.RetentionPolicy).To(Equal(workspacesv1alpha1.WorkspaceRetentionPolicyRetain))
		Expect(workspace.Spec.IdleTimeout).To(BeNil())
		Expect(workspace.Spec.DeleteAfterSuspended).To(BeNil())
		workspace.Spec.IdleTimeout = &metav1.Duration{Duration: time.Hour}
		workspace.Spec.DeleteAfterSuspended = &metav1.Duration{}
		Expect(k8sClient.Update(ctx, workspace)).To(Succeed())
		Expect(workspace.Spec.DeleteAfterSuspended.Duration).To(BeZero())
		workspace.Spec.IdleTimeout.Duration = -time.Hour
		Expect(k8sClient.Update(ctx, workspace)).NotTo(Succeed())
		workspace.Spec.IdleTimeout.Duration = time.Hour
		workspace.Spec.DeleteAfterSuspended.Duration = -time.Hour
		Expect(k8sClient.Update(ctx, workspace)).NotTo(Succeed())
		workspace.Spec.DeleteAfterSuspended.Duration = 24 * time.Hour
		Expect(k8sClient.Update(ctx, workspace)).To(Succeed())
	})
	It("validates services", func() {
		namespace := &corev1.Namespace{GenerateName: "services-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		workspace := &workspacesv1alpha1.Workspace{
			Name: "device", Namespace: namespace.Name,
			Spec: workspacesv1alpha1.WorkspaceSpec{Services: []workspacesv1alpha1.WorkspaceService{
				{
					Name:    testServiceName,
					Command: []string{testServiceCommand, testServiceArgument},
					Env: []corev1.EnvVar{
						{
							Name: testServiceVariable,
							ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
								Name: testServiceSecret,
								Key:  "token",
							}},
						},
					},
				},
			}},
		}
		Expect(k8sClient.Create(ctx, workspace)).To(Succeed())

		duplicate := workspace.DeepCopy()
		duplicate.Spec.Services = append(duplicate.Spec.Services, *duplicate.Spec.Services[0].DeepCopy())
		Expect(k8sClient.Update(ctx, duplicate)).NotTo(Succeed(), "service names are unique")

		invalidName := workspace.DeepCopy()
		invalidName.Spec.Services[0].Name = "Agent_1"
		Expect(k8sClient.Update(ctx, invalidName)).NotTo(Succeed(), "a service name is a DNS label")

		noCommand := workspace.DeepCopy()
		noCommand.Spec.Services[0].Command = nil
		Expect(k8sClient.Update(ctx, noCommand)).NotTo(Succeed())

		fieldReference := workspace.DeepCopy()
		fieldReference.Spec.Services[0].Env[0].ValueFrom = &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "spec.nodeName"}}
		Expect(k8sClient.Update(ctx, fieldReference)).NotTo(Succeed(), "a WorkspaceExec cannot read field references either")

		darwin := &workspacesv1alpha1.Workspace{
			Name: "darwin", Namespace: namespace.Name,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS:       rcplatform.Darwin,
				Services: workspace.Spec.Services,
			},
		}
		Expect(k8sClient.Create(ctx, darwin)).NotTo(Succeed(), "Darwin runtimes do not support services")
	})
	It("serializes unchanged status admission with closure and rejects a reopened DELETE snapshot", func() {
		namespace := &corev1.Namespace{GenerateName: "admission-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		workspace := &workspacesv1alpha1.Workspace{Name: "admission", Namespace: namespace.Name}
		Expect(k8sClient.Create(ctx, workspace)).To(Succeed())
		process := &workspacesv1alpha1.WorkspaceExec{Name: "command", Namespace: namespace.Name, Finalizers: []string{executionFinalizer}, Spec: workspacesv1alpha1.WorkspaceExecSpec{TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: workspace.Name}, Command: []string{testTrueValue}}}
		Expect(k8sClient.Create(ctx, process)).To(Succeed())
		gate := workspaceadmission.Gate{Client: k8sClient, Reader: k8sClient}
		Expect(gate.Admit(ctx, workspace, process)).To(Succeed())
		// A successful no-op admission need not change resourceVersion. Closing
		// must still find the committed execution in its authoritative scan.
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(workspace), workspace)).To(Succeed())
		Expect(gate.Close(ctx, workspace)).To(Succeed())
		active, _, _, stateErr := workspaceProcessState(ctx, k8sClient, workspace)
		Expect(stateErr).NotTo(HaveOccurred())
		Expect(active).To(BeTrue())
		Expect(gate.Reopen(ctx, workspace)).To(Succeed())

		watchedClient, clientErr := client.NewWithWatch(cfg, client.Options{Scheme: k8sClient.Scheme()})
		Expect(clientErr).NotTo(HaveOccurred())

		intercepted := interceptor.NewClient(watchedClient, interceptor.Funcs{
			SubResourceUpdate: func(ctx context.Context, kubeClient client.Client, subResource string, object client.Object, opts ...client.SubResourceUpdateOption) error {
				current := new(workspacesv1alpha1.Workspace)
				Expect(kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), current)).To(Succeed())
				Expect(gate.Close(ctx, current)).To(Succeed())

				return kubeClient.SubResource(subResource).Update(ctx, object, opts...)
			},
		})
		// A no-op status write must still enforce the supplied resourceVersion.
		err := (workspaceadmission.Gate{Client: intercepted, Reader: intercepted}).Admit(ctx, workspace, process)
		Expect(apierrors.IsConflict(err)).To(BeTrue())
		Expect(gate.Reopen(ctx, workspace)).To(Succeed())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(workspace), workspace)).To(Succeed())
		closedSnapshot := workspace.DeepCopy()
		Expect(gate.Close(ctx, closedSnapshot)).To(Succeed())
		Expect(gate.Reopen(ctx, workspace)).To(Succeed())
		err = k8sClient.Delete(ctx, closedSnapshot, client.Preconditions{UID: &closedSnapshot.UID, ResourceVersion: &closedSnapshot.ResourceVersion})
		Expect(apierrors.IsConflict(err)).To(BeTrue())
	})
	// ROOT CAUSE:
	// An executor reservation must serialize with idle suspension, and wake
	// permission must commit with the spec generation, without an intermediate
	// state that an Actor could mistake for an owner suspension.
	It("coordinates executor leases and owner suspension through API versions", func() {
		namespace := &corev1.Namespace{GenerateName: "executor-lease-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		workspace := &workspacesv1alpha1.Workspace{
			Name:      "executor",
			Namespace: namespace.Name,
			Spec:      workspacesv1alpha1.WorkspaceSpec{Needy: &workspacesv1alpha1.WorkspaceNeedy{Executor: &workspacesv1alpha1.WorkspaceNeedyExecutor{}}},
		}
		actor := &workspacesv1alpha1.Actor{
			Name:      testLeaseActorName,
			Namespace: namespace.Name,
			Spec:      workspacesv1alpha1.ActorSpec{Profile: workspacesv1alpha1.ActorProfile{Inline: "actor: {driver: linux-firecracker, command: [echo, smoke]}"}},
		}

		Expect(k8sClient.Create(ctx, workspace)).To(Succeed())
		Expect(k8sClient.Create(ctx, actor)).To(Succeed())

		stale := workspace.DeepCopy()
		now := time.Now()
		admitted, err := executorlease.Acquire(ctx, k8sClient, k8sClient, workspace, actor, now, now.Add(time.Hour))
		Expect(err).NotTo(HaveOccurred())
		Expect(admitted).To(BeTrue())

		owner := &WorkspaceRetentionReconciler{Client: k8sClient, APIReader: k8sClient}
		err = owner.requestSuspension(ctx, stale, workspacesv1alpha1.WorkspaceAutomaticSuspendIdle)
		Expect(apierrors.IsConflict(err)).To(BeTrue(), "a concurrent lease invalidates the idle decision")
		Expect(executorlease.Release(ctx, k8sClient, k8sClient, client.ObjectKeyFromObject(workspace), actor.UID)).To(Succeed())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(workspace), workspace)).To(Succeed())
		generation := workspace.Generation
		Expect(owner.requestSuspension(ctx, workspace, workspacesv1alpha1.WorkspaceAutomaticSuspendIdle)).To(Succeed())
		Expect(workspace.Generation).To(Equal(generation + 1))
		Expect(executorlease.CanWake(workspace)).To(BeTrue())
		admitted, err = executorlease.Acquire(ctx, k8sClient, k8sClient, workspace, actor, now, now.Add(time.Hour))
		Expect(err).NotTo(HaveOccurred())
		Expect(admitted).To(BeTrue())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(workspace), workspace)).To(Succeed())
		workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
		Expect(k8sClient.Update(ctx, workspace)).To(Succeed())
		workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
		Expect(k8sClient.Update(ctx, workspace)).To(Succeed())
		Expect(executorlease.CanWake(workspace)).To(BeFalse(), "owner spec edits invalidate automatic wake")
		admitted, err = executorlease.Acquire(ctx, k8sClient, k8sClient, workspace, actor, now, now.Add(time.Hour))
		Expect(err).NotTo(HaveOccurred())
		Expect(admitted).To(BeFalse())
	})
})

var _ = Describe("WorkspaceExec API validation", func() {
	It("allows a stop transition when optional execution fields are absent", func() {
		process := &workspacesv1alpha1.WorkspaceExec{
			GenerateName: "validation-",
			Namespace:    testAPINamespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef:    workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: "workspace"},
				Command:      []string{testTrueValue},
				DesiredState: workspacesv1alpha1.WorkspaceExecDesiredStateRunning,
			},
		}
		Expect(k8sClient.Create(ctx, process)).To(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(ctx, process) })

		current := new(workspacesv1alpha1.WorkspaceExec)
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(process), current)).To(Succeed())
		current.Spec.DesiredState = workspacesv1alpha1.WorkspaceExecDesiredStateStopped
		Expect(k8sClient.Update(ctx, current)).To(Succeed())
	})
})
