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

package workspacectrl

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/repositoryaccess"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func TestWorkspacesForRepositoryLease(t *testing.T) {
	t.Parallel()

	t.Run("wakes the Workspaces the hold set names and no other holder", func(t *testing.T) {
		t.Parallel()

		first := &workspacesv1alpha1.Workspace{Name: "first", Namespace: testNamespace, UID: "lease-first-uid"}
		second := &workspacesv1alpha1.Workspace{Name: "second", Namespace: testNamespace, UID: "lease-second-uid"}
		lease := &coordinationv1.Lease{Name: "rc-repository-example", Namespace: testNamespace}
		require.NoError(t, holdset.Encode(lease, repositoryaccess.StateAnnotation, holdset.State{Holders: []holdset.Holder{
			repositoryaccess.Holder(repositoryaccess.KindWorkspace, first, repositoryaccess.Mount),
			repositoryaccess.Holder(repositoryaccess.KindWorkspace, second, repositoryaccess.Mount),
			{Kind: repositoryaccess.KindRepositorySync, Name: "sync", UID: "sync-uid", Mode: repositoryaccess.Write},
		}}))

		assert.ElementsMatch(t, []reconcile.Request{
			{NamespacedName: client.ObjectKeyFromObject(first)},
			{NamespacedName: client.ObjectKeyFromObject(second)},
		}, workspacesForRepositoryLease(t.Context(), lease))
	})

	t.Run("wakes nothing for an unreadable hold set", func(t *testing.T) {
		t.Parallel()

		lease := &coordinationv1.Lease{
			Name:        "rc-repository-example",
			Namespace:   testNamespace,
			Annotations: map[string]string{repositoryaccess.StateAnnotation: "{"},
		}

		assert.Empty(t, workspacesForRepositoryLease(t.Context(), lease))
	})
}

func TestRepositoryLeaseHandler(t *testing.T) {
	t.Parallel()

	repository := &repositoriesv1alpha1.Repository{Name: "mounted-repo", Namespace: testNamespace, UID: "repo-uid"}
	waiting := &workspacesv1alpha1.Workspace{
		Name:      "waiting",
		Namespace: testNamespace,
		UID:       "waiting-uid",
		Spec: workspacesv1alpha1.WorkspaceSpec{
			Mounts: []workspacesv1alpha1.WorkspaceMount{
				{
					Name:          "mounted-repo",
					Path:          "/workspace/mounted-repo",
					RepositoryRef: &workspacesv1alpha1.LocalReference{Name: repository.Name},
				},
			},
		},
	}
	bystander := &workspacesv1alpha1.Workspace{Name: "bystander", Namespace: testNamespace, UID: "bystander-uid"}
	kube := fake.NewClientBuilder().
		WithScheme(newTestScheme(t)).
		WithObjects(waiting, bystander).
		WithIndex(&workspacesv1alpha1.Workspace{}, workspaceMountIndex.Field, func(obj client.Object) []string {
			return mountedNames(obj.(*workspacesv1alpha1.Workspace))
		}).
		Build()
	r := &WorkspaceReconciler{Client: kube}

	newLease := func(t *testing.T, holders ...holdset.Holder) *coordinationv1.Lease {
		t.Helper()

		lease := &coordinationv1.Lease{
			Name:      repositoryaccess.LeaseKey(repository).Name,
			Namespace: testNamespace,
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: repositoriesv1alpha1.SchemeGroupVersion.String(),
					Kind:       "Repository",
					Name:       repository.Name,
					UID:        repository.UID,
				},
			},
		}
		require.NoError(t, holdset.Encode(lease, repositoryaccess.StateAnnotation, holdset.State{Holders: holders}))

		return lease
	}
	sync := holdset.Holder{Kind: repositoryaccess.KindRepositorySync, Name: "repo-sync", UID: "repo-sync-uid", Mode: repositoryaccess.Write}

	update := func(old, current *coordinationv1.Lease) []reconcile.Request {
		queue := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
		defer queue.ShutDown()

		r.repositoryLeaseHandler().Update(t.Context(), event.UpdateEvent{ObjectOld: old, ObjectNew: current}, queue)

		var requests []reconcile.Request
		for queue.Len() > 0 {
			item, _ := queue.Get()
			requests = append(requests, item)
			queue.Done(item)
		}

		return requests
	}

	// ROOT CAUSE:
	//
	// A Workspace whose admission found the access Lease busy is not in its
	// hold set, and the Lease watch woke only the Workspaces the hold set
	// names. A conflicting reservation released before the Repository
	// controller mirrored it into Repository status made no Repository
	// event, so the waiting Workspace was never woken.
	//
	// The fix wakes the Workspaces that mount the Lease's Repository when a
	// holder leaves the hold set.
	t.Run("wakes the Workspaces that mount the Repository when a holder is released", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, []reconcile.Request{
			{NamespacedName: client.ObjectKeyFromObject(waiting)},
		}, update(newLease(t, sync), newLease(t)))
	})

	t.Run("does not wake mounters when a holder is only added", func(t *testing.T) {
		t.Parallel()

		assert.Empty(t, update(newLease(t), newLease(t, sync)))
	})
}

