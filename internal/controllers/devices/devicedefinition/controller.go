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

// Package devicedefinitionctrl reconciles cluster-scoped DeviceDefinitions:
// it validates each one and reports the result as Accepted, from which Ready
// is derived.
package devicedefinitionctrl

import (
	"context"
	"fmt"
	"sync"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const reasonValid = "Valid"

// pass is the state one reconcile pass shares between phases.
type pass struct {
	*reconcilex.Pass[*devicesv1alpha1.DeviceDefinition]
}

// controller is the DeviceDefinition condition set and phase table.
var controller = reconcilex.NewController[*devicesv1alpha1.DeviceDefinition, *pass](
	&reconcilex.ConditionSet{
		Ready:       devicesv1alpha1.DeviceConditionReady,
		ReadyReason: reasonValid,
		Types: []*reconcilex.ConditionType{
			{Name: devicesv1alpha1.DeviceDefinitionConditionAccepted, CountsTowardReady: true},
		},
	},
	func(def *devicesv1alpha1.DeviceDefinition) *[]metav1.Condition {
		return &def.Status.Conditions
	},
	func(p *reconcilex.Pass[*devicesv1alpha1.DeviceDefinition]) (*pass, error) {
		return &pass{Pass: p}, nil
	},
	[]*reconcilex.Phase[*pass]{
		// spec_validation.go: validates the spec. Owns no status field besides the
		// condition.
		{Owns: devicesv1alpha1.DeviceDefinitionConditionAccepted, Handler: reconcilex.ObserveFunc[*pass](observeAccepted)},
	},
	reconcilex.WithObservedGeneration(func(def *devicesv1alpha1.DeviceDefinition) *int64 {
		return &def.Status.ObservedGeneration
	}),
)

// DeviceDefinitionReconciler validates cluster-scoped DeviceDefinitions. It
// adds no finalizer: Devices keep running Pods when their definition is
// deleted.
type DeviceDefinitionReconciler struct {
	client.Client

	Scheme   *runtime.Scheme
	Recorder events.EventRecorder

	once       sync.Once
	reconciler *reconcilex.Reconciler[*devicesv1alpha1.DeviceDefinition]
	buildErr   error
	// hooks adds the reconcilex hooks the manager carries. SetupWithManager
	// sets it before the first build.
	hooks reconcilex.Option
}

// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicedefinitions,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicedefinitions/status,verbs=get;update;patch

// Reconcile validates one DeviceDefinition.
func (r *DeviceDefinitionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	rec, err := r.build()
	if err != nil {
		return ctrl.Result{}, err
	}

	return rec.Reconcile(ctx, req)
}

// SetupWithManager builds the phase table, failing on a bad table, and
// registers the controller.
func (r *DeviceDefinitionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.hooks = reconcilex.WithManagerHooks(mgr)

	_, err := r.build()
	if err != nil {
		return err
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&devicesv1alpha1.DeviceDefinition{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Named("devicedefinition").
		Complete(r)
}

// build creates the reconcilex.Reconciler once, so its expectations and
// stale-read guard live as long as the controller. SetupWithManager calls it
// first; tests that call Reconcile directly build it on the first pass.
func (r *DeviceDefinitionReconciler) build() (*reconcilex.Reconciler[*devicesv1alpha1.DeviceDefinition], error) {
	r.once.Do(func() {
		kube := reconcilex.NewKube(r.Client, reconcilex.WithScheme(r.Scheme))

		r.reconciler, r.buildErr = reconcilex.New("devicedefinition", kube, controller, reconcilex.WithEventRecorder(r.Recorder), r.hooks)
		if r.buildErr != nil {
			r.buildErr = fmt.Errorf("build DeviceDefinition controller: %w", r.buildErr)
		}
	})

	return r.reconciler, r.buildErr
}
