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

// Package reconcilex runs controller-runtime reconcilers as a table of
// phases that own conditions, free of project-specific CRD coupling.
//
// A controller declares a ConditionSet and a Controller phase table, and New
// turns it into a Reconciler. Each pass reads from the cache, runs every
// phase's Observe step, runs an Act step only when the conditions it needs
// are healthy, derives Ready, and writes status once at the end. Pass gives
// phases typed Kubernetes access that reads the controller's own writes.
// See the package example and README.md.
package reconcilex

import (
	"fmt"

	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
)

// Registration describes a named controller that can register itself with a Manager.
type Registration struct {
	Name  string
	Setup func(mgr ctrl.Manager) error
}

// RegisterIf returns a Registration when enabled is true, or a zero
// Registration (skipped by RegisterAll) when enabled is false.
func RegisterIf(enabled bool, name string, setup func(ctrl.Manager) error) Registration {
	if !enabled {
		return Registration{}
	}

	return Registration{
		Name:  name,
		Setup: setup,
	}
}

// RegisterAll registers each non-nil controller entry in order and returns the
// first setup error wrapped with the controller name.
func RegisterAll(mgr ctrl.Manager, entries ...Registration) error {
	for _, entry := range entries {
		if entry.Setup == nil {
			continue
		}

		err := entry.Setup(mgr)
		if err != nil {
			return fmt.Errorf("setup %s controller: %w", entry.Name, err)
		}
	}

	return nil
}

// HasGVK reports whether mgr's RESTMapper recognizes gvk.
func HasGVK(mgr ctrl.Manager, gvk schema.GroupVersionKind) bool {
	if mgr == nil || mgr.GetRESTMapper() == nil {
		return false
	}

	_, err := mgr.GetRESTMapper().RESTMapping(gvk.GroupKind(), gvk.Version)

	return err == nil
}