func TestWorkspacesForConfigMap(t *testing.T) {
	t.Parallel()

	consumer := &workspacesv1alpha1.Workspace{
		Name:      "consumer",
		Namespace: testNamespace,
		Spec: workspacesv1alpha1.WorkspaceSpec{
			Environments: []workspacesv1alpha1.WorkspaceEnvironmentReference{
				{Name: "team-env"},
			},
		},
	}
	unrelated := &workspacesv1alpha1.Workspace{Name: "unrelated", Namespace: testNamespace}
	kube := fake.NewClientBuilder().
		WithScheme(newTestScheme(t)).
		WithObjects(consumer, unrelated).
		WithIndex(&workspacesv1alpha1.Workspace{}, workspaceObjectRefIndex.Field, func(obj client.Object) []string {
			return referencedObjects(obj.(*workspacesv1alpha1.Workspace))
		}).
		WithIndex(&workspacesv1alpha1.Workspace{}, workspaceEnvironmentIndex.Field, func(obj client.Object) []string {
			return workspaceEnvironmentIndex.Extract(obj.(*workspacesv1alpha1.Workspace))
		}).
		Build()
	r := &WorkspaceReconciler{Client: kube}

	// ROOT CAUSE:
	//
	// The ConfigMap watch mapped only ConfigMaps a Workspace spec names.
	// An Environment revision's EnvSpec ConfigMap is named only by the
	// Environment's status, so when that status reached the cache before
	// the ConfigMap, the Workspace blocked on the missing ConfigMap and its
	// arrival woke nothing.
	//
	// The fix also wakes the Workspaces that use the Environment a revision
	// ConfigMap belongs to.
	t.Run("wakes the Workspaces that use the Environment of a revision ConfigMap", func(t *testing.T) {
		t.Parallel()

		revision := &corev1.ConfigMap{
			Name:      workspaceobj.EnvironmentRevisionConfigMapName("team-env", 2),
			Namespace: testNamespace,
			Labels: map[string]string{
				workspaceobj.EnvironmentManagedByLabel: "team-env",
			},
		}

		assert.Equal(t, []reconcile.Request{
			{NamespacedName: client.ObjectKeyFromObject(consumer)},
		}, r.workspacesForConfigMap(t.Context(), revision))
	})
}

func TestWorkspacesForStorageClass(t *testing.T) {
	t.Parallel()

	waiting := &workspacesv1alpha1.Workspace{Name: "waiting", Namespace: testNamespace, UID: "waiting-uid"}
	bound := &workspacesv1alpha1.Workspace{Name: "bound", Namespace: testNamespace, UID: "bound-uid"}
	scheme := newTestScheme(t)
	claim := func(t *testing.T, owner *workspacesv1alpha1.Workspace, phase corev1.PersistentVolumeClaimPhase) *corev1.PersistentVolumeClaim {
		t.Helper()

		pvc := &corev1.PersistentVolumeClaim{
			Name:      "workspace-" + owner.Name + "-home",
			Namespace: testNamespace,
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: new(testLateStorageClass),
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: phase},
		}
		require.NoError(t, controllerutil.SetControllerReference(owner, pvc, scheme))

		return pvc
	}
	kube := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(waiting, bound, claim(t, waiting, corev1.ClaimPending), claim(t, bound, corev1.ClaimBound)).
		WithIndex(&corev1.PersistentVolumeClaim{}, pendingClaimStorageClassIndex.Field, func(obj client.Object) []string {
			return pendingClaimStorageClassIndex.Extract(obj.(*corev1.PersistentVolumeClaim))
		}).
		Build()
	r := &WorkspaceReconciler{Client: kube}

	// ROOT CAUSE:
	//
	// BindsOnFirstConsumer treats a named StorageClass that does not exist
	// as Immediate, so the Workspace waits for the Home PVC to bind before it
	// creates the Pod. Nothing watched StorageClasses, and creating the
	// class with WaitForFirstConsumer changes neither the PVC nor emits a
	// Warning Event, so the Workspace stayed waiting for a binding that
	// needs its Pod.
	//
	// The fix watches StorageClasses and wakes the Workspaces whose Pending
	// PVCs name the class.
	t.Run("wakes the Workspaces whose Pending PVCs name the class", func(t *testing.T) {
		t.Parallel()

		class := &storagev1.StorageClass{Name: testLateStorageClass, Provisioner: "example.com/csi"}

		assert.Equal(t, []reconcile.Request{
			{NamespacedName: client.ObjectKeyFromObject(waiting)},
		}, r.workspacesForStorageClass(t.Context(), class))
	})
}

