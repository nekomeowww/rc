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

package supervisor

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	processwire "github.com/nekomeowww/rc/internal/common/process"
	"golang.org/x/exp/collection/set"
)

type credentialAlias struct {
	target string
	owners set.Set[string]
}

func (process *supervisedProcess) cleanupCredentials() {
	if process.supervisor != nil {
		process.supervisor.mu.Lock()
		process.supervisor.releaseCredentialAliasesLocked(process.processID, process.credentialLinks, process.agentCredentialLink)
		process.supervisor.mu.Unlock()
	}

	_ = os.RemoveAll(process.runtimeDir)
}

func writeCredentialFiles(processDirectory string, files map[string][]byte) error {
	root, err := os.OpenRoot(processDirectory)
	if err != nil {
		return fmt.Errorf("open process credential root: %w", err)
	}

	defer func() { _ = root.Close() }()

	for name, data := range files {
		localName, err := filepath.Localize(name)
		if err != nil {
			return fmt.Errorf("credential path %q must be a portable relative path: %w", name, err)
		}

		err = root.MkdirAll(filepath.Dir(localName), 0o700)
		if err != nil {
			return fmt.Errorf("create credential directory: %w", err)
		}

		err = root.WriteFile(localName, data, 0o600)
		if err != nil {
			return fmt.Errorf("write credential file: %w", err)
		}
	}

	return nil
}

func copyCredentialDirectory(target string, source string) error {
	sourceFS := os.DirFS(source)

	wrapErr := fs.WalkDir(sourceFS, ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		destination, err := safeChildPath(target, filepath.FromSlash(name))
		if err != nil {
			return err
		}

		if entry.IsDir() {
			err := os.MkdirAll(destination, 0o700)
			if err != nil {
				return fmt.Errorf("create private credential directory: %w", err)
			}

			return nil
		}

		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("inspect credential file: %w", err)
		}

		if !info.Mode().IsRegular() {
			return fmt.Errorf("credential path %q is not a regular file", name)
		}

		data, err := fs.ReadFile(sourceFS, name)
		if err != nil {
			return fmt.Errorf("read credential file: %w", err)
		}

		err = os.WriteFile(destination, data, 0o600)
		if err != nil {
			return fmt.Errorf("write private credential file: %w", err)
		}

		return nil
	})
	if wrapErr != nil {
		return fmt.Errorf("walk dir: %w", wrapErr)
	}

	return nil
}

