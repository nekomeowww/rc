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

package actorctrl

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

func TestActorWatchMappers(t *testing.T) {
	t.Parallel()

	scheme := needyTestScheme(t)
	uses := testActor()
	other := testActor()
	other.Name = "other"
	other.UID = "other-uid"
	other.Spec.Executors[0].WorkspaceRef.Name = "elsewhere"
	ended := testActor()
	ended.Name = "ended"
	ended.UID = "ended-uid"
	ended.Status.Phase = workspacesv1alpha1.ActorPhaseSucceeded

	kube := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(uses, other, ended).
		WithIndex(&workspacesv1alpha1.Actor{}, executorWorkspaceIndex, func(obj client.Object) []string {
			return executorWorkspaces.Extract(obj.(*workspacesv1alpha1.Actor))
		}).
		WithIndex(&workspacesv1alpha1.Actor{}, daemonDemandIndex, func(obj client.Object) []string {
			return daemonDemand.Extract(obj.(*workspacesv1alpha1.Actor))
		}).
		Build()
	newList := func() client.ObjectList { return new(workspacesv1alpha1.ActorList) }

	t.Run("a Workspace event wakes only the Actors that use it", func(t *testing.T) {
		t.Parallel()

		requests := executorWorkspaces.EnqueueMapper(kube, newList, nil)(context.Background(), executorWorkspace())
		assert.ElementsMatch(t, []reconcile.Request{
			{Namespace: testNamespace, Name: testActorName},
			{Namespace: testNamespace, Name: "ended"},
		}, requests)
	})

	t.Run("a daemon Deployment event wakes only the Actors that need the daemon", func(t *testing.T) {
		t.Parallel()

		requests := daemonDemand.EnqueueMapper(kube, newList, func(client.Object) string { return needsDaemonValue })(context.Background(), availableDaemon())
		assert.ElementsMatch(t, []reconcile.Request{
			{Namespace: testNamespace, Name: testActorName},
			{Namespace: testNamespace, Name: "other"},
		}, requests)
	})
}
