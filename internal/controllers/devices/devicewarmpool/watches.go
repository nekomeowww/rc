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

package devicewarmpoolctrl

import (
	"context"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// definitionRefIndex finds the DeviceWarmPools that reference a
// DeviceDefinition.
var definitionRefIndex = reconcilex.FieldIndex[*devicesv1alpha1.DeviceWarmPool]{
	Field: "spec.definitionRef.name",
	Extract: func(pool *devicesv1alpha1.DeviceWarmPool) []string {
		if pool.Spec.DefinitionRef.Name == "" {
			return nil
		}

		return []string{pool.Spec.DefinitionRef.Name}
	},
}

// conflictedPoolsMapper enqueues the DeviceWarmPools in the namespace of a
// ResourceClaimTemplate that report it unavailable, when the template is not
// controlled by a DeviceWarmPool. The Owns handler enqueues only the
// controller owner, so without this watch the deletion or release of a
// conflicting template would wake its owner and never the waiting pool.
func conflictedPoolsMapper(reader client.Reader) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []ctrl.Request {
		if owner := metav1.GetControllerOf(obj); owner != nil &&
			owner.Kind == "DeviceWarmPool" &&
			owner.APIVersion == devicesv1alpha1.GroupVersion.String() {
			return nil
		}

		var list devicesv1alpha1.DeviceWarmPoolList

		err := reader.List(ctx, &list, client.InNamespace(obj.GetNamespace()))
		if err != nil {
			log.FromContext(ctx).Error(err, "Could not list DeviceWarmPools for a conflicting ResourceClaimTemplate", "name", obj.GetName())
			return nil
		}

		var requests []ctrl.Request

		for i := range list.Items {
			pool := &list.Items[i]
			if c := meta.FindStatusCondition(pool.Status.Conditions, devicesv1alpha1.DeviceWarmPoolConditionReplicasReady); c != nil && c.Reason == reasonGPUTemplate {
				requests = append(requests, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pool)})
			}
		}

		return requests
	}
}
