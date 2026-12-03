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
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
	"github.com/nekomeowww/rc/internal/rcnative"
)

const (
	// DotfilesAppliedDirName stores content-addressed dotfiles completion markers
	// under <home>/.rc/.
	DotfilesAppliedDirName = "dotfiles-applied"
	// defaultInlineFileModeValue is the parsed fallback file mode (0644) for inline files.
	defaultInlineFileModeValue os.FileMode = 0o644
	gitCommandName                         = "git"
)

// CommandSpec describes a single external command invocation executed while
// applying writable UserSpace state.
type CommandSpec struct {
	Name   string
	Args   []string
	Dir    string
	Env    []string
	Stdout io.Writer
	Stderr io.Writer
}

// CommandRunner executes external commands (such as mise, proto, git, and
// dotfiles install scripts). Unit tests may substitute a fake implementation to
// verify behavior without network access.
type CommandRunner interface {
	Run(ctx context.Context, cmd CommandSpec) error
}

// ApplyUserSpaceOptions configures target roots, output streams, and command
// execution for ApplyUserSpace.
type ApplyUserSpaceOptions struct {
	HomeDir      string
	WorkspaceDir string
	Stdout       io.Writer
	Stderr       io.Writer
	Runner       CommandRunner
}

type execCommandRunner struct{}

func (execCommandRunner) Run(ctx context.Context, spec CommandSpec) error {
	command := exec.CommandContext(ctx, spec.Name, spec.Args...)
	command.Dir = spec.Dir
	command.Stdout = spec.Stdout
	command.Stderr = spec.Stderr
	if len(spec.Env) > 0 {
		command.Env = mergeProcessEnv(os.Environ(), spec.Env)
	}

	return command.Run()
}

// ParseUserSpec decodes a JSON or YAML UserSpec payload strictly (rejecting
// unknown fields) and validates its contents.
func ParseUserSpec(data []byte) (*envspec.UserSpec, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, errors.New("user spec payload is empty")
	}

	var spec envspec.UserSpec
	dec := yaml.NewDecoder(bytes.NewReader(trimmed))
	dec.KnownFields(true)
	if err := dec.Decode(&spec); err != nil {
		return nil, fmt.Errorf("parse user spec: %w", err)
	}
	if err := validateUserSpec(&spec); err != nil {
		return nil, err
	}

	return &spec, nil
}

// DotfilesMarkerPath returns the persistent marker file path under
// <home>/.rc/dotfiles-applied/<hash> for the given DotfilesSpec.
func DotfilesMarkerPath(homeDir string, dotfiles *envspec.DotfilesSpec) string {
	return filepath.Join(homeDir, ".rc", DotfilesAppliedDirName, dotfilesSpecHash(dotfiles))
}

// ApplyUserSpace idempotently materializes UserSpace tools, dotfiles, and inline
// files into the configured home and workspace roots.
func ApplyUserSpace(ctx context.Context, spec *envspec.UserSpec, opts ApplyUserSpaceOptions) error {
	if spec == nil {
		return nil
	}
	if err := validateUserSpec(spec); err != nil {
		return err
	}

	homeDir := resolveSetupHomeDir(opts.HomeDir)
	workspaceDir := resolveSetupWorkspaceDir(opts.WorkspaceDir)
	runner := opts.Runner
	if runner == nil {
		runner = execCommandRunner{}
	}

	if err := applyUserTools(ctx, spec, homeDir, runner, opts.Stdout, opts.Stderr); err != nil {
		return err
	}
	if err := applyDotfiles(ctx, spec.Dotfiles, homeDir, workspaceDir, runner, opts.Stdout, opts.Stderr); err != nil {
		return err
	}
	if err := applyInlineFiles(spec.Files, homeDir, workspaceDir); err != nil {
		return err
	}

	return nil
}

