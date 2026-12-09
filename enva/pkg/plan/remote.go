package plan

import (
	"bufio"
	"bytes"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// scpRemote matches the scp-like form of an SSH remote, such as
// "git@example.com:group/app.git".
// Reference: https://git-scm.com/docs/git-clone#_git_urls
var scpRemote = regexp.MustCompile(`^(?:[^@/]+@)?([^:/]+):([^/].*)$`)

// ReadRemote returns the normalized URL of the origin remote of the git
// checkout in dir, such as "example.com/group/app": the host, lower case
// and without a port or credentials, and the path without ".git". It
// returns an empty string when the checkout has no origin, or its origin
// is a local path, so its artifacts belong to this checkout alone.
//
// It reads the git configuration itself and never runs git. A worktree's
// .git file is followed to the configuration of the repository it belongs
// to.
//
// NOTICE: an SSH host alias, such as "work:group/app.git", is kept as
// written, since resolving it needs the SSH configuration of whoever
// cloned the repository.
func ReadRemote(dir string) (string, error) {
	gitDir := filepath.Join(dir, ".git")

	info, err := os.Stat(gitDir)
	if err != nil {
		return "", fmt.Errorf("stat: %w", err)
	}

	if !info.IsDir() {
		gitDir, err = readGitPointer(dir, gitDir, "gitdir: ")
		if err != nil {
			return "", err
		}

		common, err := readGitPointer(gitDir, filepath.Join(gitDir, "commondir"), "")
		if err == nil {
			gitDir = common
		} else if !os.IsNotExist(err) {
			return "", err
		}
	}

	config, err := os.ReadFile(filepath.Join(gitDir, "config"))
	if err != nil {
		return "", fmt.Errorf("read file: %w", err)
	}

	var section string

	scanner := bufio.NewScanner(bytes.NewReader(config))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "[") {
			section = line
			continue
		}

		key, value, ok := strings.Cut(line, "=")
		if !ok || section != `[remote "origin"]` || !strings.EqualFold(strings.TrimSpace(key), "url") {
			continue
		}

		return normalizeRemote(strings.Trim(strings.TrimSpace(value), `"`)), nil
	}

	err = scanner.Err()
	if err != nil {
		return "", fmt.Errorf("read git config: %w", err)
	}

	return "", nil
}

// readGitPointer returns the path the file at name points to after
// prefix, such as the "gitdir: " line of a worktree's .git file, resolved
// against base when it is relative.
func readGitPointer(base, name, prefix string) (string, error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return "", fmt.Errorf("read file: %w", err)
	}

	target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), prefix)
	if !ok {
		return "", fmt.Errorf("%s does not start with %q", name, prefix)
	}

	if !filepath.IsAbs(target) {
		target = filepath.Join(base, target)
	}

	return target, nil
}

// normalizeRemote returns the remote URL raw as host and path, or an empty
// string for a local path. See ReadRemote.
func normalizeRemote(raw string) string {
	host, repoPath := "", ""

	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme == "file" {
			return ""
		}

		host, repoPath = u.Hostname(), u.Path
	} else if m := scpRemote.FindStringSubmatch(raw); m != nil && !filepath.IsAbs(raw) {
		host, repoPath = m[1], m[2]
	}

	if host == "" {
		return ""
	}

	repoPath = strings.TrimSuffix(strings.Trim(repoPath, "/"), ".git")

	return strings.ToLower(host) + "/" + repoPath
}
