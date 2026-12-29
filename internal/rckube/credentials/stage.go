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

// Package credentials materializes Workspace-level credentials staged by
// kubelet into memory-backed tmpfs with strict owner/mode permissions and
// symlinks them into the runtime home directory.
package credentials

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	credwire "github.com/nekomeowww/rc/internal/common/credentials"
)

const (
	defaultStagedFileMode        = os.FileMode(0o600)
	sshIdentityFilePlaceholder   = "${identityFile}"
	sshKnownHostsFilePlaceholder = "${knownHostsFile}"
	managedStateRelPath          = ".rc/workspace-credentials.json"
)

// MaterializedLink describes a symlink placed in the Workspace filesystem
// pointing at a tmpfs-materialized credential file.
type MaterializedLink struct {
	Link   string
	Target string
}

type managedState struct {
	Links []string `json:"links,omitempty"`
}

// LoadManifest reads and decodes a JSON StagingManifest from path.
func LoadManifest(path string) (credwire.StagingManifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return credwire.StagingManifest{}, fmt.Errorf("read credentials manifest %s: %w", path, err)
	}

	var manifest credwire.StagingManifest

	err = json.Unmarshal(data, &manifest)
	if err != nil {
		return credwire.StagingManifest{}, fmt.Errorf("decode credentials manifest %s: %w", path, err)
	}

	return manifest, nil
}

// PruneStale removes any previously managed Workspace credential symlinks
// recorded under homeDir when a Workspace no longer declares staged credentials.
func PruneStale(homeDir string) error {
	if homeDir == "" {
		return nil
	}

	return pruneLinks(homeDir, nil)
}

// Stage materializes every file and SSH config fragment in manifest into
// stagedDir (memory-backed tmpfs) owned by the current user with strict file
// permissions, creates symlinks at the declared target paths, tightens
// sensitive directories (such as ~/.ssh and ~/.gnupg) to 0700, and prunes
// stale managed symlinks left behind by removed credentials.
func Stage(homeDir, stagedDir string, manifest credwire.StagingManifest) ([]MaterializedLink, error) {
	if stagedDir == "" {
		return nil, errors.New("credentials staged directory must not be empty")
	}

	// NOTICE: stagedDir itself may be a kubelet-mounted EmptyDir root owned by
	// root:<fsGroup> (for example /run/rc-credentials, 0:1000 2775). Do not
	// chmod stagedDir (UID 1000 gets EPERM on root-owned mountpoints); enforce
	// 0700 on the UID-1000-owned subdirectories we create inside it instead.
	err := os.MkdirAll(stagedDir, 0o700)
	if err != nil {
		return nil, fmt.Errorf("prepare staged credentials root: %w", err)
	}

	desiredLinks := make(map[string]bool, len(manifest.Files)+len(manifest.SSHFragments))
	links := make([]MaterializedLink, 0, len(manifest.Files)+len(manifest.SSHFragments))

	for _, file := range manifest.Files {
		link, err := stageFile(homeDir, stagedDir, manifest.SourcesDir, file)
		if err != nil {
			return nil, err
		}

		desiredLinks[link.Link] = true
		links = append(links, link)
	}

	if len(manifest.SSHFragments) > 0 {
		if homeDir == "" {
			return nil, errors.New("SSH config fragments require a home directory")
		}

		sshLinks, err := stageSSHFragments(homeDir, stagedDir, manifest.SSHFragments)
		if err != nil {
			return nil, err
		}

		for _, link := range sshLinks {
			desiredLinks[link.Link] = true
			links = append(links, link)
		}
	}

	if homeDir != "" {
		err = pruneLinks(homeDir, desiredLinks)
		if err != nil {
			return nil, err
		}

		err = saveManagedState(homeDir, links)
		if err != nil {
			return nil, err
		}
	}

	return links, nil
}