func validateUserSpec(spec *envspec.UserSpec) error {
	switch spec.ToolManager {
	case "", envspec.ToolManagerAuto, envspec.ToolManagerMise, envspec.ToolManagerProto:
	default:
		return fmt.Errorf(
			"userSpace.toolManager %q is invalid: must be one of auto, mise, proto",
			spec.ToolManager,
		)
	}

	toolNames := sortedKeys(spec.Tools)
	for _, name := range toolNames {
		if strings.TrimSpace(name) == "" {
			return errors.New("userSpace.tools contains an empty tool name")
		}
		if strings.TrimSpace(spec.Tools[name]) == "" {
			return fmt.Errorf("userSpace.tools[%q] version must not be empty", name)
		}
	}

	if spec.Dotfiles != nil {
		if strings.TrimSpace(spec.Dotfiles.Repository) == "" {
			return errors.New("userSpace.dotfiles.repository must not be empty")
		}
		if spec.Dotfiles.TargetPath != "" && hasPathTraversal(spec.Dotfiles.TargetPath) {
			return fmt.Errorf(
				"userSpace.dotfiles.targetPath %q must not contain '..' traversal",
				spec.Dotfiles.TargetPath,
			)
		}
	}

	for i, file := range spec.Files {
		if err := envspec.ValidateInlineFilePath(file.Path); err != nil {
			return fmt.Errorf("userSpace.files[%d].path: %w", i, err)
		}
		if _, err := parseInlineFileMode(file.Mode); err != nil {
			return fmt.Errorf("userSpace.files[%d].mode: %w", i, err)
		}
	}

	return nil
}

func applyUserTools(
	ctx context.Context,
	spec *envspec.UserSpec,
	homeDir string,
	runner CommandRunner,
	stdout, stderr io.Writer,
) error {
	if len(spec.Tools) == 0 {
		return nil
	}

	manager := spec.ToolManager
	if manager == "" || manager == envspec.ToolManagerAuto {
		manager = envspec.ToolManagerMise
	}

	toolNames := sortedKeys(spec.Tools)
	env := []string{
		"HOME=" + homeDir,
	}

	switch manager {
	case envspec.ToolManagerMise:
		args := make([]string, 0, len(toolNames)+2)
		args = append(args, "use", "--global")
		for _, name := range toolNames {
			args = append(args, fmt.Sprintf("%s@%s", name, spec.Tools[name]))
		}
		if err := runner.Run(ctx, CommandSpec{
			Name:   "mise",
			Args:   args,
			Dir:    homeDir,
			Env:    env,
			Stdout: stdout,
			Stderr: stderr,
		}); err != nil {
			return fmt.Errorf("install tools with mise: %w", err)
		}
	case envspec.ToolManagerProto:
		for _, name := range toolNames {
			version := spec.Tools[name]
			if err := runner.Run(ctx, CommandSpec{
				Name: "proto",
				Args: []string{
					"install",
					"--pin",
					"global",
					name,
					version,
				},
				Dir:    homeDir,
				Env:    env,
				Stdout: stdout,
				Stderr: stderr,
			}); err != nil {
				return fmt.Errorf("install tool %s@%s with proto: %w", name, version, err)
			}
		}
	default:
		return fmt.Errorf("unsupported tool manager %q", manager)
	}

	return nil
}

func applyDotfiles(
	ctx context.Context,
	dotfiles *envspec.DotfilesSpec,
	homeDir, workspaceDir string,
	runner CommandRunner,
	stdout, stderr io.Writer,
) error {
	if dotfiles == nil {
		return nil
	}

	// NOTICE: The marker is keyed by the DotfilesSpec (repository, ref, target
	// path, install command), not by the fetched commit, so a ref naming a
	// branch is applied once; later commits are pulled only after the spec
	// changes.
	markerPath := DotfilesMarkerPath(homeDir, dotfiles)
	if _, err := os.Stat(markerPath); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("check dotfiles marker: %w", err)
	}

	targetPath, err := resolveDotfilesTargetPath(dotfiles.TargetPath, homeDir, workspaceDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return fmt.Errorf("prepare dotfiles parent directory: %w", err)
	}

	env := []string{
		"HOME=" + homeDir,
	}
	gitDir := filepath.Join(targetPath, ".git")
	if _, err := os.Stat(gitDir); err == nil {
		if err := updateDotfilesRepo(ctx, targetPath, dotfiles.Ref, env, runner, stdout, stderr); err != nil {
			return err
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if err := cloneDotfilesRepo(ctx, dotfiles.Repository, targetPath, dotfiles.Ref, env, runner, stdout, stderr); err != nil {
			return err
		}
	} else {
		return fmt.Errorf("inspect dotfiles repository %q: %w", targetPath, err)
	}

	if err := runDotfilesInstall(ctx, dotfiles, targetPath, env, runner, stdout, stderr); err != nil {
		return err
	}

	if err := writeMarkerAtomic(markerPath); err != nil {
		return fmt.Errorf("record dotfiles completion marker: %w", err)
	}

	return nil
}

