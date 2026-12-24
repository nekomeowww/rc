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
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	sshIdentityFilePlaceholder   = "${identityFile}"
	sshKnownHostsFilePlaceholder = "${knownHostsFile}"
)

func (supervisor *Supervisor) prepareSSHConfig(processID string, processDirectory string, credentialsRoot string, configPath string, fragments map[string]string) ([]string, error) {
	if len(fragments) == 0 {
		return nil, nil
	}

	if credentialsRoot == "" {
		return nil, errors.New("SSH config fragments require a credentials root")
	}

	if !filepath.IsAbs(configPath) || filepath.Clean(configPath) != configPath || configPath == string(filepath.Separator) {
		return nil, fmt.Errorf("SSH config path %q must be a clean absolute file path", configPath)
	}

	fragmentDirectory := configPath + ".d"

	includePattern := filepath.ToSlash(filepath.Join(fragmentDirectory, "*.conf"))

	err := ensureSSHConfigInclude(configPath, includePattern)
	if err != nil {
		return nil, fmt.Errorf("ensure managed SSH config include: %w", err)
	}

	err = os.MkdirAll(fragmentDirectory, 0o700)
	if err != nil {
		return nil, fmt.Errorf("create managed SSH config fragment directory: %w", err)
	}

	names := make([]string, 0, len(fragments))
	for name := range fragments {
		names = append(names, name)
	}

	slices.Sort(names)
	links := make([]string, 0, len(names))

	completed := false

	defer func() {
		if !completed {
			supervisor.releaseCredentialAliasesLocked(processID, links, "")
		}
	}()

	for _, name := range names {
		if filepath.Base(name) != name || name == "." || name == ".." {
			return nil, fmt.Errorf("SSH config fragment name %q must be one safe path segment", name)
		}

		identityFile := filepath.ToSlash(filepath.Join(credentialsRoot, name, "id"))
		knownHostsFile := filepath.ToSlash(filepath.Join(credentialsRoot, name, "known_hosts"))
		content := strings.ReplaceAll(fragments[name], sshIdentityFilePlaceholder, identityFile)

		content = strings.ReplaceAll(content, sshKnownHostsFilePlaceholder, knownHostsFile)

		if !strings.HasSuffix(content, "\n") {
			content += "\n"
		}

		link := filepath.Join(fragmentDirectory, "rc-"+name+".conf")
		sum := sha256.Sum256([]byte(link))
		targetDirectory := filepath.Join(filepath.Dir(processDirectory), "ssh-config-fragments", hex.EncodeToString(sum[:10]))

		target := filepath.Join(targetDirectory, filepath.Base(link))

		err := supervisor.claimCredentialAliasLocked(processID, link, target, func() error {
			err := os.MkdirAll(targetDirectory, 0o700)
			if err != nil {
				return fmt.Errorf("mkdir all: %w", err)
			}

			return os.WriteFile(target, []byte(content), 0o600)
		})
		if err != nil {
			return nil, fmt.Errorf("project SSH config fragment %s: %w", name, err)
		}

		links = append(links, link)
	}

	completed = true

	return links, nil
}

func ensureSSHConfigInclude(configPath string, includePattern string) error {
	err := os.MkdirAll(filepath.Dir(configPath), 0o700)
	if err != nil {
		return fmt.Errorf("mkdir all: %w", err)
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

	wrapErr := file.Sync()
	if wrapErr != nil {
		return fmt.Errorf("sync: %w", wrapErr)
	}

	return nil
}
