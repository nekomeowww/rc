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

package workspaces_test

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	testingclock "k8s.io/utils/clock/testing"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	execctrl "github.com/nekomeowww/rc/internal/controllers/workspaces/exec"
	workspacectrl "github.com/nekomeowww/rc/internal/controllers/workspaces/workspace"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspacesmodel "github.com/nekomeowww/rc/internal/models/workspaces"
	"github.com/nekomeowww/rc/internal/needypod"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	testAPINamespace    = "default"
	testServiceName     = "agent"
	testServiceSecret   = "agent-token"
	testServiceCommand  = "device-agent"
	testServiceVariable = "TOKEN"
	testServiceArgument = "--gateway"
	testLeaseActorName  = "lease-owner"
	testLinuxImage      = "example/linux"
	testTenantA         = "team-a"
	testForgedValue     = "forged"
)

var _ = Describe("WorkspaceExec API validation", func() {
	It("allows a stop transition when optional execution fields are absent", func() {
		process := &workspacesv1alpha1.WorkspaceExec{
			GenerateName: "validation-", Namespace: testAPINamespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: "workspace"},
				Command:   []string{testTrueValue}, DesiredState: workspacesv1alpha1.WorkspaceExecDesiredStateRunning,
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
		process := &workspacesv1alpha1.WorkspaceExec{
			Name:       "command",
			Namespace:  namespace.Name,
			Finalizers: []string{execctrl.Finalizer},
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
					Name: workspace.Name,
				},
				Command: []string{testTrueValue},
			},
		}
		Expect(k8sClient.Create(ctx, process)).To(Succeed())
		session := reconcilex.NewSession(ctx, reconcilex.NewKube(k8sClient, reconcilex.WithLiveReader(k8sClient)))
		Expect(workspacesmodel.AdmitExecution(session, workspace, process)).To(Succeed())
		// A successful no-op admission need not change resourceVersion. Closing
		// must still find the committed execution in its authoritative scan.
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(workspace), workspace)).To(Succeed())
		Expect(workspacesmodel.CloseAdmission(session, workspace)).To(Succeed())

		summary, stateErr := workspaceexecs.SummarizeLiveForWorkspace(session, workspace)
		Expect(stateErr).NotTo(HaveOccurred())
		Expect(summary.Active).To(BeNumerically(">", 0))
		Expect(workspacesmodel.ReopenAdmission(session, workspace)).To(Succeed())

		watchedClient, clientErr := client.NewWithWatch(cfg, client.Options{Scheme: k8sClient.Scheme()})
		Expect(clientErr).NotTo(HaveOccurred())

		intercepted := interceptor.NewClient(watchedClient, interceptor.Funcs{
			SubResourceUpdate: func(ctx context.Context, kubeClient client.Client, subResource string, object client.Object, opts ...client.SubResourceUpdateOption) error {
				current := new(workspacesv1alpha1.Workspace)
				Expect(kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), current)).To(Succeed())
				Expect(workspacesmodel.CloseAdmission(reconcilex.NewSession(ctx, reconcilex.NewKube(k8sClient, reconcilex.WithLiveReader(k8sClient))), current)).To(Succeed())

				return kubeClient.SubResource(subResource).Update(ctx, object, opts...)
			},
		})
		// A no-op status write must still enforce the supplied resourceVersion.
		err := workspacesmodel.AdmitExecution(reconcilex.NewSession(ctx, reconcilex.NewKube(intercepted, reconcilex.WithLiveReader(intercepted))), workspace, process)
		Expect(apierrors.IsConflict(err)).To(BeTrue())
		Expect(workspacesmodel.ReopenAdmission(session, workspace)).To(Succeed())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(workspace), workspace)).To(Succeed())
		closedSnapshot := workspace.DeepCopy()
		Expect(workspacesmodel.CloseAdmission(session, closedSnapshot)).To(Succeed())
		Expect(workspacesmodel.ReopenAdmission(session, workspace)).To(Succeed())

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
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image:       testRuntimeImage,
				Storage:     &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
				IdleTimeout: &metav1.Duration{Duration: time.Minute},
				Needy:       &workspacesv1alpha1.WorkspaceNeedy{Executor: &workspacesv1alpha1.WorkspaceNeedyExecutor{}},
			},
		}
		actor := &workspacesv1alpha1.Actor{
			Name:      testLeaseActorName,
			Namespace: namespace.Name,
			Spec:      workspacesv1alpha1.ActorSpec{Profile: workspacesv1alpha1.ActorProfile{Inline: "actor: {driver: linux-firecracker, command: [echo, smoke]}"}},
		}

		Expect(k8sClient.Create(ctx, workspace)).To(Succeed())
		Expect(k8sClient.Create(ctx, actor)).To(Succeed())
		// The needy controller provisions the executor Secret.
		Expect(k8sClient.Create(ctx, &corev1.Secret{Name: needypod.ExecutorSecretName(workspace.Name), Namespace: namespace.Name})).To(Succeed())

		// The runtime starts and turns Ready at now; the owner reconciler
		// below runs after the idle timeout.
		now := time.Now().Truncate(time.Second)
		startWorkspaceRuntime(&workspacectrl.WorkspaceReconciler{
			Client:    k8sClient,
			APIReader: k8sClient,
			Scheme:    k8sClient.Scheme(),
			Config:    mustTestManagerConfigStore(withTestNeedyImage),
			Clock:     testingclock.NewFakeClock(now),
		}, client.ObjectKeyFromObject(workspace))

		session := reconcilex.NewSession(ctx, reconcilex.NewKube(k8sClient, reconcilex.WithLiveReader(k8sClient)))

		watchedClient, clientErr := client.NewWithWatch(cfg, client.Options{Scheme: k8sClient.Scheme()})
		Expect(clientErr).NotTo(HaveOccurred())

		acquireLeaseOnPatch := true
		intercepted := interceptor.NewClient(watchedClient, interceptor.Funcs{
			Patch: func(ctx context.Context, kubeClient client.WithWatch, object client.Object, patch client.Patch, opts ...client.PatchOption) error {
				if acquireLeaseOnPatch {
					if _, ok := object.(*workspacesv1alpha1.Workspace); ok {
						acquireLeaseOnPatch = false
						current := new(workspacesv1alpha1.Workspace)
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(workspace), current)).To(Succeed())

						leaseSession := reconcilex.NewSession(ctx, reconcilex.NewKube(k8sClient, reconcilex.WithLiveReader(k8sClient)))
						admitted, acquireErr := workspacesmodel.AcquireExecutorLease(leaseSession, current, actor, now, now.Add(time.Hour))
						Expect(acquireErr).NotTo(HaveOccurred())
						Expect(admitted).To(BeTrue())
					}
				}

				return kubeClient.Patch(ctx, object, patch, opts...)
			},
		})

		owner := &workspacectrl.WorkspaceReconciler{
			Client:    intercepted,
			APIReader: k8sClient,
			Scheme:    k8sClient.Scheme(),
			Config:    mustTestManagerConfigStore(withTestNeedyImage),
			Clock:     testingclock.NewFakeClock(now.Add(2 * time.Minute)),
		}
		_, err := owner.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		Expect(err).NotTo(HaveOccurred(), "a conflict ends the pass without an error")
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(workspace), workspace)).To(Succeed())
		Expect(workspace.Spec.DesiredState).NotTo(Equal(workspacesv1alpha1.WorkspaceDesiredStateSuspended), "a concurrent lease invalidates the idle decision")
		Expect(workspacesmodel.ReleaseExecutorLease(session, client.ObjectKeyFromObject(workspace), actor.UID)).To(Succeed())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(workspace), workspace)).To(Succeed())

		generation := workspace.Generation
		_, err = owner.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(workspace), workspace)).To(Succeed())
		Expect(workspace.Generation).To(Equal(generation + 1))
		Expect(workspacesmodel.CanWakeExecutor(workspace)).To(BeTrue())

		admitted, err := workspacesmodel.AcquireExecutorLease(session, workspace, actor, now, now.Add(time.Hour))
		Expect(err).NotTo(HaveOccurred())
		Expect(admitted).To(BeTrue())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(workspace), workspace)).To(Succeed())
		workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
		Expect(k8sClient.Update(ctx, workspace)).To(Succeed())
		workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
		Expect(k8sClient.Update(ctx, workspace)).To(Succeed())
		Expect(workspacesmodel.CanWakeExecutor(workspace)).To(BeFalse(), "owner spec edits invalidate automatic wake")
		admitted, err = workspacesmodel.AcquireExecutorLease(session, workspace, actor, now, now.Add(time.Hour))
		Expect(err).NotTo(HaveOccurred())
		Expect(admitted).To(BeFalse())
	})
})