func cloneDotfilesRepo(
	ctx context.Context,
	repository, targetPath, ref string,
	env []string,
	runner CommandRunner,
	stdout, stderr io.Writer,
) error {
	if err := runner.Run(ctx, CommandSpec{
		Name: gitCommandName,
		Args: []string{
			"clone",
			repository,
			targetPath,
		},
		Env:    env,
		Stdout: stdout,
		Stderr: stderr,
	}); err != nil {
		return fmt.Errorf("clone dotfiles repository %q: %w", repository, err)
	}

	if ref != "" {
		if err := runner.Run(ctx, CommandSpec{
			Name: gitCommandName,
			Args: []string{
				"-C",
				targetPath,
				"checkout",
				ref,
			},
			Env:    env,
			Stdout: stdout,
			Stderr: stderr,
		}); err != nil {
			return fmt.Errorf("checkout dotfiles ref %q: %w", ref, err)
		}
	}

	return nil
}

func updateDotfilesRepo(
	ctx context.Context,
	targetPath, ref string,
	env []string,
	runner CommandRunner,
	stdout, stderr io.Writer,
) error {
	if err := runner.Run(ctx, CommandSpec{
		Name: gitCommandName,
		Args: []string{
			"-C",
			targetPath,
			"fetch",
			"--all",
			"--tags",
		},
		Env:    env,
		Stdout: stdout,
		Stderr: stderr,
	}); err != nil {
		return fmt.Errorf("fetch dotfiles repository: %w", err)
	}

	if ref != "" {
		if err := runner.Run(ctx, CommandSpec{
			Name: gitCommandName,
			Args: []string{
				"-C",
				targetPath,
				"checkout",
				ref,
			},
			Env:    env,
			Stdout: stdout,
			Stderr: stderr,
		}); err != nil {
			return fmt.Errorf("checkout dotfiles ref %q: %w", ref, err)
		}

		return nil
	}

	if err := runner.Run(ctx, CommandSpec{
		Name: gitCommandName,
		Args: []string{
			"-C",
			targetPath,
			"pull",
			"--ff-only",
		},
		Env:    env,
		Stdout: stdout,
		Stderr: stderr,
	}); err != nil {
		return fmt.Errorf("update dotfiles repository: %w", err)
	}

	return nil
}

func runDotfilesInstall(
	ctx context.Context,
	dotfiles *envspec.DotfilesSpec,
	targetPath string,
	env []string,
	runner CommandRunner,
	stdout, stderr io.Writer,
) error {
	if strings.TrimSpace(dotfiles.InstallCommand) != "" {
		argv := rcnative.Current().ScriptCommand(dotfiles.InstallCommand)
		if err := runner.Run(ctx, CommandSpec{
			Name:   argv[0],
			Args:   argv[1:],
			Dir:    targetPath,
			Env:    env,
			Stdout: stdout,
			Stderr: stderr,
		}); err != nil {
			return fmt.Errorf("run dotfiles install command: %w", err)
		}

		return nil
	}

	scriptPath := detectDotfilesInstallScript(targetPath)
	if scriptPath == "" {
		return nil
	}

	var cmdSpec CommandSpec
	if runtime.GOOS == "windows" {
		argv := rcnative.Current().ScriptCommand(scriptPath)
		cmdSpec = CommandSpec{
			Name:   argv[0],
			Args:   argv[1:],
			Dir:    targetPath,
			Env:    env,
			Stdout: stdout,
			Stderr: stderr,
		}
	} else {
		cmdSpec = CommandSpec{
			Name: "/bin/sh",
			Args: []string{
				scriptPath,
			},
			Dir:    targetPath,
			Env:    env,
			Stdout: stdout,
			Stderr: stderr,
		}
	}
	if err := runner.Run(ctx, cmdSpec); err != nil {
		return fmt.Errorf("run dotfiles install script %q: %w", filepath.Base(scriptPath), err)
	}

	return nil
}

func detectDotfilesInstallScript(targetPath string) string {
	candidates := []string{
		"install.sh",
		"bootstrap.sh",
	}
	for _, name := range candidates {
		candidate := filepath.Join(targetPath, name)
		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() {
			return candidate
		}
	}

	return ""
}

