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

// Package runtimedefinitions provides stateless Kubernetes queries for
// RuntimeDefinition resources.
package runtimedefinitions

import (
	"fmt"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// FindAll lists all RuntimeDefinitions from the informer-backed client cache.
// When the client is nil or RuntimeDefinition is not registered in the scheme
// or cluster RESTMapper, it returns (nil, nil).
func FindAll(session reconcilex.Session) ([]configsv1alpha1.RuntimeDefinition, error) {
	if session == nil || session.Kube() == nil || session.Kube().Client() == nil {
		return nil, nil
	}

	var list configsv1alpha1.RuntimeDefinitionList

	err := session.Kube().Client().List(session, &list)
	if err != nil {
		if runtime.IsNotRegisteredError(err) || meta.IsNoMatchError(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("list RuntimeDefinitions: %w", err)
	}

	return list.Items, nil
}
