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
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/fsproposal"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	clioutput "github.com/nekomeowww/rc/pkg/output"
)

var updateGolden = flag.Bool("update", false, "Rewrite the golden files of the review tests")

const testNamespace = "default"

// workedExampleProposal is the proposal for the edit session of the
// environments design's worked example: in Prefix environment py, the
// session set up a pixi project in the prefix and left a note there.
func workedExampleProposal(t *testing.T) *processwire.EnvironmentProposal {
	t.Helper()

	const prefix = "/opt/rc/envs/py"

	files := fstest.MapFS{
		"opt/rc/envs/py/pixi.toml": {
			Data: []byte("[workspace]\nname = \"py\"\nchannels = [\"conda-forge\"]\nplatforms = [\"linux-64\"]\n"),
			Mode: 0o644,
		},
		"opt/rc/envs/py/pixi.lock": {
			Data: []byte("version: 6\n"),
			Mode: 0o644,
		},
		"opt/rc/envs/py/.pixi/envs/default/bin/python": {
			Data: []byte("\x7fELF\x00"),
			Mode: 0o755,
		},
		"opt/rc/envs/py/.pixi/envs/default/lib/libpython3.12.so": {
			Data: []byte("\x7fELF\x00"),
			Mode: 0o755,
		},
		"opt/rc/envs/py/notes.txt": {
			Data: []byte("try torch later\n"),
			Mode: 0o644,
		},
	}
	changes := []fsproposal.Change{
		{Path: prefix + "/pixi.toml", Kind: fsproposal.ChangeKindCreate},
		{Path: prefix + "/pixi.lock", Kind: fsproposal.ChangeKindCreate},
		{Path: prefix + "/.pixi/envs/default/bin/python", Kind: fsproposal.ChangeKindCreate},
		{Path: prefix + "/.pixi/envs/default/lib/libpython3.12.so", Kind: fsproposal.ChangeKindCreate},
		{Path: prefix + "/notes.txt", Kind: fsproposal.ChangeKindCreate},
	}
	current := &envspec.EnvSpec{
		SchemaVersion: envspec.SchemaVersionV1,
		Platform: envspec.PlatformSpec{
			Arch: envspec.ArchAMD64,
		},
		Base: envspec.BaseSpec{
			Image: "registry.example.com/runner:latest",
		},
	}
	proposal, err := fsproposal.ComputeProposal(context.Background(), current, changes, files,
		fsproposal.WithHome("/tmp/rc-env/py"),
		fsproposal.WithPrefix(prefix),
	)
	require.NoError(t, err)

	return &processwire.EnvironmentProposal{
		Spec:         proposal.Spec,
		Entries:      proposal.Entries,
		Declarations: proposal.Declarations,
		Activation: workspacesv1alpha1.EnvironmentActivation{
			Env: []workspacesv1alpha1.EnvironmentVariable{
				{
					Name:  "CONDA_PREFIX",
					Value: prefix + "/.pixi/envs/default",
				},
			},
			PathPrepend: []string{
				prefix + "/.pixi/envs/default/bin",
			},
		},
	}
}

