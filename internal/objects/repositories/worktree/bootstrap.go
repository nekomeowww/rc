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

// This file defines the deferred Git initialization shared by Worktree and
// Workspace controllers.

package worktree

import (
	"crypto/sha256"
	"fmt"
	"path"
	"strings"

	"k8s.io/apimachinery/pkg/types"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/common/lifecycle"
)

const (
	containerNamePrefix = "rc-worktree-"
	// EagerLabel opts a generated-for Worktree into the ordinary bootstrap Job.
	// Workspace mount uses this mode so checkout failure is known before an
	// existing runtime is disrupted.
	EagerLabel = metadata.LabelWorktreeEagerBootstrap
	// BootstrapRetryAnnotation carries an opaque token requesting a new
	// bootstrap attempt after BootstrapFailed.
	BootstrapRetryAnnotation = metadata.AnnotationWorktreeBootstrapRetry
	volumeRootMountPath      = "/mnt/rc/worktrees"
)

// BootstrapRetryToken returns the normalized bootstrap-retry token on worktree.
func BootstrapRetryToken(worktree *repositoriesv1alpha1.Worktree) string {
	if worktree == nil {
		return ""
	}

	return strings.TrimSpace(worktree.Annotations[BootstrapRetryAnnotation])
}

// BootstrapRetryPending reports whether worktree carries a bootstrap-retry
// token that the controller has not yet recorded in status.observedBootstrapRetry.
func BootstrapRetryPending(worktree *repositoriesv1alpha1.Worktree) (string, bool) {
	token := BootstrapRetryToken(worktree)
	if token == "" || worktree.Status.ObservedBootstrapRetry == token {
		return "", false
	}

	return token, true
}

// VolumeRootMountPath returns the stable container path for a Worktree child
// volume.
func VolumeRootMountPath(name string) string {
	return path.Join(volumeRootMountPath, name)
}

// NativeWorktreeMountPath returns the linked-worktree path used by Worktrees
// created before rc initialized isolated checkouts in the child-volume root.
func NativeWorktreeMountPath(name string) string {
	return path.Join(VolumeRootMountPath(name), "worktree", name)
}

// Deferred reports whether a generated Worktree can initialize its branch in
// the consuming Workspace runtime instead of a separate bootstrap Job.
func Deferred(worktree *repositoriesv1alpha1.Worktree) bool {
	return worktree.Labels[GeneratedForLabel] != "" &&
		worktree.Labels[EagerLabel] != "true" &&
		worktree.Spec.Branch != "" &&
		worktree.Spec.ResetBranch == "" &&
		worktree.Spec.Ref == "" &&
		!worktree.Spec.Detach &&
		!worktree.Spec.Orphan &&
		!worktree.Spec.NoCheckout &&
		!worktree.Spec.Lock
}

// ContainerName returns the stable init-container name observed by the
// Worktree controller.
func ContainerName(namespace, name string, uid types.UID) string {
	identity := string(uid)
	if identity == "" {
		identity = namespace + "/" + name
	}

	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(identity)))[:12]

	return containerNamePrefix + digest
}

// Action checks out a generated branch idempotently in a cloned Repository
// root. It is safe to repeat when a runtime Pod is replaced.
func Action(branch, workingDirectory string) lifecycle.Action {
	return lifecycle.Action{
		Command:          []string{"/bin/sh", "-ceu", generatedCheckoutScript, "worktree-bootstrap", branch},
		WorkingDirectory: workingDirectory,
	}
}

// WindowsAction initializes a cloned repository in the Windows runtime layer.
// It preserves dirty files when the requested branch is already selected and
// explicitly checks native command exit codes (PowerShell does not do so).
func WindowsAction(branch, workingDirectory string) lifecycle.Action {
	quotedBranch := "'" + strings.ReplaceAll(branch, "'", "''") + "'"

	return lifecycle.Action{WorkingDirectory: workingDirectory, Script: `
$ErrorActionPreference = 'Stop'
$branch = ` + quotedBranch + `
$current = & git symbolic-ref --quiet --short HEAD
if ($LASTEXITCODE -ne 0 -and $LASTEXITCODE -ne 1) { throw 'Cannot read current Git branch' }
if ($current -ne $branch) {
  & git show-ref --verify --quiet "refs/heads/$branch"
  if ($LASTEXITCODE -eq 0) { & git checkout $branch }
  elseif ($LASTEXITCODE -eq 1) { & git checkout -b $branch }
  else { throw 'Cannot inspect Git branch' }
  if ($LASTEXITCODE -ne 0) { throw 'Git checkout failed' }
}
& git rev-parse --verify HEAD
if ($LASTEXITCODE -ne 0) { throw 'Git HEAD verification failed' }
`}
}

//nolint:dupword // Each fi closes its own if. Without this comment, "make lint-fix" deletes the second one as a duplicate word.
const generatedCheckoutScript = `
current="$(git -c safe.directory="$PWD" symbolic-ref --quiet --short HEAD || true)"
if [ "$current" != "$1" ]; then
  if git -c safe.directory="$PWD" show-ref --verify --quiet "refs/heads/$1"; then
    git -c safe.directory="$PWD" checkout "$1"
  else
    git -c safe.directory="$PWD" checkout -b "$1"
  fi
fi
git -c safe.directory="$PWD" rev-parse --verify HEAD
`
