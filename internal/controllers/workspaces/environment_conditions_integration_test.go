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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

// environmentCondition returns condition conditionType of env, failing when
// the controller did not report it.
func environmentCondition(env *workspacesv1alpha1.WorkspaceEnvironment, conditionType string) metav1.Condition {
	condition := meta.FindStatusCondition(env.Status.Conditions, conditionType)
	ExpectWithOffset(1, condition).NotTo(BeNil(), "condition %s is reported", conditionType)

	return *condition
}

// These scenarios drive each WorkspaceEnvironment condition through its
// healthy and unhealthy states against a real API server, and check that
// Ready follows the conditions that count toward it.
var _ = Describe("WorkspaceEnvironment conditions", func() {
	It("reports every condition of a new Environment and becomes Ready once its storage binds", func() {
		fixture := newEnvironmentFixture()
		environment := fixture.createEnvironment("conditions", nil)

		provisioning := fixture.reconcile(environment)
		Expect(environmentCondition(provisioning, workspacesv1alpha1.WorkspaceEnvironmentConditionRuntimeResolved).Status).To(Equal(metav1.ConditionTrue))
		Expect(environmentCondition(provisioning, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt).Reason).To(Equal("NoEnvSpec"))
		Expect(environmentCondition(provisioning, workspacesv1alpha1.WorkspaceEnvironmentConditionRevisionReady).Status).To(Equal(metav1.ConditionTrue))
		Expect(environmentCondition(provisioning, workspacesv1alpha1.WorkspaceEnvironmentConditionCommitted).Reason).To(Equal("NoCommitRequested"))
		Expect(environmentCondition(provisioning, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady).Reason).To(Equal("Blocked"), "a draft needs ready storage")

		systemChanges := environmentCondition(provisioning, workspacesv1alpha1.WorkspaceEnvironmentConditionSystemChangesNeedImage)
		Expect(systemChanges.Status).To(Equal(metav1.ConditionFalse), "an abnormal-true condition is healthy when False")
		Expect(systemChanges.Reason).To(Equal("NoUncapturedSystemChanges"))

		storage := environmentCondition(provisioning, workspacesv1alpha1.WorkspaceEnvironmentConditionStorageReady)
		Expect(storage.Status).To(Equal(metav1.ConditionFalse))

		ready := environmentCondition(provisioning, workspacesv1alpha1.WorkspaceEnvironmentConditionReady)
		Expect(ready.Status).To(Equal(metav1.ConditionFalse))
		Expect(ready.Reason).To(Equal(storage.Reason), "Ready copies the first unhealthy counted condition")

		fixture.bind(provisioning.Status.CurrentVolumeClaimName)
		bound := fixture.reconcile(environment)
		Expect(environmentCondition(bound, workspacesv1alpha1.WorkspaceEnvironmentConditionStorageReady).Status).To(Equal(metav1.ConditionTrue))
		Expect(environmentCondition(bound, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady).Reason).To(Equal(workspacesv1alpha1.EnvironmentReasonNoDraft))

		ready = environmentCondition(bound, workspacesv1alpha1.WorkspaceEnvironmentConditionReady)
		Expect(ready.Status).To(Equal(metav1.ConditionTrue))
		Expect(ready.Reason).To(Equal("EnvironmentReady"))
		Expect(ready.ObservedGeneration).To(Equal(bound.Generation))
		Expect(bound.Status.ObservedGeneration).To(Equal(bound.Generation))
	})

	It("reports RuntimeResolved False and blocks storage when the placement conflicts with the OS", func() {
		fixture := newEnvironmentFixture()
		environment := fixture.createEnvironment("conflicting-placement", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.NodeSelector = map[string]string{corev1.LabelOSStable: string(corev1.Windows)}
		})

		reconciled := fixture.reconcile(environment)

		runtime := environmentCondition(reconciled, workspacesv1alpha1.WorkspaceEnvironmentConditionRuntimeResolved)
		Expect(runtime.Status).To(Equal(metav1.ConditionFalse))
		Expect(runtime.Reason).To(Equal("OSPlacementConflict"))
		Expect(environmentCondition(reconciled, workspacesv1alpha1.WorkspaceEnvironmentConditionStorageReady).Reason).To(Equal("Blocked"), "storage needs a resolved runtime")
		Expect(environmentCondition(reconciled, workspacesv1alpha1.WorkspaceEnvironmentConditionReady).Reason).To(Equal("OSPlacementConflict"))
		Expect(reconciled.Status.CurrentVolumeClaimName).To(BeEmpty(), "nothing is provisioned for an unresolved runtime")
	})

	It("reports Built and RevisionReady False while spec.envSpec selects no data", func() {
		fixture := newEnvironmentFixture()
		environment := fixture.createEnvironment("missing-envspec", func(spec *workspacesv1alpha1.WorkspaceEnvironmentSpec) {
			spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{
				ConfigMapRef: corev1.ConfigMapKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "absent"},
					Key:                  workspacesv1alpha1.EnvironmentEnvSpecKey,
				},
			}
		})

		reconciled := fixture.reconcile(environment)

		built := environmentCondition(reconciled, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt)
		Expect(built.Status).To(Equal(metav1.ConditionFalse))
		Expect(built.Reason).To(Equal(workspacesv1alpha1.EnvironmentReasonEnvSpecNotFound))

		revision := environmentCondition(reconciled, workspacesv1alpha1.WorkspaceEnvironmentConditionRevisionReady)
		Expect(revision.Status).To(Equal(metav1.ConditionFalse))
		Expect(revision.Reason).To(Equal(workspacesv1alpha1.EnvironmentReasonEnvSpecNotFound), "the revision waits for the same failure")
		Expect(environmentCondition(reconciled, workspacesv1alpha1.WorkspaceEnvironmentConditionReady).Status).To(Equal(metav1.ConditionFalse))
	})

	It("reports Committed False when a commit has no draft, and Ready stays True", func() {
		fixture := newEnvironmentFixture()
		environment := fixture.createEnvironment("commit-without-draft", nil)
		fixture.readyRevision(environment)

		current := fixture.get(environment)
		current.Spec.Commit++
		Expect(k8sClient.Update(ctx, current)).To(Succeed())

		rejected := fixture.reconcile(environment)

		committed := environmentCondition(rejected, workspacesv1alpha1.WorkspaceEnvironmentConditionCommitted)
		Expect(committed.Status).To(Equal(metav1.ConditionFalse))
		Expect(committed.Reason).To(Equal(workspacesv1alpha1.EnvironmentReasonNoDraft))
		Expect(committed.ObservedGeneration).To(Equal(rejected.Generation), "rcctl env commit reads the rejection at the current generation")
		Expect(workspacesv1alpha1.IsEnvironmentCommitRejection(committed.Reason)).To(BeTrue())
		Expect(environmentCondition(rejected, workspacesv1alpha1.WorkspaceEnvironmentConditionReady).Status).To(Equal(metav1.ConditionTrue), "a rejected commit leaves the current revision usable")
	})

	It("reports DraftReady through the draft and editor lifecycle", func() {
		fixture := newEnvironmentFixture()
		environment := fixture.createEnvironment("draft-lifecycle", nil)
		fixture.readyRevision(environment)

		By("recording a draft that does not exist")

		current := fixture.get(environment)
		current.Status.DraftVolumeClaimName = "draft-lifecycle-draft-2"
		Expect(k8sClient.Status().Update(ctx, current)).To(Succeed())

		missing := fixture.reconcile(environment)
		Expect(environmentCondition(missing, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady).Reason).To(Equal(workspacesv1alpha1.EnvironmentReasonDraftMissing))

		By("binding the draft without an editor")

		owner := fixture.get(environment)
		draft := environmentVolumeClaim(owner, "draft-lifecycle-draft-2", owner.Status.CurrentVolumeClaimName)
		Expect(controllerutil.SetControllerReference(owner, draft, k8sClient.Scheme())).To(Succeed())
		Expect(k8sClient.Create(ctx, draft)).To(Succeed())
		fixture.bind(draft.Name)
		stopped := fixture.reconcile(environment)
		draftReady := environmentCondition(stopped, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady)
		Expect(draftReady.Status).To(Equal(metav1.ConditionFalse))
		Expect(draftReady.Reason).To(Equal("EditorStopped"))
		Expect(environmentCondition(stopped, workspacesv1alpha1.WorkspaceEnvironmentConditionReady).Status).To(Equal(metav1.ConditionTrue), "DraftReady does not count toward Ready")
	})

	It("requeues a converged Environment only at a declared deadline", func() {
		fixture := newEnvironmentFixture()
		environment := fixture.createEnvironment("steady", nil)
		fixture.readyRevision(environment)

		before := fixture.get(environment)
		result, err := fixture.reconciler.Reconcile(ctx, reconcileRequest(environment))
		Expect(err).NotTo(HaveOccurred())
		Expect(result.RequeueAfter).To(Equal(time.Duration(0)), "nothing is polled")
		Expect(fixture.get(environment).ResourceVersion).To(Equal(before.ResourceVersion), "a steady pass writes nothing")
	})
})

func reconcileRequest(obj client.Object) reconcile.Request {
	return reconcile.Request{NamespacedName: client.ObjectKeyFromObject(obj)}
}