var _ = Describe("Runtime operating system API", func() {
	It("defaults Linux, accepts Windows and Darwin, and prevents changing a persisted OS", func() {
		namespace := &corev1.Namespace{GenerateName: "runtime-os-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		workspace := &workspacesv1alpha1.Workspace{
			Name: "desktop", Namespace: namespace.Name,
			Spec: workspacesv1alpha1.WorkspaceSpec{OS: corev1.Windows, Storage: &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")}},
		}
		Expect(k8sClient.Create(ctx, workspace)).To(Succeed())
		workspace.Spec.OS = corev1.Linux
		Expect(apierrors.IsInvalid(k8sClient.Update(ctx, workspace))).To(BeTrue())

		darwin := &workspacesv1alpha1.Workspace{
			Name: "mac", Namespace: namespace.Name,
			Spec: workspacesv1alpha1.WorkspaceSpec{OS: "darwin", Image: "example/macos:26.3"},
		}
		Expect(k8sClient.Create(ctx, darwin)).To(Succeed())

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name: "default", Namespace: namespace.Name,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{Image: testLinuxImage, Storage: workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")}},
		}
		Expect(k8sClient.Create(ctx, environment)).To(Succeed())
		Expect(environment.Spec.OS).To(Equal(corev1.Linux))
		environment.Spec.OS = corev1.Windows
		Expect(apierrors.IsInvalid(k8sClient.Update(ctx, environment))).To(BeTrue())

		credential := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "configs.rc.ayaka.io/v1alpha1", "kind": "Credential",
			"metadata": map[string]any{"name": "windows-file", "namespace": namespace.Name},
			"spec": map[string]any{"type": "Process", "process": map[string]any{"files": []any{
				map[string]any{"mountPath": `C:\home\agent\.tool\auth.json`, "dataRef": map[string]any{"name": "fixture", "key": "auth"}},
			}}},
		}}
		Expect(k8sClient.Create(ctx, credential)).To(Succeed(), "Windows credential paths pass the generated CRD schema")
	})
})