func stageFile(homeDir, stagedDir, sourcesDir string, file credwire.StagedFile) (MaterializedLink, error) {
	if sourcesDir == "" {
		return MaterializedLink{}, errors.New("credentials sources directory must not be empty")
	}

	if !filepath.IsAbs(file.Target) || filepath.Clean(file.Target) != file.Target || file.Target == string(filepath.Separator) {
		return MaterializedLink{}, fmt.Errorf("credential target %q must be a clean absolute file path", file.Target)
	}

	sourcePath, err := safeRelChild(sourcesDir, file.Source)
	if err != nil {
		return MaterializedLink{}, fmt.Errorf("resolve credential source %q: %w", file.Source, err)
	}

	data, err := os.ReadFile(sourcePath)
	if err != nil {
		return MaterializedLink{}, fmt.Errorf("read staged credential source %s: %w", file.Source, err)
	}

	mode := defaultStagedFileMode
	if file.Mode != 0 {
		mode = os.FileMode(file.Mode) & os.ModePerm
	}

	sum := sha256.Sum256([]byte(file.Target))
	filesRoot := filepath.Join(stagedDir, "files")
	err = ensurePrivateDir(filesRoot)
	if err != nil {
		return MaterializedLink{}, fmt.Errorf("create staged credentials files dir: %w", err)
	}

	targetDir := filepath.Join(filesRoot, hex.EncodeToString(sum[:10]))

	err = ensurePrivateDir(targetDir)
	if err != nil {
		return MaterializedLink{}, fmt.Errorf("create staged credential dir for %s: %w", file.Target, err)
	}

	stagedTarget := filepath.Join(targetDir, filepath.Base(file.Target))

	err = writeFileAtomic(stagedTarget, data, mode)
	if err != nil {
		return MaterializedLink{}, fmt.Errorf("write staged credential %s: %w", file.Target, err)
	}

	err = ensureParentDirForTarget(homeDir, filepath.Dir(file.Target))
	if err != nil {
		return MaterializedLink{}, fmt.Errorf("prepare target directory for %s: %w", file.Target, err)
	}

	err = placeSymlink(file.Target, stagedTarget)
	if err != nil {
		return MaterializedLink{}, fmt.Errorf("link credential %s: %w", file.Target, err)
	}

	return MaterializedLink{Link: file.Target, Target: stagedTarget}, nil
}

func stageSSHFragments(homeDir, stagedDir string, fragments []credwire.SSHConfigFragment) ([]MaterializedLink, error) {
	sshDir := filepath.Join(homeDir, ".ssh")
	configPath := filepath.Join(sshDir, "config")
	fragmentDir := filepath.Join(sshDir, "config.d")

	includePattern := filepath.ToSlash(filepath.Join(fragmentDir, "*.conf"))

	err := EnsureSSHConfigInclude(configPath, includePattern)
	if err != nil {
		return nil, fmt.Errorf("ensure SSH config include: %w", err)
	}

	err = ensurePrivateDir(fragmentDir)
	if err != nil {
		return nil, fmt.Errorf("prepare SSH config.d directory: %w", err)
	}

	sorted := slices.Clone(fragments)
	slices.SortFunc(sorted, func(a, b credwire.SSHConfigFragment) int {
		return strings.Compare(a.Name, b.Name)
	})

	links := make([]MaterializedLink, 0, len(sorted))

	for _, frag := range sorted {
		if frag.Name == "" || filepath.Base(frag.Name) != frag.Name || frag.Name == "." || frag.Name == ".." {
			return nil, fmt.Errorf("SSH config fragment name %q must be one safe path segment", frag.Name)
		}

		content := strings.ReplaceAll(frag.Config, sshIdentityFilePlaceholder, filepath.ToSlash(frag.IdentityFile))
		content = strings.ReplaceAll(content, sshKnownHostsFilePlaceholder, filepath.ToSlash(frag.KnownHostsFile))

		if !strings.HasSuffix(content, "\n") {
			content += "\n"
		}

		fileName := credwire.WorkspaceSSHConfigPrefix + frag.Name + ".conf"
		linkPath := filepath.Join(fragmentDir, fileName)
		sum := sha256.Sum256([]byte(linkPath))
		sshRoot := filepath.Join(stagedDir, "ssh-config")
		err = ensurePrivateDir(sshRoot)
		if err != nil {
			return nil, fmt.Errorf("create staged SSH config root: %w", err)
		}

		targetDir := filepath.Join(sshRoot, hex.EncodeToString(sum[:10]))

		err = ensurePrivateDir(targetDir)
		if err != nil {
			return nil, fmt.Errorf("create staged SSH config dir for %s: %w", frag.Name, err)
		}

		stagedTarget := filepath.Join(targetDir, fileName)

		err = writeFileAtomic(stagedTarget, []byte(content), 0o600)
		if err != nil {
			return nil, fmt.Errorf("write staged SSH config fragment %s: %w", frag.Name, err)
		}

		err = placeSymlink(linkPath, stagedTarget)
		if err != nil {
			return nil, fmt.Errorf("link SSH config fragment %s: %w", frag.Name, err)
		}

		links = append(links, MaterializedLink{Link: linkPath, Target: stagedTarget})
	}

	return links, nil
}

