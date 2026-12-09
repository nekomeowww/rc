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
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	clioutput "github.com/nekomeowww/rc/pkg/output"
)

const (
	testPyRevision3EnvSpec = "schemaVersion: envspec/v1\nuserSpace:\n  toolManager: pixi\n"
	testRunnerImage        = "registry.example.com/runner:latest"
	testPyRevision2        = "py-rev-2"
	testHookName           = "greet"
	testUbuntuEnvironment  = "ubuntu-dev"
)

var testCreated = time.Date(2026, time.December, 1, 8, 0, 0, 0, time.UTC)

// newInspectFixture returns a Prefix environment py whose current revision 3
// was committed while its latest build failed, a Home environment
// ubuntu-dev that never built, the ConfigMaps of py's revisions, and three
// Workspaces: two pin py's revision 2 and one its revision 3.
func newInspectFixture() []client.Object {
	py := &workspacesv1alpha1.WorkspaceEnvironment{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "py",
			Namespace:         testNamespace,
			CreationTimestamp: metav1.NewTime(testCreated),
		},
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			OS:    corev1.Linux,
			Image: testRunnerImage,
			Scope: workspacesv1alpha1.EnvironmentScopePrefix,
			EnvSpec: &workspacesv1alpha1.EnvironmentEnvSpecSource{
				ConfigMapRef: corev1.ConfigMapKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: "py" + envSpecConfigMapSuffix,
					},
					Key: workspacesv1alpha1.EnvironmentEnvSpecKey,
				},
			},
			Storage: workspacesv1alpha1.PersistentStorageSpec{
				StorageClassName: "csi-example",
				Size:             resource.MustParse("20Gi"),
			},
		},
		Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
			CurrentRevision:        3,
			CurrentImage:           testRunnerImage,
			CurrentVolumeClaimName: "environment-py-current-3",
			Revisions: []workspacesv1alpha1.EnvironmentRevision{
				{
					Revision: 3,
					EnvSpecRef: &workspacesv1alpha1.LocalReference{
						Name: "py-rev-3",
					},
					EnvSpecDigest:   "sha256:3333333333333333333333333333333333333333333333333333333333333333",
					VolumeClaimName: "environment-py-current-3",
					Image:           "registry.example.com/envs/py@sha256:abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789",
				},
				{
					Revision: 2,
					EnvSpecRef: &workspacesv1alpha1.LocalReference{
						Name: testPyRevision2,
					},
					EnvSpecDigest:   "sha256:2222222222222222222222222222222222222222222222222222222222222222",
					VolumeClaimName: "environment-py-current-2",
				},
			},
			Activation: &workspacesv1alpha1.EnvironmentActivation{
				Env: []workspacesv1alpha1.EnvironmentVariable{
					{
						Name:  "CONDA_PREFIX",
						Value: "/opt/rc/envs/py/.pixi/envs/default",
					},
				},
				PathPrepend: []string{
					"/opt/rc/envs/py/.pixi/envs/default/bin",
				},
				ShellHooks: []workspacesv1alpha1.EnvironmentActivationShellHook{
					{
						Name:   testHookName,
						Script: "echo hello\n",
					},
				},
			},
			Build: &workspacesv1alpha1.EnvironmentBuildStatus{
				Phase:         workspacesv1alpha1.EnvironmentBuildPhaseFailed,
				PodName:       "py-build-4",
				EnvSpecDigest: "sha256:4444444444444444444444444444444444444444444444444444444444444444",
				Steps: []workspacesv1alpha1.EnvironmentBuildStep{
					{
						Name:   "toolchain",
						Status: workspacesv1alpha1.EnvironmentBuildStepStatusCached,
					},
					{
						Name:   "install-python",
						Status: workspacesv1alpha1.EnvironmentBuildStepStatusFailed,
					},
				},
				FailedStep: "install-python",
			},
			Conditions: []metav1.Condition{
				{
					Type:   workspacesv1alpha1.WorkspaceEnvironmentConditionReady,
					Status: metav1.ConditionTrue,
					Reason: "EnvironmentReady",
				},
				{
					Type:    workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt,
					Status:  metav1.ConditionFalse,
					Reason:  "BuildFailed",
					Message: "step install-python exited 1",
				},
			},
		},
	}
	ubuntu := &workspacesv1alpha1.WorkspaceEnvironment{
		ObjectMeta: metav1.ObjectMeta{
			Name:              testUbuntuEnvironment,
			Namespace:         testNamespace,
			CreationTimestamp: metav1.NewTime(testCreated.Add(36 * time.Hour)),
		},
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			Image: testRunnerImage,
			EnvSpec: &workspacesv1alpha1.EnvironmentEnvSpecSource{
				ConfigMapRef: corev1.ConfigMapKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: testUbuntuEnvironment + envSpecConfigMapSuffix,
					},
					Key: workspacesv1alpha1.EnvironmentEnvSpecKey,
				},
			},
		},
		Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
			CurrentRevision: 1,
			Build: &workspacesv1alpha1.EnvironmentBuildStatus{
				Phase: workspacesv1alpha1.EnvironmentBuildPhaseRunning,
			},
			Revisions: []workspacesv1alpha1.EnvironmentRevision{
				{
					Revision:        1,
					VolumeClaimName: "environment-ubuntu-dev-current-1",
				},
			},
			Conditions: []metav1.Condition{
				{
					Type:    workspacesv1alpha1.WorkspaceEnvironmentConditionReady,
					Status:  metav1.ConditionFalse,
					Reason:  "AwaitingBuild",
					Message: "The first revision of the EnvSpec is being built; the current revision is the blank one",
				},
				{
					Type:   workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt,
					Status: metav1.ConditionFalse,
					Reason: "Building",
				},
			},
		},
	}
	revision3 := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "py-rev-3",
			Namespace: testNamespace,
		},
		Data: map[string]string{
			workspacesv1alpha1.EnvironmentEnvSpecKey: testPyRevision3EnvSpec,
		},
	}
	revision2 := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      testPyRevision2,
			Namespace: testNamespace,
		},
		Data: map[string]string{
			workspacesv1alpha1.EnvironmentEnvSpecKey: "schemaVersion: envspec/v1\n",
		},
	}
	pinning := func(name string, revision int64) *workspacesv1alpha1.Workspace {
		return &workspacesv1alpha1.Workspace{
			ObjectMeta: metav1.ObjectMeta{
				Name:      name,
				Namespace: testNamespace,
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				Environments: []workspacesv1alpha1.PinnedEnvironment{
					{
						Name:     testUbuntuEnvironment,
						Revision: 1,
					},
					{
						Name:     "py",
						Revision: revision,
					},
				},
			},
		}
	}

	return []client.Object{
		py,
		ubuntu,
		revision3,
		revision2,
		pinning("dev-a", 2),
		pinning("dev-b", 2),
		pinning("dev-c", 3),
	}
}