func TestWorkspacesForRuntimeDefinition(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// workspacesForRuntimeDefinition listed every cached Workspace and
	// filtered by namespace on each RuntimeDefinition event, even for a
	// definition that names one namespace, and its index held only the
	// applied definition. A Workspace that recorded the definition as
	// skipped outside its match was never woken (ADR 0016 "Which workloads
	// a change wakes").
	//
	// The fix indexes skipped definitions too and lists only the namespaces
	// a definition names literally.
	t.Run("wakes recorded and selected Workspaces through indexed lookups", func(t *testing.T) {
		t.Parallel()

		def := &configsv1alpha1.RuntimeDefinition{
			Name: "team-runtime",
			Spec: configsv1alpha1.RuntimeDefinitionSpec{
				Match: configsv1alpha1.RuntimeDefinitionMatch{
					Namespaces: []string{"ns-alpha"},
				},
			},
		}
		selected := &workspacesv1alpha1.Workspace{Name: "selected", Namespace: "ns-alpha"}
		skipped := &workspacesv1alpha1.Workspace{
			Name:      "skipped",
			Namespace: "ns-gamma",
			Status: workspacesv1alpha1.WorkspaceStatus{
				Runtime: &runtimedef.ResolvedRuntime{
					Skipped: []runtimedef.SkippedDefinition{
						{
							Name:   def.Name,
							Reason: "NotAccepted",
						},
					},
				},
			},
		}
		unrelated := &workspacesv1alpha1.Workspace{Name: "unrelated", Namespace: "ns-beta"}

		unscopedLists := 0
		kube := interceptor.NewClient(
			fake.NewClientBuilder().
				WithScheme(newTestScheme(t)).
				WithObjects(selected, skipped, unrelated).
				WithIndex(&workspacesv1alpha1.Workspace{}, workspaceRuntimeDefinitionIndex.Field, func(obj client.Object) []string {
					return workspaceRuntimeDefinitionIndex.Extract(obj.(*workspacesv1alpha1.Workspace))
				}).
				Build(),
			interceptor.Funcs{
				List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
					applied := new(client.ListOptions)
					applied.ApplyOptions(opts)
					if _, ok := list.(*workspacesv1alpha1.WorkspaceList); ok && applied.Namespace == "" && applied.FieldSelector == nil {
						unscopedLists++
					}

					return c.List(ctx, list, opts...)
				},
			},
		)
		r := &WorkspaceReconciler{Client: kube}

		assert.ElementsMatch(t, []reconcile.Request{
			{NamespacedName: client.ObjectKeyFromObject(selected)},
			{NamespacedName: client.ObjectKeyFromObject(skipped)},
		}, r.workspacesForRuntimeDefinition(t.Context(), def))
		assert.Zero(t, unscopedLists, "a definition that names its namespaces must not list every Workspace")
	})
}

func TestRuntimeDefinitionWatchMapperUpdateUnion(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// EnqueueRequestsFromMapFunc only receives the new RuntimeDefinition object
	// on Update events. When spec.match.namespaces narrowed from ["team-a", "team-b"]
	// to ["team-a"], Workspaces and WarmPools in team-b were never re-enqueued
	// and remained stuck on the previous definition.
	//
	// Using runtimeDefinitionWatchHandler unions old and new match namespaces on
	// Update events so previously matched namespaces are re-enqueued.
	const (
		nsAlpha = "ns-alpha"
		nsBeta  = "ns-beta"
		nsGamma = "ns-gamma"
	)

	wsA := &workspacesv1alpha1.Workspace{Name: "ws-a", Namespace: nsAlpha}
	wsB := &workspacesv1alpha1.Workspace{Name: "ws-b", Namespace: nsBeta}
	wsC := &workspacesv1alpha1.Workspace{Name: "ws-c", Namespace: nsGamma}

	kube := k8stest.NewFakeClientBuilder(t, wsA, wsB, wsC).Build()

	oldDef := &configsv1alpha1.RuntimeDefinition{
		Name: "sysbox-override",
		Spec: configsv1alpha1.RuntimeDefinitionSpec{
			Match: configsv1alpha1.RuntimeDefinitionMatch{
				Namespaces: []string{nsAlpha, nsBeta},
			},
		},
	}
	newDef := &configsv1alpha1.RuntimeDefinition{
		Name: "sysbox-override",
		Spec: configsv1alpha1.RuntimeDefinitionSpec{
			Match: configsv1alpha1.RuntimeDefinitionMatch{
				Namespaces: []string{nsAlpha},
			},
		},
	}

	drainQueue := func(q workqueue.TypedRateLimitingInterface[reconcile.Request]) []reconcile.Request {
		var out []reconcile.Request

		for q.Len() > 0 {
			item, shutdown := q.Get()
			if shutdown {
				break
			}

			out = append(out, item)
			q.Done(item)
		}

		return out
	}

	t.Run("workspace watch enqueues previously matched namespace when namespaces narrow", func(t *testing.T) {
		t.Parallel()

		r := &WorkspaceReconciler{Client: kube}

		q := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
		defer q.ShutDown()

		h := reconcilex.NewWatchHandler[*configsv1alpha1.RuntimeDefinition](r.workspacesForRuntimeDefinition)
		h.Update(context.Background(), event.UpdateEvent{ObjectOld: oldDef, ObjectNew: newDef}, q)

		reqs := drainQueue(q)
		assert.ElementsMatch(t, []reconcile.Request{
			{NamespacedName: client.ObjectKeyFromObject(wsA)},
			{NamespacedName: client.ObjectKeyFromObject(wsB)},
		}, reqs)
	})
}
