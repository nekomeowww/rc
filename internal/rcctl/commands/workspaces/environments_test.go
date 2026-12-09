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

package workspaces

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

const (
	testHomeEnvironment    = "ubuntu-dev"
	testNodeEnvironment    = "node"
	testMissingEnvironment = "missing"
)

func readyEnvironment(name string, scope workspacesv1alpha1.EnvironmentScope, ready bool) *workspacesv1alpha1.WorkspaceEnvironment {
	status := metav1.ConditionTrue
	if !ready {
		status = metav1.ConditionFalse
	}

	return &workspacesv1alpha1.WorkspaceEnvironment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: "default",
		},
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			OS:    corev1.Linux,
			Scope: scope,
		},
		Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
			Conditions: []metav1.Condition{
				{
					Type:   workspacesv1alpha1.WorkspaceEnvironmentConditionReady,
					Status: status,
				},
			},
		},
	}
}

func newEnvironmentsClient(t *testing.T) client.Client {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		readyEnvironment(testHomeEnvironment, workspacesv1alpha1.EnvironmentScopeHome, true),
		readyEnvironment("debian-dev", workspacesv1alpha1.EnvironmentScopeHome, true),
		readyEnvironment("py", workspacesv1alpha1.EnvironmentScopePrefix, true),
		readyEnvironment(testNodeEnvironment, workspacesv1alpha1.EnvironmentScopePrefix, true),
		readyEnvironment("broken", workspacesv1alpha1.EnvironmentScopePrefix, false),
	).Build()
}

func TestResolveEnvironments(t *testing.T) {
	t.Parallel()

	kube := newEnvironmentsClient(t)

	t.Run("lists every environment and marks the default", func(t *testing.T) {
		t.Parallel()

		references, placement, err := resolveEnvironments(context.Background(), kube, "default", []string{"py", testHomeEnvironment, testNodeEnvironment}, "py")
		require.NoError(t, err)

		assert.Equal(t, []workspacesv1alpha1.WorkspaceEnvironmentReference{
			{
				Name:    "py",
				Default: true,
			},
			{
				Name: testHomeEnvironment,
			},
			{
				Name: testNodeEnvironment,
			},
		}, references)
		require.NotNil(t, placement)
		assert.Equal(t, testHomeEnvironment, placement.Name, "take placement from the Home environment")
	})

	t.Run("takes placement from the first Prefix environment without a Home one", func(t *testing.T) {
		t.Parallel()

		_, placement, err := resolveEnvironments(context.Background(), kube, "default", []string{testNodeEnvironment, "py"}, "")
		require.NoError(t, err)

		require.NotNil(t, placement)
		assert.Equal(t, testNodeEnvironment, placement.Name)
	})

	t.Run("returns nothing without environments", func(t *testing.T) {
		t.Parallel()

		references, placement, err := resolveEnvironments(context.Background(), kube, "default", nil, "")
		require.NoError(t, err)

		assert.Nil(t, references)
		assert.Nil(t, placement)
	})

	for _, tt := range []struct {
		name        string
		names       []string
		defaultName string
		wantErr     string
	}{
		{
			name:        "a default that is not listed",
			names:       []string{"py"},
			defaultName: testNodeEnvironment,
			wantErr:     "must be one of --env",
		},
		{
			name:        "a Home default",
			names:       []string{testHomeEnvironment},
			defaultName: testHomeEnvironment,
			wantErr:     "is a Home environment",
		},
		{
			name: "two Home environments",
			names: []string{
				testHomeEnvironment,
				"debian-dev",
			},
			wantErr: "both Home environments",
		},
		{
			name: "an environment given twice",
			names: []string{
				"py",
				"py",
			},
			wantErr: "given twice",
		},
		{
			name:    "an environment that is not Ready",
			names:   []string{"broken"},
			wantErr: "is not Ready",
		},
		{
			name:    "a missing environment",
			names:   []string{testMissingEnvironment},
			wantErr: "get WorkspaceEnvironment",
		},
	} {
		t.Run("rejects "+tt.name, func(t *testing.T) {
			t.Parallel()

			_, _, err := resolveEnvironments(context.Background(), kube, "default", tt.names, tt.defaultName)

			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}
