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

// Package workspacetest provides lean shared test builders for Workspace
// controller and domain tests.
package workspacetest

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
)

// DefaultRunnerImage is the placeholder runner image preloaded into test
// managerconfig.Store instances unless overridden by a mutator.
const DefaultRunnerImage = "ghcr.io/example/rc/runner:test"

// NewScheme returns a runtime.Scheme with standard Kubernetes built-in APIs
// and all rc v1alpha1 APIs registered.
func NewScheme(tb testing.TB) *runtime.Scheme {
	tb.Helper()

	return k8stest.NewScheme(tb)
}

func buildManagerConfigStore(mutate ...func(*managerconfig.ManagerConfig)) (*managerconfig.Store, error) {
	overlay := managerconfig.ManagerConfig{
		Runtime: managerconfig.RuntimeConfig{
			RunnerImage: DefaultRunnerImage,
			// The Helm chart turns hot mounts on together with rc-node, its
			// default, so tests run that way unless a mutation turns them off.
			HotMounts: new(true),
		},
	}

	for _, fn := range mutate {
		if fn != nil {
			fn(&overlay)
		}
	}

	return managerconfig.NewStore(overlay, nil, "")
}

// NewManagerConfigStore constructs a test managerconfig.Store preloaded with
// DefaultRunnerImage and any optional overlay mutations, failing tb on error.
func NewManagerConfigStore(tb testing.TB, mutate ...func(*managerconfig.ManagerConfig)) *managerconfig.Store {
	tb.Helper()

	store, err := buildManagerConfigStore(mutate...)
	require.NoError(tb, err)

	return store
}

// MustManagerConfigStore constructs a test managerconfig.Store preloaded with
// DefaultRunnerImage and any optional overlay mutations, panicking on error.
func MustManagerConfigStore(mutate ...func(*managerconfig.ManagerConfig)) *managerconfig.Store {
	store, err := buildManagerConfigStore(mutate...)
	if err != nil {
		panic(fmt.Sprintf("workspacetest: build manager config store: %v", err))
	}

	return store
}