func newInspectClient(t *testing.T) client.Client {
	t.Helper()

	return fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(newInspectFixture()...).Build()
}

func assertGolden(t *testing.T, name string, actual []byte) {
	t.Helper()

	golden := filepath.Join("testdata", name)
	if *updateGolden {
		require.NoError(t, os.WriteFile(golden, actual, 0o644))
	}

	want, err := os.ReadFile(golden)
	require.NoError(t, err)
	assert.Equal(t, string(want), string(actual))
}

func TestEnvironmentListTable(t *testing.T) {
	t.Parallel()

	kube := newInspectClient(t)
	list := new(workspacesv1alpha1.WorkspaceEnvironmentList)
	require.NoError(t, kube.List(context.Background(), list))

	output := new(bytes.Buffer)

	table := environmentListTable(list.Items, testCreated.Add(72*time.Hour))
	require.NoError(t, (&clioutput.Options{}).PrintList(output, list, kube.Scheme(), table))

	assertGolden(t, "list.golden", output.Bytes())
}

func TestListEnvironmentsPrintsStructuredOutput(t *testing.T) {
	t.Parallel()

	output := new(bytes.Buffer)

	require.NoError(t, listEnvironments(context.Background(), output, newInspectClient(t), testNamespace, clioutput.Options{Format: clioutput.FormatJSON}))

	list := new(workspacesv1alpha1.WorkspaceEnvironmentList)
	require.NoError(t, json.Unmarshal(output.Bytes(), list))
	require.Len(t, list.Items, 2)
	assert.Equal(t, "py", list.Items[0].Name)
	assert.Equal(t, testUbuntuEnvironment, list.Items[1].Name)
}