func resolveDotfilesTargetPath(raw, homeDir, workspaceDir string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return filepath.Join(homeDir, "dotfiles"), nil
	}
	if hasPathTraversal(trimmed) {
		return "", fmt.Errorf("dotfiles targetPath %q must not contain '..' traversal", raw)
	}

	switch {
	case strings.HasPrefix(trimmed, "~/"):
		return filepath.Clean(filepath.Join(homeDir, strings.TrimPrefix(trimmed, "~/"))), nil
	case strings.HasPrefix(trimmed, "/workspace/"):
		return filepath.Clean(filepath.Join(workspaceDir, strings.TrimPrefix(trimmed, "/workspace/"))), nil
	case filepath.IsAbs(trimmed):
		return filepath.Clean(trimmed), nil
	default:
		return filepath.Clean(filepath.Join(homeDir, trimmed)), nil
	}
}

func dotfilesSpecHash(dotfiles *envspec.DotfilesSpec) string {
	if dotfiles == nil {
		return ""
	}
	payload := struct {
		Repository     string `json:"repository"`
		Ref            string `json:"ref,omitempty"`
		TargetPath     string `json:"targetPath,omitempty"`
		InstallCommand string `json:"installCommand,omitempty"`
	}{
		Repository:     strings.TrimSpace(dotfiles.Repository),
		Ref:            strings.TrimSpace(dotfiles.Ref),
		TargetPath:     strings.TrimSpace(dotfiles.TargetPath),
		InstallCommand: dotfiles.InstallCommand,
	}
	data, _ := json.Marshal(payload)
	sum := sha256.Sum256(data)

	return hex.EncodeToString(sum[:])
}

func applyInlineFiles(files []envspec.InlineFile, homeDir, workspaceDir string) error {
	for _, file := range files {
		if err := applyInlineFile(file, homeDir, workspaceDir); err != nil {
			return err
		}
	}

	return nil
}

func applyInlineFile(file envspec.InlineFile, homeDir, workspaceDir string) error {
	if err := envspec.ValidateInlineFilePath(file.Path); err != nil {
		return fmt.Errorf("validate inline file path %q: %w", file.Path, err)
	}

	mode, err := parseInlineFileMode(file.Mode)
	if err != nil {
		return fmt.Errorf("parse mode for inline file %q: %w", file.Path, err)
	}

	var rootDir string
	var relPath string
	switch {
	case strings.HasPrefix(file.Path, "~/"):
		rootDir = homeDir
		relPath = strings.TrimPrefix(file.Path, "~/")
	case strings.HasPrefix(file.Path, "/workspace/"):
		rootDir = workspaceDir
		relPath = strings.TrimPrefix(file.Path, "/workspace/")
	default:
		return fmt.Errorf("inline file path %q must be under ~/ or /workspace/", file.Path)
	}

	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		return fmt.Errorf("prepare root directory for %q: %w", file.Path, err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(rootDir)
	if err != nil {
		return fmt.Errorf("resolve root directory for %q: %w", file.Path, err)
	}
	resolvedRoot = filepath.Clean(resolvedRoot)

	segments := strings.Split(relPath, "/")
	currentDir := resolvedRoot
	for _, seg := range segments[:len(segments)-1] {
		nextDir := filepath.Join(currentDir, seg)
		info, lstatErr := os.Lstat(nextDir)
		if errors.Is(lstatErr, os.ErrNotExist) {
			if err := os.Mkdir(nextDir, 0o755); err != nil {
				return fmt.Errorf("create parent directory for %q: %w", file.Path, err)
			}
			currentDir = nextDir
			continue
		}
		if lstatErr != nil {
			return fmt.Errorf("inspect parent directory for %q: %w", file.Path, lstatErr)
		}

		evalDir, evalErr := filepath.EvalSymlinks(nextDir)
		if evalErr != nil {
			return fmt.Errorf("resolve parent directory symlink for %q: %w", file.Path, evalErr)
		}
		evalDir = filepath.Clean(evalDir)
		if !isWithinRoot(resolvedRoot, evalDir) {
			return fmt.Errorf("inline file %q escapes target root via symlink", file.Path)
		}

		if info.Mode()&os.ModeSymlink != 0 {
			statInfo, statErr := os.Stat(evalDir)
			if statErr != nil {
				return fmt.Errorf("stat parent directory for %q: %w", file.Path, statErr)
			}
			if !statInfo.IsDir() {
				return fmt.Errorf("parent path for %q is not a directory", file.Path)
			}
		} else if !info.IsDir() {
			return fmt.Errorf("parent path for %q is not a directory", file.Path)
		}
		currentDir = evalDir
	}

	targetPath := filepath.Join(currentDir, segments[len(segments)-1])
	info, lstatErr := os.Lstat(targetPath)
	if lstatErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			evalTarget, evalErr := filepath.EvalSymlinks(targetPath)
			if evalErr != nil {
				return fmt.Errorf("inline file %q targets an invalid or escaping symlink: %w", file.Path, evalErr)
			}
			evalTarget = filepath.Clean(evalTarget)
			if !isWithinRoot(resolvedRoot, evalTarget) {
				return fmt.Errorf("inline file %q escapes target root via symlink", file.Path)
			}
			statInfo, statErr := os.Stat(evalTarget)
			if statErr != nil {
				return fmt.Errorf("stat inline file %q: %w", file.Path, statErr)
			}
			if statInfo.IsDir() {
				return fmt.Errorf("inline file %q targets a directory", file.Path)
			}
		} else if info.IsDir() {
			return fmt.Errorf("inline file %q targets a directory", file.Path)
		}

		if !file.Overwrite {
			return nil
		}
	} else if !errors.Is(lstatErr, os.ErrNotExist) {
		return fmt.Errorf("inspect inline file %q: %w", file.Path, lstatErr)
	}

	if err := writeFileAtomic(targetPath, []byte(file.Content), mode); err != nil {
		return fmt.Errorf("write inline file %q: %w", file.Path, err)
	}

	return nil
}

