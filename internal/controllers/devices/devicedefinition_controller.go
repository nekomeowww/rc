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
	"sync"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// DeviceDefinitionReconciler validates cluster-scoped DeviceDefinition resources
// and publishes readiness conditions without adding a blocking finalizer.
type DeviceDefinitionReconciler struct {
	client.Client

	Scheme   *runtime.Scheme
	Recorder events.EventRecorder

	runnerOnce sync.Once
	runner     *reconcilex.Runner[*devicesv1alpha1.DeviceDefinition]
}

// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicedefinitions,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicedefinitions/status,verbs=get;update;patch

// Reconcile validates a DeviceDefinition and updates its Ready status condition.
func (r *DeviceDefinitionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return r.getRunner().Reconcile(ctx, req)
}

// SetupWithManager registers the DeviceDefinitionReconciler with the manager.
func (r *DeviceDefinitionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&devicesv1alpha1.DeviceDefinition{}).
		Named("devicedefinition").
		Complete(r)
}

func (r *DeviceDefinitionReconciler) getRunner() *reconcilex.Runner[*devicesv1alpha1.DeviceDefinition] {
	r.runnerOnce.Do(func() {
		kube := reconcilex.NewKube(
			r.Client,
			reconcilex.WithScheme(r.Scheme),
		)

		r.runner = reconcilex.NewRunner(
			"devicedefinition",
			kube,
			func() *devicesv1alpha1.DeviceDefinition {
				return new(devicesv1alpha1.DeviceDefinition)
			},
			reconcilex.WithEventRecorder[*devicesv1alpha1.DeviceDefinition](r.Recorder),
			reconcilex.WithSteps(
				reconcilex.StepFunc("validate-definition", r.validateDefinition),
			),
			reconcilex.WithOnConditionError(func(
				scope *reconcilex.Scope[*devicesv1alpha1.DeviceDefinition],
				ce *reconcilex.ConditionError,
			) {
				def := scope.Object()
				def.Status.ObservedGeneration = scope.Generation()
				conditions.Set(
					&def.Status.Conditions,
					scope.Generation(),
					devicesv1alpha1.DeviceConditionReady,
					metav1.ConditionFalse,
					ce.Reason,
					ce.Message,
				)
			}),
		)
	})

	return r.runner
}

func (r *DeviceDefinitionReconciler) validateDefinition(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.DeviceDefinition],
) error {
	logger := log.FromContext(ctx)
	def := scope.Object()
	def.Status.ObservedGeneration = scope.Generation()

	errs := validateDeviceDefinitionSpec(&def.Spec)
	if len(errs) > 0 {
		return reconcilex.PermanentRejection(reasonInvalidDriverConfig, errs.ToAggregate().Error())
	}

	conditions.Set(
		&def.Status.Conditions,
		scope.Generation(),
		devicesv1alpha1.DeviceConditionReady,
		metav1.ConditionTrue,
		"Valid",
		"DeviceDefinition is valid",
	)

	logger.Info("Reconciled DeviceDefinition", "name", def.Name, "driverKind", def.Spec.Driver.Kind(), "ready", true)

	return nil
}

func validateDeviceDefinitionSpec(spec *devicesv1alpha1.DeviceDefinitionSpec) field.ErrorList {
	errs := make(field.ErrorList, 0, len(spec.Assets)+len(spec.Endpoints)+1)

	specPath := field.NewPath("spec")
	errs = append(errs, spec.Driver.ValidateRequired(specPath.Child("driver"))...)
	errs = append(errs, devicedef.ValidateAssets(specPath.Child("assets"), spec.Assets)...)
	errs = append(errs, devicedef.ValidateEndpoints(specPath.Child("endpoints"), spec.Endpoints)...)

	return errs
}
