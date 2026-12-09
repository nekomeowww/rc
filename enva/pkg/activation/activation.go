// Package activation is how a shell activates an installed artifact: the
// variables to set and the directories to put first in path lists such as
// PATH. An installer writes it into the artifact as activation.json, with
// the paths the artifact is mounted at, and whoever activates the artifact
// reads it from there, so no API object has to carry it.
package activation

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	// FileName is the name of the activation file at the root of an
	// artifact.
	FileName = "activation.json"
	// CurrentVersion is the version of the activation file Write writes and
	// Read accepts.
	CurrentVersion = 1
)

// Activation is the activation of one artifact.
type Activation struct {
	// Version is the version of the activation file. Write sets it.
	Version int `json:"version"`
	// Prepend maps variables that hold an OS path list, such as PATH or
	// MISE_SHARED_INSTALL_DIRS, to the entries to put before their current
	// value, in order.
	Prepend map[string][]string `json:"prepend,omitempty"`
	// Env holds the variables to set.
	Env map[string]string `json:"env,omitempty"`
}

// Read reads the activation file of the artifact in dir.
func Read(dir string) (*Activation, error) {
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		return nil, fmt.Errorf("read file: %w", err)
	}

	var a Activation

	err = json.Unmarshal(data, &a)
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", FileName, err)
	}

	if a.Version != CurrentVersion {
		return nil, fmt.Errorf("%s has version %d, want %d", FileName, a.Version, CurrentVersion)
	}

	return &a, nil
}

// Write writes a as the activation file of the artifact in dir.
func (a *Activation) Write(dir string) error {
	a.Version = CurrentVersion

	data, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", FileName, err)
	}

	wrapErr := os.WriteFile(filepath.Join(dir, FileName), append(data, '\n'), 0o644)
	if wrapErr != nil {
		return fmt.Errorf("write file: %w", wrapErr)
	}

	return nil
}

// Apply returns env, a list of "key=value" entries, with the variables of
// a set and the entries of a prepended to their path lists. Names compare
// as the OS compares them: case-insensitively on Windows.
func (a *Activation) Apply(env []string) []string {
	out := slices.Clone(env)

	set := func(name, value string) {
		out = slices.DeleteFunc(out, func(kv string) bool {
			key, _, _ := strings.Cut(kv, "=")
			return sameName(key, name)
		})
		out = append(out, name+"="+value)
	}
	for _, name := range slices.Sorted(maps.Keys(a.Env)) {
		set(name, a.Env[name])
	}

	for _, name := range slices.Sorted(maps.Keys(a.Prepend)) {
		entries := slices.Clone(a.Prepend[name])
		if current, ok := Lookup(out, name); ok && current != "" {
			entries = append(entries, current)
		}

		set(name, strings.Join(entries, string(os.PathListSeparator)))
	}

	return out
}

// Lookup returns the value of the variable name in env, a list of
// "key=value" entries, from its last entry, as a process sees it.
func Lookup(env []string, name string) (string, bool) {
	for _, kv := range slices.Backward(env) {
		if key, value, ok := strings.Cut(kv, "="); ok && sameName(key, name) {
			return value, true
		}
	}

	return "", false
}
