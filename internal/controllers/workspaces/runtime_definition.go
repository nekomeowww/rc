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

package workspaces

import (
	"context"
	"fmt"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func listRuntimeDefinitions(ctx context.Context, reader client.Reader) ([]configsv1alpha1.RuntimeDefinition, error) {
	if reader == nil {
		return nil, nil
	}

	var list configsv1alpha1.RuntimeDefinitionList

	err := reader.List(ctx, &list)
	if err != nil {
		if runtime.IsNotRegisteredError(err) || meta.IsNoMatchError(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("list RuntimeDefinitions: %w", err)
	}

	return list.Items, nil
}

// runtimeDefinitionWatchHandler creates an EventHandler for RuntimeDefinition
// watches that unions old and new Spec.Match.Namespaces on Update events so
// narrowing namespace matchers still reconciles previously matched objects.
func runtimeDefinitionWatchHandler(
	enqueue func(ctx context.Context, defs ...*configsv1alpha1.RuntimeDefinition) []reconcile.Request,
) handler.EventHandler {
	enqueueAll := func(ctx context.Context, q workqueue.TypedRateLimitingInterface[reconcile.Request], defs ...*configsv1alpha1.RuntimeDefinition) {
		for _, req := range enqueue(ctx, defs...) {
			q.Add(req)
		}
	}

	return handler.Funcs{
		CreateFunc: func(ctx context.Context, e event.CreateEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
			def, _ := e.Object.(*configsv1alpha1.RuntimeDefinition)
			enqueueAll(ctx, q, def)
		},
		UpdateFunc: func(ctx context.Context, e event.UpdateEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
			oldDef, _ := e.ObjectOld.(*configsv1alpha1.RuntimeDefinition)
			newDef, _ := e.ObjectNew.(*configsv1alpha1.RuntimeDefinition)
			enqueueAll(ctx, q, oldDef, newDef)
		},
		DeleteFunc: func(ctx context.Context, e event.DeleteEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
			def, _ := e.Object.(*configsv1alpha1.RuntimeDefinition)
			enqueueAll(ctx, q, def)
		},
		GenericFunc: func(ctx context.Context, e event.GenericEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
			def, _ := e.Object.(*configsv1alpha1.RuntimeDefinition)
			enqueueAll(ctx, q, def)
		},
	}
}
