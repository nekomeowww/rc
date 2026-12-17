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

// Package k8stest provides shared Kubernetes runtime.Scheme and fake client
// fixtures for controller and CLI unit tests.
package k8stest

import (
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

// NewScheme returns a runtime.Scheme with standard Kubernetes built-in APIs
// (core, apps, batch, coordination, networking, rbac, storage, etc.) and all
// rc v1alpha1 APIs registered.
func NewScheme(tb testing.TB) *runtime.Scheme {
	tb.Helper()

	s := runtime.NewScheme()
	require.NoError(tb, clientgoscheme.AddToScheme(s))
	require.NoError(tb, configsv1alpha1.AddToScheme(s))
	require.NoError(tb, devicesv1alpha1.AddToScheme(s))
	require.NoError(tb, repositoriesv1alpha1.AddToScheme(s))
	require.NoError(tb, workspacesv1alpha1.AddToScheme(s))

	return s
}

// NewFakeClientBuilder returns a controller-runtime fake.ClientBuilder
// preconfigured with NewScheme(tb), objs, and status subresources for every rc
// v1alpha1 CRD. Callers that need field indexes or interceptors can chain onto
// the returned builder before calling Build.
func NewFakeClientBuilder(tb testing.TB, objs ...client.Object) *fake.ClientBuilder {
	tb.Helper()

	return fake.NewClientBuilder().
		WithScheme(NewScheme(tb)).
		WithObjects(objs...).
		WithStatusSubresource(
			&configsv1alpha1.AgentCredential{},
			&configsv1alpha1.Credential{},
			&configsv1alpha1.RuntimeDefinition{},
			&devicesv1alpha1.Device{},
			&devicesv1alpha1.DeviceDefinition{},
			&devicesv1alpha1.DeviceWarmPool{},
			&repositoriesv1alpha1.Repository{},
			&repositoriesv1alpha1.RepositoryExec{},
			&repositoriesv1alpha1.RepositorySync{},
			&repositoriesv1alpha1.Worktree{},
			&repositoriesv1alpha1.WorktreeExec{},
			&workspacesv1alpha1.Actor{},
			&workspacesv1alpha1.Workspace{},
			&workspacesv1alpha1.WorkspaceEnvironment{},
			&workspacesv1alpha1.WorkspaceExec{},
		)
}

// NewFakeClient returns a controller-runtime fake client preloaded with
// NewScheme(tb), objs, and status subresources for every rc v1alpha1 CRD.
func NewFakeClient(tb testing.TB, objs ...client.Object) client.WithWatch {
	tb.Helper()

	return NewFakeClientBuilder(tb, objs...).Build()
}
