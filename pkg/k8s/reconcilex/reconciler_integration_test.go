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

package reconcilex_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// widgetCRD serves the Widget test kind with a status subresource, so the
// API server bumps metadata.generation on spec changes only.
func widgetCRD() *apiextensionsv1.CustomResourceDefinition {
	const object = "object"

	preserve := true

	return &apiextensionsv1.CustomResourceDefinition{
		Name: "widgets.example.com",
		Spec: apiextensionsv1.CustomResourceDefinitionSpec{
			Group: widgetGV.Group,
			Scope: apiextensionsv1.NamespaceScoped,
			Names: apiextensionsv1.CustomResourceDefinitionNames{
				Plural:   "widgets",
				Singular: "widget",
				Kind:     "Widget",
				ListKind: "WidgetList",
			},
			Versions: []apiextensionsv1.CustomResourceDefinitionVersion{
				{
					Name:    widgetGV.Version,
					Served:  true,
					Storage: true,
					Schema: &apiextensionsv1.CustomResourceValidation{
						OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{
							Type: object,
							Properties: map[string]apiextensionsv1.JSONSchemaProps{
								"spec": {
									Type:                   object,
									XPreserveUnknownFields: &preserve,
								},
								"status": {
									Type:                   object,
									XPreserveUnknownFields: &preserve,
								},
							},
						},
					},
					Subresources: &apiextensionsv1.CustomResourceSubresources{
						Status: &apiextensionsv1.CustomResourceSubresourceStatus{},
					},
				},
			},
		},
	}
}

// startAPIServer starts a real kube-apiserver (envtest) that serves Widgets
// and returns a direct client to it. The client has no cache, so these tests
// see API server behavior and not informer lag.
func startAPIServer(t *testing.T) client.Client {
	t.Helper()

	env := &envtest.Environment{
		CRDs:                  []*apiextensionsv1.CustomResourceDefinition{widgetCRD()},
		ErrorIfCRDPathMissing: false,
	}

	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })

	cl, err := client.New(cfg, client.Options{Scheme: widgetScheme(t)})
	require.NoError(t, err)

	return cl
}

