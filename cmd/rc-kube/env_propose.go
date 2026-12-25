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

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/spf13/cobra"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/fsproposal"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/internal/rckube/editsession"
)

const (
	// proposeOutputJSON is the only output format of `env propose`.
	//
	// NOTICE: --output is kept with one value so rcctl names the wire format
	// it reads; a later format does not change what an older rcctl gets.
	proposeOutputJSON = "json"
	// maxUnreadableWarningPaths bounds the unreadable paths a warning lists.
	maxUnreadableWarningPaths = 10
)

func newEnvProposeCommand(root string) *cobra.Command {
	var (
		baselineFile string
		currentFile  string
		baseImage    string
		home         string
		outputFormat string
		ignore       []string
	)

	command := &cobra.Command{
		Use:   "propose",
		Short: "Propose an EnvSpec from the files this edit session changed",
		Long: "Compare the files of this edit session with the baseline that rc-kube run --container=rc-kube --edit-session took when " +
			"it started, and propose how the current EnvSpec changes to stand for them: manifests that the toolchain " +
			"detection of repositories recognizes become declarations, such as a pixi overlay from pixi.toml or the " +
			"tools of a mise.toml, other changed text files become inline files, and the rest is listed as not " +
			"replayable. It derives the activation of the declared overlays without installing anything and prints one " +
			"JSON document with the proposed EnvSpec, one review entry per changed file, and the activation. " +
			"--current - reads the current EnvSpec from standard input.",
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			if outputFormat != proposeOutputJSON {
				return fmt.Errorf("unsupported output format %q: must be %s", outputFormat, proposeOutputJSON)
			}

			current, err := readCurrentEnvSpec(currentFile, baseImage, command.InOrStdin())
			if err != nil {
				return err
			}

			if home == "" {
				home, err = os.UserHomeDir()
				if err != nil {
					return fmt.Errorf("find home directory: %w", err)
				}
			}

			prefix := os.Getenv(processwire.PrefixVariable)

			baseline, err := editsession.ReadRootSnapshot(baselineFile)
			if errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("the edit session has no baseline at %s: its editor Pod did not run rc-kube run --container=rc-kube --%s",
					baselineFile, processwire.EditSessionFlag)
			}

			if err != nil {
				return err
			}

			tracking := editsession.NewSessionTracking(underRoot(root, home),
				editsession.WithTrackedPrefix(underRoot(root, prefix)),
				editsession.WithIgnorePatterns(ignore...),
			)

			session, err := tracking.ComputeChanges(baseline)
			if err != nil {
				return err
			}

			changes := relativeToRoot(root, session.Changes)
			unreadable := session.Unreadable

			proposal, err := fsproposal.ComputeProposal(command.Context(), current, changes, os.DirFS(root),
				fsproposal.WithHome(home),
				fsproposal.WithPrefix(prefix),
			)
			if err != nil {
				return err
			}

			var emptyPrefix string
			if prefix != "" && errors.Is(checkPrefix(underRoot(root, prefix)), errEmptyPrefix) {
				emptyPrefix = prefix
			}

			activation, warnings := readActivation(command.Context(), proposal.Spec, root)

			warnings = append(proposal.Warnings, warnings...)
			if session.Omitted > 0 {
				warnings = append(warnings, fmt.Sprintf("the session changed %d more files than the %d listed; they are only in the snapshot or image",
					session.Omitted, len(session.Changes)))
			}

			if len(unreadable) > 0 {
				listed := strings.Join(unreadable[:min(len(unreadable), maxUnreadableWarningPaths)], ", ")
				if more := len(unreadable) - maxUnreadableWarningPaths; more > 0 {
					listed += fmt.Sprintf(" and %d more", more)
				}

				warnings = append(warnings, "could not read "+listed+", so what the session changed there is unknown")
			}

			return json.NewEncoder(command.OutOrStdout()).Encode(processwire.EnvironmentProposal{
				Spec:         proposal.Spec,
				Entries:      proposal.Entries,
				Declarations: proposal.Declarations,
				Activation:   activation,
				Warnings:     warnings,
				EmptyPrefix:  emptyPrefix,
			})
		},
	}
	command.Flags().StringVar(&baselineFile, "baseline", editsession.BaselineFile(), "Path to the snapshot taken when the edit session started")
	command.Flags().StringVar(&currentFile, "current", "", "Path to the current EnvSpec as YAML or JSON, or - for standard input")
	command.Flags().StringVar(&baseImage, "base-image", "", "Base image of the EnvSpec proposed without --current")
	command.Flags().StringVar(&home, "home", "", "Home directory of the edit session (default the home directory)")
	command.Flags().StringArrayVar(&ignore, "ignore", nil,
		"Gitignore-style pattern, relative to the home, or absolute path of files the session never reports, besides rc's state, caches, and shell histories; repeat")
	command.Flags().StringVarP(&outputFormat, "output", "o", proposeOutputJSON, "Output format: json")

	return command
}