func TestWriteReview(t *testing.T) {
	t.Parallel()

	t.Run("renders the worked example of the environments design", func(t *testing.T) {
		t.Parallel()

		output := new(bytes.Buffer)
		require.NoError(t, writeReview(output, workedExampleProposal(t), workspacesv1alpha1.EnvironmentScopePrefix))

		golden := filepath.Join("testdata", "worked-example.review.golden")
		if *updateGolden {
			require.NoError(t, os.WriteFile(golden, output.Bytes(), 0o644))
		}

		want, err := os.ReadFile(golden)
		require.NoError(t, err)
		assert.Equal(t, string(want), output.String())
	})

	t.Run("marks files, what they declare, and warnings", func(t *testing.T) {
		t.Parallel()

		proposal := &processwire.EnvironmentProposal{
			Entries: []fsproposal.Entry{
				{
					Path:        "~/.config/mise.toml",
					Reason:      fsproposal.ReasonFile,
					Declaration: "tool node 22",
				},
				{
					Path:   "~/.local/bin/tool",
					Reason: fsproposal.ReasonBinaryFile,
				},
				{
					Path:   "~/old.txt",
					Reason: fsproposal.ReasonDeletedFile,
				},
			},
			Declarations: []fsproposal.Declaration{
				{
					Group:   "tool",
					Name:    "node",
					Version: "22",
					Dir:     "/home/user",
					Source:  ".config/mise.toml",
				},
			},
			Warnings: []string{
				"the pixi project in /home/user/proj needs a Prefix environment, which keeps overlays; its files are proposed as files",
			},
		}
		output := new(bytes.Buffer)
		require.NoError(t, writeReview(output, proposal, workspacesv1alpha1.EnvironmentScopeHome))

		assert.Equal(t, strings.Join([]string{
			"  Declared from changed manifests:",
			"  ✓ tool node 22" + strings.Repeat(" ", 28) + "(/home/user/.config/mise.toml)",
			"  Changed files:",
			"  ✓ ~/.config/mise.toml   → kept as file, declares tool node 22",
			"  ✗ ~/.local/bin/tool" + strings.Repeat(" ", 23) + "(binary, only in the snapshot or image)",
			"  ✗ ~/old.txt" + strings.Repeat(" ", 31) + "(deleted, not replayable)",
			"  ! the pixi project in /home/user/proj needs a Prefix environment, which keeps overlays; its files are proposed as files",
			"",
		}, "\n"), output.String())
	})

	t.Run("says when no file changed", func(t *testing.T) {
		t.Parallel()

		output := new(bytes.Buffer)
		require.NoError(t, writeReview(output, &processwire.EnvironmentProposal{}, workspacesv1alpha1.EnvironmentScopeHome))

		assert.Equal(t, "  No files changed in this edit session.\n", output.String())
	})
}

func newTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	return scheme
}

// newTestEnvironment returns an environment whose current revision 2 stores
// its EnvSpec in py-rev-2, and whose controller has already promoted the
// next commit, so waiting for it returns at once.
func newTestEnvironment() (*workspacesv1alpha1.WorkspaceEnvironment, *corev1.ConfigMap) {
	environment := &workspacesv1alpha1.WorkspaceEnvironment{
		Name:      "py",
		Namespace: testNamespace,
		UID:       "py-uid",
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			Image:  "registry.example.com/runner:latest",
			Commit: 1,
		},
		Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
			CurrentRevision:  2,
			CommittedRequest: 2,
			Revisions: []workspacesv1alpha1.EnvironmentRevision{
				{
					Revision: 2,
					EnvSpecRef: &workspacesv1alpha1.LocalReference{
						Name: "py-rev-2",
					},
				},
			},
		},
	}
	revision := &corev1.ConfigMap{
		Name:      "py-rev-2",
		Namespace: testNamespace,
		Data: map[string]string{
			workspacesv1alpha1.EnvironmentEnvSpecKey: "schemaVersion: envspec/v1\n",
		},
	}

	return environment, revision
}

type commitTest struct {
	kube    client.Client
	output  *bytes.Buffer
	errors  *bytes.Buffer
	current []byte
	edited  []string
	// proposal replaces the worked example as what env propose returns.
	proposal *processwire.EnvironmentProposal
}

func newCommitTest(t *testing.T) *commitTest {
	t.Helper()

	environment, revision := newTestEnvironment()
	// The worked example declares a pixi overlay, which only a Prefix
	// environment keeps.
	environment.Spec.Scope = workspacesv1alpha1.EnvironmentScopePrefix

	return &commitTest{
		kube: fake.NewClientBuilder().
			WithScheme(newTestScheme(t)).
			WithObjects(environment, revision).
			WithStatusSubresource(environment).
			Build(),
		output: new(bytes.Buffer),
		errors: new(bytes.Buffer),
	}
}

