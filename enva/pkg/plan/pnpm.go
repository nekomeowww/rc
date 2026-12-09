package plan

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"slices"

	"go.yaml.in/yaml/v4"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/node"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/packagejson"
)

const (
	// pnpmWorkspaceFile holds a pnpm workspace's members and settings.
	// Reference: https://pnpm.io/pnpm-workspace_yaml
	pnpmWorkspaceFile = "pnpm-workspace.yaml"
	// npmrcFile holds registry and auth settings pnpm reads.
	npmrcFile = ".npmrc"
	// pnpmfileFile holds hooks that rewrite package manifests as pnpm
	// resolves them.
	// Reference: https://pnpm.io/pnpmfile
	pnpmfileFile = ".pnpmfile.cjs"
)

// lifecycleScripts are the scripts of the root package that pnpm install
// runs.
// Reference: https://pnpm.io/cli/install
var lifecycleScripts = []string{
	"preinstall",
	"install",
	"postinstall",
	"prepare",
}

// computePNPMUnit returns the UnitKindPNPM unit of the pnpm project in the
// slash-separated dir, or nil when the directory has neither
// pnpm-lock.yaml nor pnpm-workspace.yaml.
//
// The unit is the pnpm store and its metadata cache, which hold packages
// by content, so it does not depend on the checkout path. It needs the
// source when the workspace has members besides the root, whose manifests
// the install reads, or when the root package has lifecycle scripts.
func computePNPMUnit(fsys fs.FS, dir string) (*Unit, error) {
	inputs, err := digestInputs(fsys, dir,
		packagejson.JSONFile,
		node.PNPMLockFile,
		pnpmWorkspaceFile,
		npmrcFile,
		pnpmfileFile,
	)
	if err != nil {
		return nil, err
	}

	_, locked := inputs[node.PNPMLockFile]

	_, workspace := inputs[pnpmWorkspaceFile]

	if !locked && !workspace {
		return nil, nil
	}

	unit := &Unit{
		Kind:   UnitKindPNPM,
		Dir:    dir,
		Inputs: inputs,
	}
	if locked {
		unit.LockFile = node.PNPMLockFile
	}

	var members struct {
		Packages []string `yaml:"packages"`
	}

	data, _, err := detect.ReadFile(fsys, path.Join(dir, pnpmWorkspaceFile))
	if err != nil {
		return nil, err
	}

	err = yaml.Unmarshal(data, &members)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", pnpmWorkspaceFile, err)
	}

	var manifest struct {
		Scripts map[string]string `json:"scripts"`
	}

	data, ok, err := detect.ReadFile(fsys, path.Join(dir, packagejson.JSONFile))
	if err != nil {
		return nil, err
	}

	if ok {
		err := json.Unmarshal(data, &manifest)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", packagejson.JSONFile, err)
		}
	}

	unit.NeedsSource = slices.ContainsFunc(members.Packages, func(p string) bool {
		return path.Clean(p) != "."
	}) || slices.ContainsFunc(lifecycleScripts, func(s string) bool {
		return manifest.Scripts[s] != ""
	})

	return unit, nil
}