// EnsureSSHConfigInclude ensures ~/.ssh (0700) and ~/.ssh/config (0600) exist
// and contain the managed Include directive for includePattern.
func EnsureSSHConfigInclude(configPath, includePattern string) error {
	err := ensurePrivateDir(filepath.Dir(configPath))
	if err != nil {
		return fmt.Errorf("prepare SSH directory: %w", err)
	}

	info, statErr := os.Lstat(configPath)
	if statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("SSH config path %s must not be a symbolic link", configPath)
		}

		if info.Mode().Perm()&0o022 != 0 {
			_ = os.Chmod(configPath, info.Mode().Perm()&^0o077)
		}
	}

	data, err := os.ReadFile(configPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read file: %w", err)
	}

	managedBlock := "# rc: managed SSH Credential fragments\nHost *\n  Include " + includePattern + "\n"
	if strings.Contains(string(data), managedBlock) {
		return nil
	}

	file, err := os.OpenFile(configPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open file: %w", err)
	}

	defer func() { _ = file.Close() }()

	prefix := ""
	if len(data) > 0 && data[len(data)-1] != '\n' {
		prefix = "\n"
	}

	_, err = file.WriteString(prefix + managedBlock)
	if err != nil {
		return fmt.Errorf("write string: %w", err)
	}

	err = file.Chmod(0o600)
	if err != nil {
		return fmt.Errorf("chmod: %w", err)
	}

	err = file.Sync()
	if err != nil {
		return fmt.Errorf("sync: %w", err)
	}

	return nil
}

