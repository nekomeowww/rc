package install

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"maps"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nekomeowww/rc/enva/pkg/activation"
)

// pathVar is the variable that lists the directories executables are
// found in.
const pathVar = "PATH"

// stderrTail is how much of a failing tool's error output its error holds.
const stderrTail = 2048

// run runs the tool name with args in dir and env, the tool found on env's
// PATH, and returns its standard output. The tool's output also goes to
// the Installer's output.
func (i *Installer) run(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
	path, err := lookPath(name, env)
	if err != nil {
		return nil, err
	}

	var stdout, stderr bytes.Buffer

	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdout = io.MultiWriter(&stdout, i.output)

	cmd.Stderr = io.MultiWriter(&stderr, i.output)

	if err := cmd.Run(); err != nil {
		tail := stderr.Bytes()
		tail = tail[max(0, len(tail)-stderrTail):]

		return nil, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, bytes.TrimSpace(tail))
	}

	return stdout.Bytes(), nil
}

// lookPath finds the executable name in the directories of env's PATH,
// as the process running with env would.
func lookPath(name string, env []string) (string, error) {
	pathList, _ := activation.Lookup(env, pathVar)
	for _, dir := range filepath.SplitList(pathList) {
		if dir == "" {
			continue
		}

		if path, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
			return path, nil
		}
	}

	return "", fmt.Errorf("%s: %w", name, exec.ErrNotFound)
}

// withEnv returns env with the variables of vars set, replacing earlier
// values.
func withEnv(env []string, vars map[string]string) []string {
	return (&activation.Activation{
		Env: vars,
	}).Apply(env)
}

// prependedPaths returns the entries of the path list after that are not
// in before, in order: what a tool put on PATH.
func prependedPaths(after, before string) []string {
	previous := filepath.SplitList(before)

	return slices.DeleteFunc(filepath.SplitList(after), func(entry string) bool {
		return entry == "" || slices.Contains(previous, entry)
	})
}

// omitEnv returns vars without the variables for which drop reports true.
func omitEnv(vars map[string]string, drop func(name string) bool) map[string]string {
	out := maps.Clone(vars)
	maps.DeleteFunc(out, func(name, _ string) bool {
		return drop(name)
	})

	if len(out) == 0 {
		return nil
	}

	return out
}