func parseInlineFileMode(mode string) (os.FileMode, error) {
	if mode == "" {
		return defaultInlineFileModeValue, nil
	}
	if len(mode) < 3 || len(mode) > 4 {
		return 0, fmt.Errorf("mode %q must be a 3- or 4-digit octal string", mode)
	}
	parsed, err := strconv.ParseUint(mode, 8, 32)
	if err != nil || parsed > 0o7777 {
		return 0, fmt.Errorf("mode %q is not a valid octal file mode", mode)
	}

	return os.FileMode(parsed), nil
}

func isWithinRoot(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}

	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func writeFileAtomic(targetPath string, content []byte, mode os.FileMode) error {
	dir := filepath.Dir(targetPath)
	tmpFile, err := os.CreateTemp(dir, ".rc-inline-*")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanup := func() {
		_ = os.Remove(tmpPath)
	}

	if _, err := tmpFile.Write(content); err != nil {
		_ = tmpFile.Close()
		cleanup()
		return err
	}
	if err := tmpFile.Chmod(mode); err != nil {
		_ = tmpFile.Close()
		cleanup()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		cleanup()
		return err
	}

	if err := os.Rename(tmpPath, targetPath); err != nil {
		cleanup()
		return err
	}

	return nil
}

func writeMarkerAtomic(markerPath string) error {
	dir := filepath.Dir(markerPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	content := []byte(time.Now().UTC().Format(time.RFC3339Nano) + "\n")

	return writeFileAtomic(markerPath, content, 0o644)
}

func resolveSetupHomeDir(override string) string {
	if override != "" {
		return override
	}
	if envHome := os.Getenv("HOME"); envHome != "" && envHome != "/" {
		return envHome
	}

	return rcnative.Current().Home
}

func resolveSetupWorkspaceDir(override string) string {
	if override != "" {
		return override
	}

	return envspec.DefaultWorkdir
}

func hasPathTraversal(p string) bool {
	return slices.Contains(strings.Split(filepath.ToSlash(p), "/"), "..")
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	return keys
}

func mergeProcessEnv(base, overrides []string) []string {
	merged := make([]string, 0, len(base)+len(overrides))
	overrideKeys := make(map[string]struct{}, len(overrides))
	for _, entry := range overrides {
		if k, _, ok := strings.Cut(entry, "="); ok {
			overrideKeys[k] = struct{}{}
		}
	}
	for _, entry := range base {
		if k, _, ok := strings.Cut(entry, "="); ok {
			if _, overridden := overrideKeys[k]; overridden {
				continue
			}
		}
		merged = append(merged, entry)
	}
	merged = append(merged, overrides...)

	return merged
}