func TestReconcilerAPIServer(t *testing.T) { //nolint:paralleltest // one envtest API server for the subtests
	cl := startAPIServer(t)
	ctx := context.Background()

	newReconciler := func(t *testing.T, c *reconcilex.Controller[*Widget, *widgetPass]) *reconcilex.Reconciler[*Widget] {
		t.Helper()

		kube := reconcilex.NewKube(cl, reconcilex.WithLiveReader(cl), reconcilex.WithScheme(cl.Scheme()))
		r, err := reconcilex.New("widget", kube, c)
		require.NoError(t, err)

		return r
	}
	reconcileName := func(t *testing.T, r *reconcilex.Reconciler[*Widget], name string) {
		t.Helper()

		_, err := r.Reconcile(ctx, ctrl.Request{Namespace: testNamespace, Name: name})
		require.NoError(t, err)
	}
	createWidget := func(t *testing.T, name, image string) {
		t.Helper()

		require.NoError(t, cl.Create(ctx, &Widget{
			Namespace: testNamespace,
			Name:      name,
			Labels:    map[string]string{"a": "b"},
			Spec:      WidgetSpec{Image: image},
		}))
	}

	// ROOT CAUSE:
	//
	// PatchObject and the status write recorded the resourceVersion they
	// started from as written past, even when the API server accepted the
	// patch as a no-op and kept that resourceVersion. The stale-read guard
	// then skipped every later pass over the current object, so a deleted
	// child was never recreated until an unrelated write moved the object.
	//
	// Only a write that moved the resourceVersion is recorded now.
	t.Run("keeps reconciling after a no-op object patch", func(t *testing.T) { //nolint:paralleltest // shares the API server
		createWidget(t, "noop", "busybox")

		noopLabel := &reconcilex.Phase[*widgetPass]{
			Name: "NoopLabel",
			Handler: reconcilex.ActFunc[*widgetPass](func(s *widgetPass) (reconcilex.Observation, error) {
				// The label is already there, so the API server changes nothing.
				return reconcilex.Observation{}, s.PatchObject(func(w *Widget) { w.Labels["a"] = "b" })
			}),
		}
		ctl := newWidgetController(widgetPhases(noopLabel))
		r := newReconciler(t, ctl)

		// NOTICE: the API server answers a patch that changes nothing with
		// the stored object, at the same resourceVersion (no etcd write).
		var w Widget
		require.NoError(t, cl.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: "noop"}, &w))
		noop := w.DeepCopyObject().(*Widget)
		require.NoError(t, cl.Patch(ctx, noop, client.MergeFromWithOptions(&w, client.MergeFromWithOptimisticLock{})))
		require.Equal(t, w.ResourceVersion, noop.ResourceVersion)

		for range 3 {
			reconcileName(t, r, "noop")
		}

		pod := &corev1.Pod{Namespace: testNamespace, Name: "noop"}
		require.NoError(t, cl.Delete(ctx, pod, client.GracePeriodSeconds(0)))

		reconcileName(t, r, "noop")

		err := cl.Get(ctx, client.ObjectKeyFromObject(pod), pod)
		require.NoError(t, err, "the pass after the delete recreates the Pod")
	})

	// ROOT CAUSE:
	//
	// Ready was derived for the generation the pass started at. A phase that
	// changed spec through PatchObject moved the object to a newer
	// generation, and the runner still published Ready=True for the older
	// one on it.
	//
	// Ready still describes the generation the pass observed, but is not
	// True for it once the object is newer; it is NotObserved until the
	// next pass observes the new generation.
	t.Run("does not publish Ready for a generation the pass moved past", func(t *testing.T) { //nolint:paralleltest // shares the API server
		createWidget(t, "moved", "old")

		c := reconcilex.NewController[*Widget, *widgetPass](
			&reconcilex.ConditionSet{
				Ready:       condReady,
				ReadyReason: condReady,
				Types:       []*reconcilex.ConditionType{{Name: condImageResolved, CountsTowardReady: true}},
			},
			func(w *Widget) *[]metav1.Condition { return &w.Status.Conditions },
			func(p *reconcilex.Pass[*Widget]) (*widgetPass, error) { return &widgetPass{Pass: p}, nil },
			[]*reconcilex.Phase[*widgetPass]{
				{
					Owns: condImageResolved,
					Handler: steps(observeImage, func(s *widgetPass) (reconcilex.Observation, error) {
						if s.Object().Spec.Image != "old" {
							return reconcilex.Observation{}, nil
						}

						return reconcilex.Observation{}, s.PatchObject(func(w *Widget) { w.Spec.Image = "new" })
					}, nil),
				},
			},
			reconcilex.WithObservedGeneration(func(w *Widget) *int64 { return &w.Status.ObservedGeneration }),
		)
		r := newReconciler(t, c)

		reconcileName(t, r, "moved")

		var w Widget
		require.NoError(t, cl.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: "moved"}, &w))
		require.Equal(t, int64(2), w.Generation, "the spec patch moved the generation")

		ready := meta.FindStatusCondition(w.Status.Conditions, condReady)
		require.NotNil(t, ready)
		assert.NotEqual(t, metav1.ConditionTrue, ready.Status, "Ready=True observed generation %d", ready.ObservedGeneration)

		reconcileName(t, r, "moved")

		require.NoError(t, cl.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: "moved"}, &w))
		ready = meta.FindStatusCondition(w.Status.Conditions, condReady)
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionTrue, ready.Status)
		assert.Equal(t, w.Generation, ready.ObservedGeneration)
		assert.Equal(t, w.Generation, w.Status.ObservedGeneration)
	})
}