type fakeDraftProposer struct {
	propose func(ctx context.Context, environment *workspacesv1alpha1.WorkspaceEnvironment, current []byte) (*processwire.EnvironmentProposal, error)
}

func (f fakeDraftProposer) Propose(
	ctx context.Context,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	current []byte,
) (*processwire.EnvironmentProposal, error) {
	return f.propose(ctx, environment, current)
}

type fakeCommitTerminal struct {
	interactive bool
	edit        func(path string) error
}

func (f fakeCommitTerminal) IsInteractive() bool {
	return f.interactive
}

func (f fakeCommitTerminal) Edit(path string) error {
	if f.edit == nil {
		return nil
	}

	return f.edit(path)
}

func (c *commitTest) run(t *testing.T, stdin string, options commitOptions, interactive bool, edit func(string) error) error {
	t.Helper()

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(c.output)
	cmd.SetErr(c.errors)

	proposer := fakeDraftProposer{
		propose: func(_ context.Context, environment *workspacesv1alpha1.WorkspaceEnvironment, current []byte) (*processwire.EnvironmentProposal, error) {
			assert.Equal(t, "py", environment.Name)

			c.current = current
			if c.proposal != nil {
				return c.proposal, nil
			}

			return workedExampleProposal(t), nil
		},
	}
	terminal := fakeCommitTerminal{
		interactive: interactive,
		edit: func(path string) error {
			c.edited = append(c.edited, path)

			if edit == nil {
				return nil
			}

			return edit(path)
		},
	}

	return commitEnvironment(cmd, c.kube, proposer, terminal, client.ObjectKey{Name: "py", Namespace: testNamespace}, options)
}

func (c *commitTest) environment(t *testing.T) *workspacesv1alpha1.WorkspaceEnvironment {
	t.Helper()

	environment := new(workspacesv1alpha1.WorkspaceEnvironment)
	require.NoError(t, c.kube.Get(context.Background(), client.ObjectKey{Name: "py", Namespace: testNamespace}, environment))

	return environment
}

func (c *commitTest) pending(t *testing.T) (*corev1.ConfigMap, error) {
	t.Helper()

	configMap := new(corev1.ConfigMap)
	err := c.kube.Get(context.Background(), client.ObjectKey{Name: "py-pending-commit", Namespace: testNamespace}, configMap)

	return configMap, err
}