// readCurrentEnvSpec reads the EnvSpec in file, from stdin when file is -.
// Without a file it returns an empty EnvSpec for any OS on this
// architecture, built on baseImage.
func readCurrentEnvSpec(file string, baseImage string, stdin io.Reader) (*envspec.EnvSpec, error) {
	if file == "" {
		if baseImage == "" {
			return nil, errors.New("--base-image is required without --current")
		}

		return &envspec.EnvSpec{
			SchemaVersion: envspec.SchemaVersionV1,
			Platform: envspec.PlatformSpec{
				Arch: envspec.Arch(goruntime.GOARCH),
			},
			Base: envspec.BaseSpec{
				Image: baseImage,
			},
		}, nil
	}

	var (
		data []byte
		err  error
	)
	if file == "-" {
		data, err = io.ReadAll(stdin)
	} else {
		data, err = os.ReadFile(file)
	}

	if err != nil {
		return nil, fmt.Errorf("read current envspec: %w", err)
	}

	return envspec.ParseYAML(data)
}

// readActivation returns the activation of the userSpace tools and overlays of
// spec that are installed under root at their mount paths. It delegates to
// builder.ReadActivation and converts the result to the API activation shape.
func readActivation(
	ctx context.Context,
	spec *envspec.EnvSpec,
	root string,
) (workspacesv1alpha1.EnvironmentActivation, []string) {
	derived, warnings := builder.ReadActivation(ctx, spec, builder.WithActivationRoot(root))

	activation := workspacesv1alpha1.EnvironmentActivation{
		PathPrepend: slices.Clone(derived.PathPrepend),
		ShellHooks: lo.Map(derived.ShellHooks, func(hook string, _ int) workspacesv1alpha1.EnvironmentActivationShellHook {
			return workspacesv1alpha1.EnvironmentActivationShellHook{Path: hook}
		}),
	}
	for _, name := range slices.Sorted(maps.Keys(derived.Env)) {
		activation.Env = append(activation.Env, workspacesv1alpha1.EnvironmentVariable{
			Name:  name,
			Value: derived.Env[name],
		})
	}

	return activation, warnings
}

// underRoot returns where p of the environment is in the filesystem that
// root names. An empty p stays empty.
func underRoot(root string, p string) string {
	if p == "" {
		return ""
	}

	return filepath.Join(root, filepath.FromSlash(p))
}

// relativeToRoot turns the changes that tracking under root found into paths
// of the environment, which fsproposal reads from root. Paths outside root
// (including sibling directories sharing a string prefix such as /mnt/env2)
// are returned unchanged.
func relativeToRoot(root string, changes []fsproposal.Change) []fsproposal.Change {
	cleanRoot := filepath.Clean(root)
	if cleanRoot == "/" || cleanRoot == "." {
		return changes
	}

	return lo.Map(changes, func(change fsproposal.Change, _ int) fsproposal.Change {
		rel, err := filepath.Rel(cleanRoot, filepath.FromSlash(change.Path))
		if err != nil || !filepath.IsLocal(rel) {
			return change
		}

		if rel == "." {
			change.Path = "/"
			return change
		}

		change.Path = "/" + filepath.ToSlash(rel)

		return change
	})
}