func TestWriteEnvironment(t *testing.T) {
	t.Parallel()

	t.Run("details, revisions, and the pinned Workspaces hint", func(t *testing.T) {
		t.Parallel()

		output := new(bytes.Buffer)

		require.NoError(t, writeEnvironment(context.Background(), output, newInspectClient(t), client.ObjectKey{Name: "py", Namespace: testNamespace}, clioutput.Options{}))

		assertGolden(t, "get.golden", output.Bytes())
	})

	t.Run("a blank revision awaiting its first build, without a hint", func(t *testing.T) {
		t.Parallel()

		output := new(bytes.Buffer)

		require.NoError(t, writeEnvironment(context.Background(), output, newInspectClient(t), client.ObjectKey{Name: testUbuntuEnvironment, Namespace: testNamespace}, clioutput.Options{}))

		assertGolden(t, "get-awaiting-build.golden", output.Bytes())
		assert.NotContains(t, output.String(), "pin an older revision")
	})

	t.Run("structured output is the object alone", func(t *testing.T) {
		t.Parallel()

		output := new(bytes.Buffer)

		require.NoError(t, writeEnvironment(context.Background(), output, newInspectClient(t), client.ObjectKey{Name: "py", Namespace: testNamespace}, clioutput.Options{Format: clioutput.FormatJSON}))

		environment := new(workspacesv1alpha1.WorkspaceEnvironment)
		require.NoError(t, json.Unmarshal(output.Bytes(), environment))
		assert.Equal(t, int64(3), environment.Status.CurrentRevision)
	})
}

func TestWriteRevisionEnvSpec(t *testing.T) {
	t.Parallel()

	key := client.ObjectKey{Name: "py", Namespace: testNamespace}

	t.Run("the current revision by default", func(t *testing.T) {
		t.Parallel()

		output := new(bytes.Buffer)

		require.NoError(t, writeRevisionEnvSpec(context.Background(), output, newInspectClient(t), key, 0))

		assert.Equal(t, testPyRevision3EnvSpec, output.String())
	})

	t.Run("an older revision", func(t *testing.T) {
		t.Parallel()

		output := new(bytes.Buffer)

		require.NoError(t, writeRevisionEnvSpec(context.Background(), output, newInspectClient(t), key, 2))

		assert.Equal(t, "schemaVersion: envspec/v1\n", output.String())
	})

	t.Run("names the revisions there are when one is missing", func(t *testing.T) {
		t.Parallel()

		err := writeRevisionEnvSpec(context.Background(), new(bytes.Buffer), newInspectClient(t), key, 1)

		require.ErrorContains(t, err, "revision 1")
		assert.ErrorContains(t, err, "3, 2")
	})

	t.Run("fails when the revision stores no EnvSpec", func(t *testing.T) {
		t.Parallel()

		err := writeRevisionEnvSpec(context.Background(), new(bytes.Buffer), newInspectClient(t), client.ObjectKey{Name: testUbuntuEnvironment, Namespace: testNamespace}, 0)

		require.ErrorContains(t, err, "stores no EnvSpec")
	})
}