func TestCommitEnvironment(t *testing.T) {
	t.Parallel()

	t.Run("writes the pending commit and increments spec.commit with --yes", func(t *testing.T) {
		t.Parallel()

		c := newCommitTest(t)

		require.NoError(t, c.run(t, "", commitOptions{yes: true}, false, nil))

		assert.Contains(t, c.output.String(), "Committed revision 2 of py\n")
		assert.Equal(t, "schemaVersion: envspec/v1\n", string(c.current), "pass the current revision's EnvSpec")
		assert.Contains(t, c.output.String(), "→ declares pixi overlay py")
		assert.Equal(t, int64(2), c.environment(t).Spec.Commit)
		pending, err := c.pending(t)
		require.NoError(t, err)
		assert.Equal(t, "py", pending.Labels[workspacesv1alpha1.EnvironmentLabel])
		require.Len(t, pending.OwnerReferences, 1)
		assert.Equal(t, "py", pending.OwnerReferences[0].Name)
		spec, err := envspec.ParseYAML([]byte(pending.Data[workspacesv1alpha1.EnvironmentEnvSpecKey]))
		require.NoError(t, err)
		assert.Equal(t, workedExampleProposal(t).Spec, spec)

		var activation workspacesv1alpha1.EnvironmentActivation

		require.NoError(t, json.Unmarshal([]byte(pending.Data[workspacesv1alpha1.EnvironmentActivationKey]), &activation))
		assert.Equal(t, []string{"/opt/rc/envs/py/.pixi/envs/default/bin"}, activation.PathPrepend)
	})

	t.Run("only prints with --dry-run", func(t *testing.T) {
		t.Parallel()

		c := newCommitTest(t)

		require.NoError(t, c.run(t, "", commitOptions{dryRun: true}, false, nil))

		assert.Contains(t, c.output.String(), "  ✗ /opt/rc/envs/py/notes.txt")
		assert.Contains(t, c.output.String(), "mountPath: /opt/rc/envs/py")
		assert.Equal(t, int64(1), c.environment(t).Spec.Commit)
		_, err := c.pending(t)
		assert.True(t, client.IgnoreNotFound(err) == nil && err != nil, "write no pending commit")
	})

	t.Run("prints the proposal as JSON", func(t *testing.T) {
		t.Parallel()

		c := newCommitTest(t)

		require.NoError(t, c.run(t, "", commitOptions{
			dryRun: true,
			output: clioutput.Options{
				Format: clioutput.FormatJSON,
			},
		}, false, nil))

		proposal := new(processwire.EnvironmentProposal)
		require.NoError(t, json.Unmarshal(c.output.Bytes(), proposal))
		assert.Len(t, proposal.Entries, 5)
	})

	t.Run("refuses to commit a Prefix environment whose directory is empty", func(t *testing.T) {
		t.Parallel()

		c := newCommitTest(t)
		c.proposal = workedExampleProposal(t)
		c.proposal.EmptyPrefix = "/opt/rc/envs/py"

		err := c.run(t, "", commitOptions{yes: true}, false, nil)

		require.ErrorContains(t, err, "the directory /opt/rc/envs/py of Prefix environment py is empty")
		assert.Equal(t, int64(1), c.environment(t).Spec.Commit)
	})

	t.Run("refuses overlays for a Home environment", func(t *testing.T) {
		t.Parallel()

		c := newCommitTest(t)
		home := c.environment(t)
		home.Spec.Scope = workspacesv1alpha1.EnvironmentScopeHome
		require.NoError(t, c.kube.Update(context.Background(), home))

		err := c.run(t, "", commitOptions{yes: true}, false, nil)

		require.ErrorContains(t, err, "put them in a Prefix environment")
		assert.Equal(t, int64(1), c.environment(t).Spec.Commit)
	})

	t.Run("warns when the system part needs an image the Environment does not capture", func(t *testing.T) {
		t.Parallel()

		c := newCommitTest(t)
		home := c.environment(t)
		home.Spec.Scope = workspacesv1alpha1.EnvironmentScopeHome
		require.NoError(t, c.kube.Update(context.Background(), home))
		c.proposal = workedExampleProposal(t)
		c.proposal.Spec.Overlays = nil
		c.proposal.Spec.System = &envspec.SystemSpec{
			PackageManager: envspec.PackageManagerAPT,
			Packages:       []string{"libgl1"},
		}

		require.NoError(t, c.run(t, "", commitOptions{dryRun: true}, false, nil))

		assert.Contains(t, c.output.String(), "  ! The EnvSpec changes the system, but WorkspaceEnvironment py has no spec.distribution.image")
	})

	t.Run("refuses to commit without a terminal or --yes", func(t *testing.T) {
		t.Parallel()

		c := newCommitTest(t)

		err := c.run(t, "", commitOptions{}, false, nil)

		require.ErrorContains(t, err, "without confirmation")
		assert.Equal(t, int64(1), c.environment(t).Spec.Commit)
	})

	t.Run("asks on a terminal and stops on no", func(t *testing.T) {
		t.Parallel()

		c := newCommitTest(t)

		require.NoError(t, c.run(t, "n\n", commitOptions{}, true, nil))

		assert.Contains(t, c.errors.String(), "Commit this EnvSpec to py? [y/N]")
		assert.Equal(t, int64(1), c.environment(t).Spec.Commit)
	})

	t.Run("asks on a terminal and commits on yes", func(t *testing.T) {
		t.Parallel()

		c := newCommitTest(t)

		require.NoError(t, c.run(t, "y\n", commitOptions{}, true, nil))

		assert.Equal(t, int64(2), c.environment(t).Spec.Commit)
	})

	t.Run("commits the EnvSpec edited with --edit", func(t *testing.T) {
		t.Parallel()

		c := newCommitTest(t)
		edited := "schemaVersion: envspec/v1\nplatform:\n  arch: arm64\nbase:\n  image: registry.example.com/runner:latest\n"

		require.NoError(t, c.run(t, "", commitOptions{edit: true, yes: true}, true, func(path string) error {
			return os.WriteFile(path, []byte(edited), 0o600)
		}))

		pending, err := c.pending(t)
		require.NoError(t, err)
		spec, err := envspec.ParseYAML([]byte(pending.Data[workspacesv1alpha1.EnvironmentEnvSpecKey]))
		require.NoError(t, err)
		assert.Equal(t, envspec.ArchARM64, spec.Platform.Arch)
		assert.Nil(t, spec.System)
	})

	t.Run("reopens an invalid edit until the user gives up", func(t *testing.T) {
		t.Parallel()

		c := newCommitTest(t)

		err := c.run(t, "y\nn\n", commitOptions{edit: true, yes: true}, true, func(path string) error {
			return os.WriteFile(path, []byte("schemaVersion: envspec/v9\n"), 0o600)
		})

		require.ErrorContains(t, err, "edited EnvSpec is invalid")
		assert.Len(t, c.edited, 2)
		_, err = c.pending(t)
		assert.Error(t, err)
	})

	t.Run("needs a terminal for --edit", func(t *testing.T) {
		t.Parallel()

		c := newCommitTest(t)

		err := c.run(t, "", commitOptions{edit: true, yes: true}, false, nil)

		require.ErrorContains(t, err, "--edit needs a terminal")
		assert.Empty(t, c.edited)
	})

	t.Run("reports a failed proposal", func(t *testing.T) {
		t.Parallel()

		c := newCommitTest(t)
		cmd := &cobra.Command{}
		cmd.SetContext(context.Background())

		proposer := fakeDraftProposer{
			propose: func(context.Context, *workspacesv1alpha1.WorkspaceEnvironment, []byte) (*processwire.EnvironmentProposal, error) {
				return nil, errors.New("session file is invalid")
			},
		}

		err := commitEnvironment(cmd, c.kube, proposer, fakeCommitTerminal{}, client.ObjectKey{Name: "py", Namespace: testNamespace}, commitOptions{yes: true})

		require.ErrorContains(t, err, "session file is invalid")
	})
}

