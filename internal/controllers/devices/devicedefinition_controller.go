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

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation/field"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
)

// DeviceDefinitionReconciler validates cluster-scoped DeviceDefinition resources
// and publishes readiness conditions without adding a blocking finalizer.
type DeviceDefinitionReconciler struct {
	client.Client

	Scheme *runtime.Scheme
}

// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicedefinitions,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicedefinitions/status,verbs=get;update;patch

// Reconcile validates a DeviceDefinition and updates its Ready status condition.
func (r *DeviceDefinitionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var def devicesv1alpha1.DeviceDefinition

	err := r.Get(ctx, req.NamespacedName, &def)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}

		return ctrl.Result{}, fmt.Errorf("get DeviceDefinition %s: %w", req.Name, err)
	}

	errs := validateDeviceDefinitionSpec(&def.Spec)

	status := metav1.ConditionTrue
	reason := "Valid"
	message := "DeviceDefinition is valid"

	if len(errs) > 0 {
		status = metav1.ConditionFalse
		reason = "InvalidDriverConfig"
		message = errs.ToAggregate().Error()
	}

	def.Status.ObservedGeneration = def.Generation
	conditions.Set(&def.Status.Conditions, def.Generation, devicesv1alpha1.DeviceConditionReady, status, reason, message)

	err = r.Status().Update(ctx, &def)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("update DeviceDefinition status %s: %w", def.Name, err)
	}

	logger.Info("Reconciled DeviceDefinition", "name", def.Name, "driverKind", def.Spec.Driver.Kind(), "ready", status == metav1.ConditionTrue)

	return ctrl.Result{}, nil
}

// SetupWithManager registers the DeviceDefinitionReconciler with the manager.
func (r *DeviceDefinitionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&devicesv1alpha1.DeviceDefinition{}).
		Named("devicedefinition").
		Complete(r)
}

func validateDeviceDefinitionSpec(spec *devicesv1alpha1.DeviceDefinitionSpec) field.ErrorList {
	errs := make(field.ErrorList, 0, len(spec.Assets)+len(spec.Endpoints)+1)

	specPath := field.NewPath("spec")
	errs = append(errs, spec.Driver.ValidateRequired(specPath.Child("driver"))...)
	errs = append(errs, devicedef.ValidateAssets(specPath.Child("assets"), spec.Assets)...)
	errs = append(errs, devicedef.ValidateEndpoints(specPath.Child("endpoints"), spec.Endpoints)...)

	return errs
}
