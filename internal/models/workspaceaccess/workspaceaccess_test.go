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

package workspaceaccess_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/nekomeowww/rc/internal/models/workspaceaccess"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const testNamespace = "team-a"

func newTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()

	s := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(s))
	require.NoError(t, rbacv1.AddToScheme(s))

	return s
}

func TestUpsert(t *testing.T) {
	t.Parallel()

	t.Run("creates SA, Role, and RoleBinding and emits zero writes on steady-state repeat", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)

		var applies int

		base := fake.NewClientBuilder().WithScheme(scheme).Build()
		cl := interceptor.NewClient(base, interceptor.Funcs{
			Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
				applies++
				return c.Apply(ctx, obj, opts...)
			},
		})
		s := reconcilex.NewSession(context.Background(), reconcilex.NewKube(cl, reconcilex.WithScheme(scheme)))

		require.NoError(t, workspaceaccess.Upsert(s, testNamespace))
		assert.Equal(t, 3, applies)

		key := client.ObjectKey{Namespace: testNamespace, Name: workspaceaccess.ServiceAccountName}
		require.NoError(t, base.Get(context.Background(), key, new(corev1.ServiceAccount)))

		role := new(rbacv1.Role)
		require.NoError(t, base.Get(context.Background(), key, role))
		assert.Equal(t, workspaceaccess.RoleRules(), role.Rules)

		binding := new(rbacv1.RoleBinding)
		require.NoError(t, base.Get(context.Background(), key, binding))
		assert.Equal(t, workspaceaccess.ServiceAccountName, binding.RoleRef.Name)

		applies = 0

		require.NoError(t, workspaceaccess.Upsert(s, testNamespace))
		assert.Zero(t, applies, "converged access objects must not be rewritten")
	})

	t.Run("repairs drifted Role rules without touching converged SA or RoleBinding", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)
		base := fake.NewClientBuilder().WithScheme(scheme).Build()
		s := reconcilex.NewSession(context.Background(), reconcilex.NewKube(base, reconcilex.WithScheme(scheme)))

		require.NoError(t, workspaceaccess.Upsert(s, testNamespace))

		key := client.ObjectKey{Namespace: testNamespace, Name: workspaceaccess.ServiceAccountName}
		role := new(rbacv1.Role)
		require.NoError(t, base.Get(context.Background(), key, role))
		role.Rules = []rbacv1.PolicyRule{{Resources: []string{"wrong"}, Verbs: []string{"get"}}}
		require.NoError(t, base.Update(context.Background(), role))

		var applies int

		cl := interceptor.NewClient(base, interceptor.Funcs{
			Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
				applies++
				return c.Apply(ctx, obj, opts...)
			},
		})
		s2 := reconcilex.NewSession(context.Background(), reconcilex.NewKube(cl, reconcilex.WithScheme(scheme)))

		require.NoError(t, workspaceaccess.Upsert(s2, testNamespace))
		assert.Equal(t, 1, applies, "only the drifted Role should be re-applied")

		require.NoError(t, base.Get(context.Background(), key, role))
		assert.Equal(t, workspaceaccess.RoleRules(), role.Rules)
	})
}