func placeSymlink(linkPath, target string) error {
	info, err := os.Lstat(linkPath)
	if err == nil {
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			// Replace existing managed or stale symlink.
		case info.Mode().IsRegular() && info.Size() == 0:
			// NOTICE: prior Workspace Pods using Secret SubPath mounts leave
			// 0-byte regular stub files on persistent Home PVCs. Replacing
			// empty stubs allows seamless upgrade without clobbering real user
			// files.
		default:
			return fmt.Errorf("target %s already exists and is not a symbolic link", linkPath)
		}

		err = os.Remove(linkPath)
		if err != nil {
			return fmt.Errorf("remove existing target %s: %w", linkPath, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("lstat %s: %w", linkPath, err)
	}

	err = os.Symlink(target, linkPath)
	if err != nil {
		return fmt.Errorf("symlink %s: %w", linkPath, err)
	}

	return nil
}

func pruneLinks(homeDir string, desired map[string]bool) error {
	statePath := filepath.Join(homeDir, managedStateRelPath)

	data, err := os.ReadFile(statePath)
	if err == nil {
		var prev managedState
		if json.Unmarshal(data, &prev) == nil {
			for _, link := range prev.Links {
				if desired[link] {
					continue
				}

				info, statErr := os.Lstat(link)
				if statErr == nil && info.Mode()&os.ModeSymlink != 0 {
					_ = os.Remove(link)
				}
			}
		}

		if len(desired) == 0 {
			_ = os.Remove(statePath)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read managed credentials state: %w", err)
	}

	// Also sweep any stale rc_workspace_*.conf symlinks in ~/.ssh/config.d so
	// OpenSSH Include never trips on a dangling symlink even if state was lost.
	fragmentDir := filepath.Join(homeDir, ".ssh", "config.d")

	entries, err := os.ReadDir(fragmentDir)
	if err == nil {
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasPrefix(name, credwire.WorkspaceSSHConfigPrefix) || !strings.HasSuffix(name, ".conf") {
				continue
			}

			full := filepath.Join(fragmentDir, name)
			if desired[full] {
				continue
			}

			info, statErr := os.Lstat(full)
			if statErr == nil && info.Mode()&os.ModeSymlink != 0 {
				_ = os.Remove(full)
			}
		}
	}

	return nil
}

func saveManagedState(homeDir string, links []MaterializedLink) error {
	statePath := filepath.Join(homeDir, managedStateRelPath)

	if len(links) == 0 {
		_ = os.Remove(statePath)
		return nil
	}

	state := managedState{Links: make([]string, 0, len(links))}
	for _, l := range links {
		state.Links = append(state.Links, l.Link)
	}

	slices.Sort(state.Links)

	err := ensurePrivateDir(filepath.Dir(statePath))
	if err != nil {
		return fmt.Errorf("prepare managed credentials state dir: %w", err)
	}

	encoded, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("encode managed credentials state: %w", err)
	}

	return writeFileAtomic(statePath, encoded, 0o600)
}

func ensureParentDirForTarget(homeDir, dir string) error {
	err := os.MkdirAll(dir, 0o700)
	if err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}

	if homeDir == "" {
		return nil
	}

	cleanHome := filepath.Clean(homeDir)
	for _, sensitive := range []string{
		filepath.Join(cleanHome, ".ssh"),
		filepath.Join(cleanHome, ".ssh", "config.d"),
		filepath.Join(cleanHome, ".gnupg"),
	} {
		if dir == sensitive || strings.HasPrefix(dir, sensitive+string(filepath.Separator)) {
			_ = os.Chmod(sensitive, 0o700)
		}
	}

	return nil
}

func ensurePrivateDir(dir string) error {
	err := os.MkdirAll(dir, 0o700)
	if err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}

	err = os.Chmod(dir, 0o700)
	if err != nil {
		return fmt.Errorf("chmod %s: %w", dir, err)
	}

	return nil
}

func writeFileAtomic(target string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(target)

	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}

	tmpName := tmp.Name()
	success := false

	defer func() {
		if !success {
			_ = os.Remove(tmpName)
		}
	}()

	err = tmp.Chmod(mode)
	if err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file: %w", err)
	}

	_, err = tmp.Write(data)
	if err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}

	err = tmp.Close()
	if err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}

	err = os.Rename(tmpName, target)
	if err != nil {
		return fmt.Errorf("rename temp file to %s: %w", target, err)
	}

	success = true

	return nil
}

func safeRelChild(root, rel string) (string, error) {
	if rel == "" || filepath.IsAbs(rel) {
		return "", fmt.Errorf("path %q must be relative", rel)
	}

	cleanRoot := filepath.Clean(root)
	joined := filepath.Clean(filepath.Join(cleanRoot, rel))

	if joined == cleanRoot || !strings.HasPrefix(joined, cleanRoot+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes root", rel)
	}

	return joined, nil
}
