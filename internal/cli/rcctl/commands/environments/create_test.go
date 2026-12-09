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

package environments

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/resource"
	kubernetesfake "k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

type createTest struct {
	kube   client.Client
	status *bytes.Buffer
}

func newCreateTest(t *testing.T) *createTest {
	t.Helper()

	return &createTest{
		kube:   fake.NewClientBuilder().WithScheme(newTestScheme(t)).Build(),
		status: new(bytes.Buffer),
	}
}

func (c *createTest) run(options createOptions) (*workspacesv1alpha1.WorkspaceEnvironment, error) {
	clientset := kubernetesfake.NewClientset(
		newTestCSIDriver(),
		newTestStorageClass(testCSIClass, testCSIDriver, true),
		newTestStorageClass(testLocalPathClass, testLocalProvisioner, false),
	)

	return createEnvironment(context.Background(), c.kube, clientset, client.ObjectKey{Name: "py", Namespace: testNamespace}, options, c.status)
}

func defaultCreateOptions() createOptions {
	return createOptions{
		size:  "20Gi",
		scope: string(workspacesv1alpha1.EnvironmentScopeHome),
	}
}

func TestCreateEnvironment(t *testing.T) {
	t.Parallel()

	t.Run("leaves the image to the controller and defaults the clone-capable StorageClass", func(t *testing.T) {
		t.Parallel()

		test := newCreateTest(t)

		environment, err := test.run(defaultCreateOptions())

		require.NoError(t, err)

		created := new(workspacesv1alpha1.WorkspaceEnvironment)
		require.NoError(t, test.kube.Get(context.Background(), client.ObjectKeyFromObject(environment), created))
		assert.Empty(t, created.Spec.Image)
		assert.Equal(t, testCSIClass, created.Spec.Storage.StorageClassName)
		assert.Equal(t, resource.MustParse("20Gi"), created.Spec.Storage.Size)
		assert.Equal(t, workspacesv1alpha1.EnvironmentScopeHome, created.Spec.Scope)
		assert.Contains(t, test.status.String(), "Using StorageClass "+testCSIClass)
		assert.Contains(t, test.status.String(), "workspaceenvironment.workspaces.rc.ayaka.io/py created")
	})

	t.Run("keeps an explicit image and StorageClass", func(t *testing.T) {
		t.Parallel()

		test := newCreateTest(t)
		options := defaultCreateOptions()
		options.image = "registry.example.com/runner:v1"
		options.storageClass = testLocalPathClass

		environment, err := test.run(options)

		require.NoError(t, err)
		assert.Equal(t, "registry.example.com/runner:v1", environment.Spec.Image)
		assert.Equal(t, testLocalPathClass, environment.Spec.Storage.StorageClassName)
		assert.NotContains(t, test.status.String(), "Using")
	})

	t.Run("sets the scope, PATH entries, and shell hooks", func(t *testing.T) {
		t.Parallel()

		test := newCreateTest(t)
		hook := filepath.Join(t.TempDir(), "greet.sh")
		require.NoError(t, os.WriteFile(hook, []byte("echo hello\n"), 0o600))

		options := defaultCreateOptions()
		options.scope = string(workspacesv1alpha1.EnvironmentScopePrefix)
		options.pathPrepend = []string{
			"/opt/rc/envs/py/bin",
			"/opt/rc/envs/py/scripts",
		}
		options.shellHooks = []string{
			"greet=" + hook,
		}

		environment, err := test.run(options)

		require.NoError(t, err)
		assert.Equal(t, workspacesv1alpha1.EnvironmentScopePrefix, environment.Spec.Scope)
		assert.Equal(t, options.pathPrepend, environment.Spec.PathPrepend)
		assert.Equal(t, []workspacesv1alpha1.EnvironmentShellHook{
			{
				Name:   testHookName,
				Script: "echo hello\n",
			},
		}, environment.Spec.ShellHooks)
	})

	for _, scenario := range []struct {
		name   string
		change func(t *testing.T, options *createOptions)
		error  string
	}{
		{
			name: "rejects an unknown scope",
			change: func(_ *testing.T, options *createOptions) {
				options.scope = "Global"
			},
			error: "--scope must be Home or Prefix",
		},
		{
			name: "rejects a hook without a file",
			change: func(_ *testing.T, options *createOptions) {
				options.shellHooks = []string{"greet"}
			},
			error: "--shell-hook",
		},
		{
			name: "rejects an empty hook",
			change: func(t *testing.T, options *createOptions) {
				t.Helper()

				hook := filepath.Join(t.TempDir(), "empty.sh")
				require.NoError(t, os.WriteFile(hook, nil, 0o600))
				options.shellHooks = []string{"empty=" + hook}
			},
			error: "is empty",
		},
		{
			name: "rejects a hook named twice",
			change: func(t *testing.T, options *createOptions) {
				t.Helper()

				hook := filepath.Join(t.TempDir(), "greet.sh")
				require.NoError(t, os.WriteFile(hook, []byte("echo hello\n"), 0o600))
				options.shellHooks = []string{"greet=" + hook, "greet=" + hook}
			},
			error: `shell hook "greet" is given twice`,
		},
		{
			name: "rejects a non-positive size",
			change: func(_ *testing.T, options *createOptions) {
				options.size = "0"
			},
			error: "--size",
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()

			test := newCreateTest(t)
			options := defaultCreateOptions()
			scenario.change(t, &options)

			_, err := test.run(options)

			require.ErrorContains(t, err, scenario.error)

			list := new(workspacesv1alpha1.WorkspaceEnvironmentList)
			require.NoError(t, test.kube.List(context.Background(), list))
			assert.Empty(t, list.Items, "nothing is created")
		})
	}
}
