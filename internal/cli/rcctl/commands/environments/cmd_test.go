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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/cli/rcctl/kubeconfig"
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