func (supervisor *Supervisor) prepareCredentialAliases(processID string, processDirectory string, credentialsRoot string, files map[string][]byte) ([]string, error) {
	if credentialsRoot == "" {
		return nil, nil
	}

	err := os.MkdirAll(credentialsRoot, 0o700)
	if err != nil {
		return nil, fmt.Errorf("create generic credentials root: %w", err)
	}

	credentialNames := make(set.Set[string])
	links := make([]string, 0)

	for name := range files {
		parts := strings.Split(filepath.ToSlash(name), "/")
		if len(parts) >= 2 && parts[0] == "credentials" {
			credentialNames.Insert(parts[1])
		}
	}

	for name := range credentialNames {
		source, err := safeChildPath(processDirectory, filepath.Join("credentials", name))
		if err != nil {
			return nil, err
		}

		link, err := safeChildPath(credentialsRoot, name)
		if err != nil {
			return nil, err
		}

		target := filepath.Join(filepath.Dir(credentialsRoot), "credential-sets", name)

		err = supervisor.claimCredentialAliasLocked(processID, link, target, func() error {
			err := os.RemoveAll(target)
			if err != nil {
				return fmt.Errorf("remove all: %w", err)
			}

			err = copyCredentialDirectory(target, source)
			if err != nil {
				_ = os.RemoveAll(target)
				return err
			}

			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("project generic credential directory: %w", err)
		}

		links = append(links, link)
	}

	return links, nil
}

func (supervisor *Supervisor) prepareCredentialMounts(processID string, processDirectory string, mounts []processwire.CredentialMount) ([]string, error) {
	links := make([]string, 0, len(mounts))

	completed := false

	defer func() {
		if !completed {
			supervisor.releaseCredentialAliasesLocked(processID, links, "")
		}
	}()

	for _, mount := range mounts {
		source, err := safeChildPath(processDirectory, mount.Source)
		if err != nil {
			return nil, fmt.Errorf("resolve credential mount source: %w", err)
		}

		if !filepath.IsAbs(mount.Target) || filepath.Clean(mount.Target) != mount.Target || mount.Target == string(filepath.Separator) {
			return nil, fmt.Errorf("credential mount target %q must be a clean absolute file path", mount.Target)
		}

		sourceData, err := os.ReadFile(source)
		if err != nil {
			return nil, fmt.Errorf("read credential mount source %s: %w", mount.Target, err)
		}

		if supervisor.aliases[mount.Target] == nil {
			info, statErr := os.Lstat(mount.Target)
			if statErr == nil && isPrivateOwnedRegularFile(info) {
				existingData, readErr := os.ReadFile(mount.Target)
				if readErr == nil && bytes.Equal(existingData, sourceData) {
					continue
				}
			}
		}

		err = os.MkdirAll(filepath.Dir(mount.Target), 0o700)
		if err != nil {
			return nil, fmt.Errorf("create credential mount directory: %w", err)
		}

		sum := sha256.Sum256([]byte(mount.Target))
		targetDirectory := filepath.Join(filepath.Dir(processDirectory), "credential-mounts", hex.EncodeToString(sum[:10]))

		target, err := safeChildPath(targetDirectory, filepath.Base(mount.Target))
		if err != nil {
			return nil, err
		}

		err = supervisor.claimCredentialAliasLocked(processID, mount.Target, target, func() error {
			err = os.MkdirAll(filepath.Dir(target), 0o700)
			if err != nil {
				return fmt.Errorf("mkdir all: %w", err)
			}

			return os.WriteFile(target, sourceData, 0o600)
		})
		if err != nil {
			return nil, fmt.Errorf("project credential file to %s: %w", mount.Target, err)
		}

		links = append(links, mount.Target)
	}

	completed = true

	return links, nil
}

func (supervisor *Supervisor) prepareAgentHome(processID string, processDirectory string, agentHome string, files map[string][]byte) (string, error) {
	if agentHome == "" {
		return "", nil
	}

	err := os.MkdirAll(agentHome, 0o700)
	if err != nil {
		return "", fmt.Errorf("create Agent home: %w", err)
	}

	if _, ok := files["agent/auth.json"]; !ok {
		return "", nil
	}

	source := filepath.Join(processDirectory, "agent", "auth.json")
	link := filepath.Join(agentHome, "auth.json")
	sum := sha256.Sum256([]byte(agentHome))

	target := filepath.Join(filepath.Dir(processDirectory), "agent-credentials", hex.EncodeToString(sum[:10]), "auth.json")

	err = supervisor.claimCredentialAliasLocked(processID, link, target, func() error {
		data, err := os.ReadFile(source)
		if err != nil {
			return fmt.Errorf("read file: %w", err)
		}

		err = os.MkdirAll(filepath.Dir(target), 0o700)
		if err != nil {
			return fmt.Errorf("mkdir all: %w", err)
		}

		return os.WriteFile(target, data, 0o600)
	})
	if err != nil {
		return "", fmt.Errorf("project Agent credential: %w", err)
	}

	return link, nil
}

func (supervisor *Supervisor) claimCredentialAliasLocked(processID string, link string, target string, prepare func() error) error {
	if existing := supervisor.aliases[link]; existing != nil {
		existing.owners.Insert(processID)
		return nil
	}

	info, err := os.Lstat(link)
	if err == nil {
		if info.Mode()&os.ModeSymlink == 0 {
			return errors.New("credential projection target " + link + " already exists and is not a symbolic link")
		}

		err := os.Remove(link)
		if err != nil {
			return fmt.Errorf("remove: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return fmt.Errorf("lstat: %w", err)
		}

		return nil
	}

	err = prepare()
	if err != nil {
		return err
	}

	err = os.Symlink(target, link)
	if err != nil {
		_ = os.RemoveAll(target)
		return fmt.Errorf("symlink: %w", err)
	}

	supervisor.aliases[link] = &credentialAlias{target: target, owners: set.Of[string](processID)}

	return nil
}

func (supervisor *Supervisor) releaseCredentialAliasesLocked(processID string, credentialLinks []string, agentCredentialLink string) {
	links := append([]string(nil), credentialLinks...)
	if agentCredentialLink != "" {
		links = append(links, agentCredentialLink)
	}

	for _, link := range links {
		alias := supervisor.aliases[link]
		if alias == nil {
			continue
		}

		alias.owners.Delete(processID)

		if len(alias.owners) != 0 {
			continue
		}

		target, err := os.Readlink(link)
		if err == nil && target == alias.target {
			_ = os.Remove(link)
		}

		_ = os.RemoveAll(alias.target)

		delete(supervisor.aliases, link)
	}
}

func safeChildPath(parent string, name string) (string, error) {
	path := filepath.Join(parent, name)

	relative, err := filepath.Rel(parent, path)
	if err != nil || relative == ".." || filepath.IsAbs(relative) || len(relative) >= 3 && relative[:3] == ".."+string(filepath.Separator) {
		return "", fmt.Errorf("credential path %q escapes process directory", name)
	}

	return path, nil
}