var _ = Describe("Workspace runtime Pod metadata API", func() {
	It("rejects keys reserved for rc and accepts other labels, annotations, and priority", func() {
		namespace := &corev1.Namespace{GenerateName: "pod-metadata-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		workspace := &workspacesv1alpha1.Workspace{
			Name: "pod-metadata", Namespace: namespace.Name,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				PriorityClassName: "workspace-high",
				PodMetadata: &workspacesv1alpha1.WorkspacePodMetadata{
					Labels:      map[string]string{"example.com/tenant": testTenantA},
					Annotations: map[string]string{"karpenter.sh/do-not-disrupt": testTrueValue},
				},
			},
		}
		Expect(k8sClient.Create(ctx, workspace)).To(Succeed())

		for _, key := range []string{
			workspaceobj.WorkspaceManagedByLabel,
			"rc.ayaka.io/repository",
		} {
			workspace.Spec.PodMetadata.Labels = map[string]string{key: testForgedValue}
			Expect(apierrors.IsInvalid(k8sClient.Update(ctx, workspace))).To(BeTrue(), key)
		}

		workspace.Spec.PodMetadata.Labels = nil
		workspace.Spec.PodMetadata.Annotations = map[string]string{workspaceobj.WorkspaceTopologyAnnotation: testForgedValue}
		Expect(apierrors.IsInvalid(k8sClient.Update(ctx, workspace))).To(BeTrue())
		workspace.Spec.PodMetadata.Annotations = map[string]string{"notrc.ayaka.io/tenant": testTenantA}
		Expect(k8sClient.Update(ctx, workspace)).To(Succeed())
		workspace.Spec.PriorityClassName = "Not_A_Name"
		Expect(apierrors.IsInvalid(k8sClient.Update(ctx, workspace))).To(BeTrue())
	})
})

var _ = Describe("Environments API", func() {
	It("defaults an Environment's scope to Home and keeps it immutable", func() {
		namespace := &corev1.Namespace{GenerateName: "environment-scope-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name: "py", Namespace: namespace.Name,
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
		namespace := &corev1.Namespace{GenerateName: "environment-activation-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name: "py", Namespace: namespace.Name,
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
		namespace := &corev1.Namespace{GenerateName: "workspace-environments-"}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, namespace)).To(Succeed()) })

		workspace := &workspacesv1alpha1.Workspace{
			Name: "dev", Namespace: namespace.Name,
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
