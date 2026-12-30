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
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	environmentctrl "github.com/nekomeowww/rc/internal/controllers/workspaces/environment"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// These scenarios run the WorkspaceEnvironment controller in a manager, so
// they prove that its watches wake it, not a test that calls Reconcile.
var _ = Describe("WorkspaceEnvironment controller watches", Ordered, func() {
	var (
		namespace string
		cached    client.Reader
	)

	environment := func(name string) func(g Gomega) *workspacesv1alpha1.WorkspaceEnvironment {
		return func(g Gomega) *workspacesv1alpha1.WorkspaceEnvironment {
			current := new(workspacesv1alpha1.WorkspaceEnvironment)
			g.Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, current)).To(Succeed())

			return current
		}
	}

	conditionReason := func(name, conditionType string) func(g Gomega) string {
		return func(g Gomega) string {
			condition := meta.FindStatusCondition(environment(name)(g).Status.Conditions, conditionType)
			if condition == nil {
				return ""
			}

			return condition.Reason
		}
	}

	newEnvironment := func(name string) *workspacesv1alpha1.WorkspaceEnvironment {
		return &workspacesv1alpha1.WorkspaceEnvironment{
			Name:      name,
			Namespace: namespace,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image:   testRuntimeImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
			},
		}
	}

	BeforeAll(func() {
		ns := &corev1.Namespace{GenerateName: "environment-watches-"}
		Expect(k8sClient.Create(ctx, ns)).To(Succeed())
		namespace = ns.Name
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, ns)).To(Succeed()) })

		mgr, err := ctrl.NewManager(cfg, ctrl.Options{
			Scheme:     k8sClient.Scheme(),
			Metrics:    metricsserver.Options{BindAddress: "0"},
			Cache:      cache.Options{DefaultNamespaces: map[string]cache.Config{namespace: {}}},
			Controller: config.Controller{SkipNameValidation: new(true)},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(mgr.GetFieldIndexer().IndexField(ctx, &workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames)).To(Succeed())

		reconciler := &environmentctrl.WorkspaceEnvironmentReconciler{
			Client: mgr.GetClient(),
			Scheme: mgr.GetScheme(),
			Config: mustTestManagerConfigStore(),
		}
		cached = reconciler.Client
		Expect(reconciler.SetupWithManager(mgr)).To(Succeed())

		mgrCtx, stopMgr := context.WithCancel(ctx)
		mgrDone := make(chan error, 1)

		go func() {
			mgrDone <- mgr.Start(mgrCtx)
		}()

		DeferCleanup(func() {
			stopMgr()
			Eventually(mgrDone, 10*time.Second).Should(Receive(BeNil()))
		})
	})

	// ROOT CAUSE:
	//
	// StorageReady reads the Warning Events of an unbound PVC to report a
	// provisioning failure, but the controller did not watch Events. A
	// provisioner that fails emits an Event and leaves the PVC unchanged, so
	// nothing woke the Environment and StorageReady stayed Provisioning.
	//
	// The controller now watches PVC Warning Events and wakes the
	// Environment that controls the PVC.
	It("reports a provisioning failure that only an Event announces", func() {
		const name = "provisioning-event"
		Expect(k8sClient.Create(ctx, newEnvironment(name))).To(Succeed())

		Eventually(conditionReason(name, workspacesv1alpha1.WorkspaceEnvironmentConditionStorageReady), 10*time.Second, 100*time.Millisecond).
			Should(Equal(workspaceobj.ReasonProvisioning))

		claimName := environment(name)(Default).Status.CurrentVolumeClaimName
		Expect(claimName).NotTo(BeEmpty())
		Expect(k8sClient.Create(ctx, &corev1.Event{
			Name:      claimName + ".provisioning-failed",
			Namespace: namespace,
			InvolvedObject: corev1.ObjectReference{
				Kind:       "PersistentVolumeClaim",
				APIVersion: "v1",
				Namespace:  namespace,
				Name:       claimName,
			},
			Type:           corev1.EventTypeWarning,
			Reason:         "ProvisioningFailed",
			Message:        "storageclass.storage.k8s.io \"example\" not found",
			FirstTimestamp: metav1.Now(),
			LastTimestamp:  metav1.Now(),
			Source:         corev1.EventSource{Component: "persistentvolume-controller"},
		})).To(Succeed())

		Eventually(conditionReason(name, workspacesv1alpha1.WorkspaceEnvironmentConditionStorageReady), 10*time.Second, 100*time.Millisecond).
			Should(Equal(volumeclaim.ReasonProvisioningFailed))
	})

	// ROOT CAUSE:
	//
	// A Pod or PVC that another owner created under the deterministic name
	// of an Environment child makes the Environment report a conflict and
	// wait. Owns maps only children the Environment controls, so deleting
	// the foreign object woke nothing, and the Environment stayed blocked
	// until an unrelated event.
	//
	// The controller now maps the deletion of a Pod or PVC it does not
	// control to the Environments whose child names it takes.
	It("starts the build once a foreign Pod with the build Pod's name is deleted", func() {
		const name = "foreign-build-pod"

		foreign := &corev1.Pod{
			Name:      workspaceobj.EnvironmentBuildName(name),
			Namespace: namespace,
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{
					{Name: "foreign", Image: testRuntimeImage},
				},
			},
		}
		Expect(k8sClient.Create(ctx, foreign)).To(Succeed())
		// Wait for the Pod cache before the Environment can start a build.
		// Otherwise a conflicting Pod create leaves a build PVC behind.
		// envtest has no PVC protection controller to finish its deletion.
		Eventually(func(g Gomega) {
			pod := new(corev1.Pod)
			g.Expect(cached.Get(ctx, client.ObjectKeyFromObject(foreign), pod)).To(Succeed())
			g.Expect(pod.UID).To(Equal(foreign.UID))
		}, 10*time.Second, 100*time.Millisecond).Should(Succeed())

		Expect(k8sClient.Create(ctx, &corev1.ConfigMap{
			Name:      name + "-envspec",
			Namespace: namespace,
			Data:      map[string]string{workspacesv1alpha1.EnvironmentEnvSpecKey: testUserSpaceEnvSpec},
		})).To(Succeed())

		env := newEnvironment(name)
		env.Spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{
			ConfigMapRef: corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: name + "-envspec"},
				Key:                  workspacesv1alpha1.EnvironmentEnvSpecKey,
			},
		}
		Expect(k8sClient.Create(ctx, env)).To(Succeed())

		Eventually(conditionReason(name, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt), 10*time.Second, 100*time.Millisecond).
			Should(Equal("BuildPodConflict"))

		Expect(k8sClient.Delete(ctx, foreign, client.GracePeriodSeconds(0))).To(Succeed())

		Eventually(func(g Gomega) {
			pod := new(corev1.Pod)
			g.Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(foreign), pod)).To(Succeed())
			g.Expect(metav1.IsControlledBy(pod, environment(name)(g))).To(BeTrue(), "the Environment created its build Pod")
		}, 10*time.Second, 100*time.Millisecond).Should(Succeed())
	})
})