func TestWaitCommitted(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// waitCommitted stopped on a hard-coded list of Committed reasons that
	// lacked EnvSpecConflict. When another object owns the default
	// <environment>-envspec ConfigMap, the controller refuses the commit with
	// that reason, and the CLI polled until it was cancelled.
	//
	// waitCommitted now asks workspacesv1alpha1.IsEnvironmentCommitRejection,
	// the list the controller's reasons are defined with.
	t.Run("stops on an EnvSpec ownership conflict", func(t *testing.T) {
		t.Parallel()

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:       "py",
			Namespace:  testNamespace,
			Generation: 2,
			Spec:       workspacesv1alpha1.WorkspaceEnvironmentSpec{Commit: 1},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				Conditions: []metav1.Condition{{
					Type:               workspacesv1alpha1.WorkspaceEnvironmentConditionCommitted,
					Status:             metav1.ConditionFalse,
					Reason:             workspacesv1alpha1.EnvironmentReasonEnvSpecConflict,
					Message:            "ConfigMap py-envspec belongs to something else",
					ObservedGeneration: 2,
				}},
			},
		}
		kube := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(environment).Build()

		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()

		_, err := waitCommitted(ctx, kube, client.ObjectKeyFromObject(environment), 1)
		require.Error(t, err)
		require.NotErrorIs(t, err, context.DeadlineExceeded)
		assert.Contains(t, err.Error(), "environment commit rejected: ConfigMap py-envspec belongs to something else")
	})
}
