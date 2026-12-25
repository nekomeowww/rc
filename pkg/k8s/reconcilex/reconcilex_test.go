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

package reconcilex_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	testNamespace       = "default"
	testDemoName        = "demo"
	testMissingName     = "missing"
	testFinalizer       = "example.io/finalizer"
	testPodsResource    = "pods"
	testFirstController = "first"
)

func TestRegisterAll(t *testing.T) {
	t.Parallel()

	t.Run("skips nil setup entries and runs remaining registrations in order", func(t *testing.T) {
		t.Parallel()

		var order []string

		err := reconcilex.RegisterAll(
			nil,
			reconcilex.Registration{
				Name:  "skipped",
				Setup: nil,
			},
			reconcilex.Registration{
				Name: testFirstController,
				Setup: func(_ ctrl.Manager) error {
					order = append(order, testFirstController)
					return nil
				},
			},
			reconcilex.Registration{
				Name: "second",
				Setup: func(_ ctrl.Manager) error {
					order = append(order, "second")
					return nil
				},
			},
		)
		require.NoError(t, err)
		assert.Equal(t, []string{testFirstController, "second"}, order)
	})

	t.Run("wraps setup error with controller name and stops", func(t *testing.T) {
		t.Parallel()

		setupErr := errors.New("webhook conflict")

		var thirdCalled bool

		err := reconcilex.RegisterAll(
			nil,
			reconcilex.Registration{
				Name: testFirstController,
				Setup: func(_ ctrl.Manager) error {
					return nil
				},
			},
			reconcilex.Registration{
				Name: "broken",
				Setup: func(_ ctrl.Manager) error {
					return setupErr
				},
			},
			reconcilex.Registration{
				Name: "third",
				Setup: func(_ ctrl.Manager) error {
					thirdCalled = true
					return nil
				},
			},
		)
		require.ErrorIs(t, err, setupErr)
		assert.Contains(t, err.Error(), "setup broken controller")
		assert.False(t, thirdCalled)
	})
}

func TestRegisterIfAndHasGVK(t *testing.T) {
	t.Parallel()

	t.Run("skips a disabled entry", func(t *testing.T) {
		t.Parallel()

		var calls []string

		err := reconcilex.RegisterAll(
			nil,
			reconcilex.RegisterIf(false, "disabled", func(ctrl.Manager) error {
				calls = append(calls, "disabled")
				return nil
			}),
			reconcilex.RegisterIf(true, "enabled", func(ctrl.Manager) error {
				calls = append(calls, "enabled")
				return nil
			}),
		)
		require.NoError(t, err)
		assert.Equal(t, []string{"enabled"}, calls)
	})

	t.Run("reports whether the RESTMapper knows a kind", func(t *testing.T) {
		t.Parallel()

		mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{corev1.SchemeGroupVersion})
		mapper.Add(corev1.SchemeGroupVersion.WithKind("Pod"), meta.RESTScopeNamespace)

		mgr := &stubManager{mapper: mapper}

		assert.False(t, reconcilex.HasGVK(nil, corev1.SchemeGroupVersion.WithKind("Pod")))
		assert.True(t, reconcilex.HasGVK(mgr, corev1.SchemeGroupVersion.WithKind("Pod")))
		assert.False(t, reconcilex.HasGVK(mgr, schema.GroupVersionKind{
			Group:   "resource.k8s.io",
			Version: "v1",
			Kind:    "ResourceClaimTemplate",
		}))
	})
}
