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

package rckube

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
	runtime "github.com/nekomeowww/rc/internal/rckube"
	"github.com/nekomeowww/rc/internal/rcnative"
)

func newSetupCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "setup",
		Short: "Manage writable Workspace user-space setup",
	}
	command.AddCommand(newSetupApplyCommand())

	return command
}

func newSetupApplyCommand() *cobra.Command {
	var specFile string
	var specBase64 string
	var homeDir string
	var workspaceDir string

	command := &cobra.Command{
		Use:   "apply",
		Short: "Apply a JSON or YAML UserSpec idempotently",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			raw, err := readUserSpecPayload(specFile, specBase64, command.InOrStdin())
			if err != nil {
				return err
			}
			spec, err := runtime.ParseUserSpec(raw)
			if err != nil {
				return err
			}

			return runtime.ApplyUserSpace(command.Context(), spec, runtime.ApplyUserSpaceOptions{
				HomeDir:      homeDir,
				WorkspaceDir: workspaceDir,
				Stdout:       command.OutOrStdout(),
				Stderr:       command.ErrOrStderr(),
			})
		},
	}

	command.Flags().StringVar(&specFile, "spec-file", "", "Path to a JSON or YAML UserSpec file (or '-' for stdin)")
	command.Flags().StringVar(&specBase64, "spec-base64", "", "Base64-encoded JSON or YAML UserSpec payload")
	command.Flags().StringVar(&homeDir, "home", defaultSetupHome(), "Target user home directory")
	command.Flags().StringVar(&workspaceDir, "workspace", envspec.DefaultWorkdir, "Target workspace directory")

	return command
}

// REVIEW: This accepts HOME=/ while resolveSetupHomeDir in
// `internal/rckube/setup_apply.go` and resolveHomeDir in
// `internal/lifecycle/action.go` treat it as unset. The flag default always
// reaches ApplyUserSpace as an override, so a process with HOME=/ applies
// the UserSpec under /.
func defaultSetupHome() string {
	if envHome := os.Getenv("HOME"); envHome != "" {
		return envHome
	}

	return rcnative.Current().Home
}

func readUserSpecPayload(specFile, specBase64 string, stdin io.Reader) ([]byte, error) {
	if specFile != "" && specBase64 != "" {
		return nil, errors.New("--spec-file and --spec-base64 are mutually exclusive")
	}

	if specFile != "" {
		if specFile == "-" {
			data, err := io.ReadAll(stdin)
			if err != nil {
				return nil, fmt.Errorf("read user spec from stdin: %w", err)
			}
			return data, nil
		}
		data, err := os.ReadFile(specFile)
		if err != nil {
			return nil, fmt.Errorf("read user spec file %q: %w", specFile, err)
		}
		return data, nil
	}

	if specBase64 != "" {
		data, err := decodeBase64Payload(specBase64)
		if err != nil {
			return nil, fmt.Errorf("decode --spec-base64: %w", err)
		}
		return data, nil
	}

	data, err := io.ReadAll(stdin)
	if err != nil {
		return nil, fmt.Errorf("read user spec from stdin: %w", err)
	}

	return data, nil
}

func decodeBase64Payload(encoded string) ([]byte, error) {
	trimmed := strings.TrimSpace(encoded)
	encodings := []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	}
	var lastErr error
	for _, enc := range encodings {
		decoded, err := enc.DecodeString(trimmed)
		if err == nil {
			return decoded, nil
		}
		lastErr = err
	}

	return nil, lastErr
}
