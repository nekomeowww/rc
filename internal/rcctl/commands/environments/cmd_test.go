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
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	kubernetesfake "k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
)

const (
	testNoPassthroughFlag = "no-env-passthrough"
	testExecEnvironment   = "prepared"
	testEnvFlag           = "--env"
)

func TestEnvironmentExecParsesOptionsAfterEnvironmentName(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	command := newExecCommand(new(kubeconfig.Flags))

	name, processCommand, err := parseProcessArgs(command, []string{
		testExecEnvironment, "--" + testNoPassthroughFlag, "--", "sh", "--" + testNoPassthroughFlag,
	})
	requirements.NoError(err, "parse rcctl options until the optional command separator")
	noPassthrough, err := command.Flags().GetBool(testNoPassthroughFlag)
	requirements.NoError(err, "read parsed environment pass-through option")
	assertions.True(noPassthrough, "accept rcctl options after the Environment name")
	assertions.Equal(testExecEnvironment, name)
	assertions.Equal([]string{"sh", "--" + testNoPassthroughFlag}, processCommand, "preserve command arguments after the separator")
}

func TestEnvironmentExecKeepsTheOptionsOfTheCommand(t *testing.T) {
	t.Parallel()

	command := newExecCommand(new(kubeconfig.Flags))

	name, processCommand, err := parseProcessArgs(command, []string{
		testEnvFlag, "A=1", testExecEnvironment, "--cwd", "/home/user/proj", "pixi", "add", testEnvFlag, "gpu", "--no-env-passthrough",
	})

	require.NoError(t, err)
	assert.Equal(t, testExecEnvironment, name)
	assert.Equal(t, []string{"pixi", "add", testEnvFlag, "gpu", "--no-env-passthrough"}, processCommand, "the command's own options are not rcctl's")

	environment, err := command.Flags().GetStringArray("env")
	require.NoError(t, err)
	assert.Equal(t, []string{"A=1"}, environment)

	cwd, err := command.Flags().GetString("cwd")
	require.NoError(t, err)
	assert.Equal(t, "/home/user/proj", cwd)

	noPassthrough, err := command.Flags().GetBool(testNoPassthroughFlag)
	require.NoError(t, err)
	assert.False(t, noPassthrough)
}

func TestDeleteEnvironmentConfirms(t *testing.T) {
	t.Parallel()

	key := client.ObjectKey{Name: "py", Namespace: testNamespace}
	newKube := func(t *testing.T) client.Client {
		t.Helper()

		environment, _ := newTestEnvironment()

		return fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(environment).Build()
	}
	exists := func(kube client.Client) bool {
		return kube.Get(context.Background(), key, new(workspacesv1alpha1.WorkspaceEnvironment)) == nil
	}

	t.Run("refuses without a terminal or --yes", func(t *testing.T) {
		t.Parallel()
		kube := newKube(t)

		err := deleteEnvironment(context.Background(), kube, key, deleteOptions{}, strings.NewReader(""), new(bytes.Buffer))

		require.ErrorContains(t, err, "--yes")
		assert.True(t, exists(kube))
	})

	t.Run("asks on a terminal", func(t *testing.T) {
		t.Parallel()
		kube := newKube(t)
		prompt := new(bytes.Buffer)

		require.NoError(t, deleteEnvironment(context.Background(), kube, key, deleteOptions{interactive: true}, strings.NewReader("n\n"), prompt))
		assert.Contains(t, prompt.String(), "Delete WorkspaceEnvironment py")
		assert.True(t, exists(kube), "no keeps it")

		require.NoError(t, deleteEnvironment(context.Background(), kube, key, deleteOptions{interactive: true}, strings.NewReader("y\n"), prompt))
		assert.False(t, exists(kube))
	})

	t.Run("deletes with --yes", func(t *testing.T) {
		t.Parallel()
		kube := newKube(t)

		require.NoError(t, deleteEnvironment(context.Background(), kube, key, deleteOptions{yes: true}, strings.NewReader(""), new(bytes.Buffer)))
		assert.False(t, exists(kube))
	})
}

func TestEnvironmentCreateRejectsInvalidLabelsBeforeConnecting(t *testing.T) {
	t.Parallel()

	command := newCreateCommand(kubeconfig.NewFlags())
	command.SetArgs([]string{"prepared", "--image", "runner:latest", "--storage-class", "standard", "--label", "rc.ayaka.io/owner=other"})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	err := command.Execute()

	require.ErrorContains(t, err, "reserved for rc", "fail on the label, not on the cluster connection")
}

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
		assert.Nil(t, created.Spec.Storage.VolumeMode)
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

	// ROOT CAUSE:
	//
	// rcctl env create previously lacked --volume-mode, forcing users on Block
	// CSI clusters to hand-edit WorkspaceEnvironment manifests when overriding
	// cluster defaults.
	//
	// env create must accept Filesystem or Block (case-insensitively), leave
	// VolumeMode nil when omitted, and reject invalid values before creation.
	for _, tc := range []struct {
		name  string
		input string
		want  corev1.PersistentVolumeMode
	}{
		{
			name:  "sets Filesystem volumeMode",
			input: "Filesystem",
			want:  corev1.PersistentVolumeFilesystem,
		},
		{
			name:  "sets Block volumeMode",
			input: "Block",
			want:  corev1.PersistentVolumeBlock,
		},
		{
			name:  "normalizes case-insensitive volumeMode",
			input: "block",
			want:  corev1.PersistentVolumeBlock,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			test := newCreateTest(t)
			options := defaultCreateOptions()
			options.volumeMode = tc.input

			environment, err := test.run(options)

			require.NoError(t, err)
			require.NotNil(t, environment.Spec.Storage.VolumeMode)
			assert.Equal(t, tc.want, *environment.Spec.Storage.VolumeMode)
		})
	}

	t.Run("exposes --volume-mode flag on env create command", func(t *testing.T) {
		t.Parallel()

		cmd := newCreateCommand(nil)
		flag := cmd.Flags().Lookup("volume-mode")
		require.NotNil(t, flag)
		assert.Empty(t, flag.DefValue)
	})

	for _, scenario := range []struct {
		name   string
		change func(t *testing.T, options *createOptions)
		error  string
	}{
		{
			name: "rejects an invalid volume-mode",
			change: func(_ *testing.T, options *createOptions) {
				options.volumeMode = "Raw"
			},
			error: "invalid --volume-mode",
		},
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
