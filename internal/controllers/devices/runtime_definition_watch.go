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

package devices

import (
	"context"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// runtimeDefinitionWatch enqueues every target of list type L in the
// namespaces a RuntimeDefinition selects. EnqueueRequestsFromMapFunc maps
// both old and new definitions on update, so narrowing a namespace selector
// also invalidates formerly matched targets.
//
// TODO: only the DeviceWarmPool controller uses this. It lists all targets
// per event; a later change replaces it with field indexes, as the Device
// controller does in internal/controllers/devices/device/watches.go.
func runtimeDefinitionWatch[L client.ObjectList](reader client.Client) handler.EventHandler {
	kube := reconcilex.NewKube(reader)

	return handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, obj client.Object) []ctrl.Request {
		def, ok := obj.(*configsv1alpha1.RuntimeDefinition)
		if !ok {
			return nil
		}

		list, err := kube.ListCachedMany[L](ctx)
		if err != nil {
			log.FromContext(ctx).Error(err, "Could not list targets for RuntimeDefinition")
			return nil
		}

		var requests []ctrl.Request

		err = apimeta.EachListItem(list, func(item runtime.Object) error {
			target, ok := item.(client.Object)
			if ok && managerconfig.MatchesAnyGlob(target.GetNamespace(), def.Spec.Match.Namespaces) {
				requests = append(requests, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(target)})
			}

			return nil
		})
		if err != nil {
			log.FromContext(ctx).Error(err, "Could not enumerate targets for RuntimeDefinition")
		}

		return requests
	})
}
