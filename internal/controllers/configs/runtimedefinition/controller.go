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

// Package runtimedefinitionctrl validates RuntimeDefinitions and reports the
// result as their Accepted condition. Only a definition with Accepted=True at
// its current generation is a candidate for the workloads it selects (ADR
// 0016).
package runtimedefinitionctrl

import (
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// Name is the controller name.
const Name = "configs-runtimedefinition"

// +kubebuilder:rbac:groups=configs.rc.ayaka.io,resources=runtimedefinitions,verbs=get;list;watch
// +kubebuilder:rbac:groups=configs.rc.ayaka.io,resources=runtimedefinitions/status,verbs=get;update;patch

// conditions is the condition vocabulary of a RuntimeDefinition. Ready
// mirrors Accepted.
var conditions = &reconcilex.ConditionSet{
	Ready:       configsv1alpha1.RuntimeDefinitionConditionReady,
	ReadyReason: configsv1alpha1.RuntimeDefinitionReasonAccepted,
	Types: []*reconcilex.ConditionType{
		{Name: configsv1alpha1.RuntimeDefinitionConditionAccepted, CountsTowardReady: true},
	},
}

type pass = reconcilex.Pass[*configsv1alpha1.RuntimeDefinition]

// New returns the RuntimeDefinition Reconciler. It reads only the cache, so
// kube needs no live reader.
func New(kube *reconcilex.Kube, opts ...reconcilex.Option) (*reconcilex.Reconciler[*configsv1alpha1.RuntimeDefinition], error) {
	return reconcilex.New(Name, kube, reconcilex.NewController[*configsv1alpha1.RuntimeDefinition, *pass](
		conditions,
		func(def *configsv1alpha1.RuntimeDefinition) *[]metav1.Condition {
			return &def.Status.Conditions
		},
		func(p *pass) (*pass, error) { return p, nil },
		[]*reconcilex.Phase[*pass]{
			// spec_validation.go: validates the definition. Owns Accepted.
			{Owns: configsv1alpha1.RuntimeDefinitionConditionAccepted, Handler: reconcilex.ObserveFunc[*pass](observeAccepted)},
		},
	), opts...)
}

// SetupWithManager registers the RuntimeDefinition controller with mgr.
//
// The controller watches every RuntimeDefinition without a generation
// filter. The informer's initial list therefore re-validates every
// definition each time the manager starts, which catches a definition that a
// change to the manager's CEL environment made invalid without an edit. A
// status write that disagrees with the spec is corrected the same way.
func SetupWithManager(mgr ctrl.Manager) error {
	r, err := New(reconcilex.NewKube(mgr.GetClient(), reconcilex.WithScheme(mgr.GetScheme())), reconcilex.WithManagerHooks(mgr))
	if err != nil {
		return err
	}

	err = ctrl.NewControllerManagedBy(mgr).
		For(&configsv1alpha1.RuntimeDefinition{}).
		Named(Name).
		Complete(r)
	if err != nil {
		return fmt.Errorf("set up %s controller: %w", Name, err)
	}

	return nil
}
