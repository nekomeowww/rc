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

package worktree

import (
	"strings"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
)

const (
	// BootstrapRetryAnnotation requests a new bootstrap attempt on a Worktree
	// after BootstrapFailed. Prefix the token with BootstrapRetryReclonePrefix
	// to also replace an unused child PVC that has never completed checkout.
	BootstrapRetryAnnotation = metadata.AnnotationWorktreeBootstrapRetry
	// BootstrapRetryReclonePrefix marks a retry token as a full PVC reclone.
	BootstrapRetryReclonePrefix = "reclone:"
)

// BootstrapRetry describes a parsed bootstrap-retry annotation value.
type BootstrapRetry struct {
	// Raw is the full normalized annotation value recorded in
	// status.observedBootstrapRetry and stamped onto retry Jobs/PVCs.
	Raw string
	// Token is the non-empty opaque token portion of Raw.
	Token string
	// Reclone reports whether the retry also requests replacing the child PVC.
	Reclone bool
}

// FormatBootstrapRetry builds the annotation value for a retry request.
func FormatBootstrapRetry(token string, reclone bool) string {
	token = strings.TrimSpace(token)
	if reclone {
		return BootstrapRetryReclonePrefix + token
	}

	return token
}

// ParseBootstrapRetry parses worktree's bootstrap-retry annotation.
func ParseBootstrapRetry(worktree *repositoriesv1alpha1.Worktree) (BootstrapRetry, bool) {
	if worktree == nil {
		return BootstrapRetry{}, false
	}

	raw := strings.TrimSpace(worktree.Annotations[BootstrapRetryAnnotation])
	if raw == "" {
		return BootstrapRetry{}, false
	}

	token, reclone := strings.CutPrefix(raw, BootstrapRetryReclonePrefix)
	token = strings.TrimSpace(token)
	if token == "" {
		return BootstrapRetry{}, false
	}

	return BootstrapRetry{
		Raw:     raw,
		Token:   token,
		Reclone: reclone,
	}, true
}

// PendingBootstrapRetry returns the requested bootstrap retry when it has not
// yet been acted on in status.observedBootstrapRetry.
func PendingBootstrapRetry(worktree *repositoriesv1alpha1.Worktree) (BootstrapRetry, bool) {
	retry, ok := ParseBootstrapRetry(worktree)
	if !ok {
		return BootstrapRetry{}, false
	}

	if worktree.Status.ObservedBootstrapRetry == retry.Raw {
		return BootstrapRetry{}, false
	}

	return retry, true
}
