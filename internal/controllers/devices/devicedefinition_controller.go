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
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
)

// DeviceDefinitionReconciler validates cluster-scoped DeviceDefinition catalog entries.
type DeviceDefinitionReconciler struct {
	client.Client

	Scheme  *runtime.Scheme
	Drivers *DriverRegistry
}

// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicedefinitions,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicedefinitions/status,verbs=get;update;patch

func (r *DeviceDefinitionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var def devicesv1alpha1.DeviceDefinition

	err := r.Get(ctx, req.NamespacedName, &def)
	if err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	drivers := r.Drivers
	if drivers == nil {
		drivers = NewDefaultDriverRegistry()
	}

	def.Status.ObservedGeneration = def.Generation

	if _, ok := drivers.Lookup(def.Spec.Driver); !ok {
		conditions.Set(&def.Status.Conditions, def.Generation,
			devicesv1alpha1.DeviceConditionReady, metav1.ConditionFalse, "UnsupportedDriver",
			fmt.Sprintf("Driver %q is not registered in this manager", def.Spec.Driver))
	} else {
		conditions.Set(&def.Status.Conditions, def.Generation,
			devicesv1alpha1.DeviceConditionReady, metav1.ConditionTrue, "Ready",
			fmt.Sprintf("DeviceDefinition %q is valid for %s/%s", def.Name, def.Spec.Platform, def.Spec.Driver))
	}

	err = r.Status().Update(ctx, &def)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("update DeviceDefinition status %q: %w", def.Name, err)
	}

	return ctrl.Result{}, nil
}

// SetupWithManager registers the DeviceDefinitionReconciler with the controller-runtime Manager.
func (r *DeviceDefinitionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	err := ctrl.NewControllerManagedBy(mgr).
		For(&devicesv1alpha1.DeviceDefinition{}).
		Named("devicedefinition").
		Complete(r)
	if err != nil {
		return fmt.Errorf("setup devicedefinition controller: %w", err)
	}

	return nil
}
