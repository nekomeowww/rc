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

package utils

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"strings"
)

// imageTagEnv overrides the tag that e2e suites give the images they build.
const imageTagEnv = "E2E_IMAGE_TAG"

// ImageTag returns the tag for images that an e2e suite builds and loads into
// its Kind cluster. It is the checkout's short commit SHA, with a hash of the
// uncommitted changes appended when the tree is dirty, so two checkouts that
// run e2e at the same time never load each other's image under a shared tag.
// E2E_IMAGE_TAG overrides it. Every Ginkgo process computes the same value,
// because it depends only on the checkout.
//
// It falls back to "v0.0.1" outside a Git checkout. The tag is never "latest",
// so Kind uses the loaded image instead of pulling.
func ImageTag() string {
	if tag := os.Getenv(imageTagEnv); tag != "" {
		return tag
	}

	dir, _ := GetProjectDir()
	git := func(args ...string) (string, error) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.Output()

		return string(out), err
	}

	sha, err := git("rev-parse", "--short=12", "HEAD")
	if err != nil {
		return "v0.0.1"
	}

	tag := strings.TrimSpace(sha)

	status, err := git("status", "--porcelain")
	if err != nil || strings.TrimSpace(status) == "" {
		return tag
	}

	diff, _ := git("diff", "HEAD")
	sum := sha256.Sum256([]byte(status + diff))

	return tag + "-dirty-" + hex.EncodeToString(sum[:])[:8]
}
