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

package runtimedefinitionctrl

import (
	"context"
	"slices"
	"strings"

	"golang.org/x/exp/collection/set"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// NamespaceMapper returns a reconcilex.NewWatchHandler mapper that enqueues
// the objects of list kind L in the namespaces a RuntimeDefinition can
// select. Use it for workloads that record no Resolved Runtime to index,
// such as warm pools. An update passes the old and the new definition, so
// narrowing a selector still wakes the objects it selected.
//
// NOTICE: the namespace selector is the only part of `match` that a cached
// list can filter on; runtimeClasses and `when` are evaluated by the
// resolver. Literal namespaces use the cache's namespace index. A selector
// without namespaces, or with a glob, can select any namespace, so it lists
// all objects of kind L from the cache.
func NamespaceMapper[L any, P reconcilex.ObjectList[L]](reader client.Reader) func(context.Context, ...*configsv1alpha1.RuntimeDefinition) []ctrl.Request {
	return func(ctx context.Context, defs ...*configsv1alpha1.RuntimeDefinition) []ctrl.Request {
		keys := make(set.Set[client.ObjectKey])

		add := func(selects func(namespace string) bool, opts ...client.ListOption) {
			list := P(new(L))

			err := reader.List(ctx, list, opts...)
			if err != nil {
				log.FromContext(ctx).Error(err, "Could not list objects for RuntimeDefinition", "kind", list.GetObjectKind().GroupVersionKind().Kind)
				return
			}

			err = apimeta.EachListItem(list, func(item runtime.Object) error {
				obj, ok := item.(client.Object)
				if ok && selects(obj.GetNamespace()) {
					keys.Insert(client.ObjectKeyFromObject(obj))
				}

				return nil
			})
			if err != nil {
				log.FromContext(ctx).Error(err, "Could not enumerate objects for RuntimeDefinition")
			}
		}

		for _, def := range defs {
			namespaces := def.Spec.Match.Namespaces
			if len(namespaces) > 0 && !slices.ContainsFunc(namespaces, hasGlob) {
				for _, ns := range namespaces {
					add(func(string) bool { return true }, client.InNamespace(ns))
				}

				continue
			}

			add(func(ns string) bool { return managerconfig.MatchesAnyGlob(ns, namespaces) })
		}

		requests := make([]ctrl.Request, 0, len(keys))
		for key := range keys {
			requests = append(requests, ctrl.Request{NamespacedName: key})
		}

		return requests
	}
}

// hasGlob reports whether pattern uses path.Match syntax, including the
// backslash escape, so it cannot be looked up as a literal namespace.
func hasGlob(pattern string) bool {
	return strings.ContainsAny(pattern, `*?[\`)
}
