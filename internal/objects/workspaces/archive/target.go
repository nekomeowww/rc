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

package archive

import (
	"cmp"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"k8s.io/utils/ptr"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

// Target carries all resolved object-store coordinates for one Workspace
// archive or restore operation.
type Target struct {
	Bucket     string
	Region     string
	Prefix     string
	Endpoint   string
	DisableTLS bool
	SnapshotID string
}

// NormalizedEndpoint parses Endpoint with net/url, strips any scheme and
// trailing slash, and returns whether TLS should be disabled.
func (t Target) NormalizedEndpoint() (string, bool) {
	tlsDisabled := t.DisableTLS
	raw := strings.TrimSpace(t.Endpoint)
	if raw == "" {
		return "", tlsDisabled
	}

	if strings.Contains(raw, "://") {
		parsed, err := url.Parse(raw)
		if err == nil && parsed.Host != "" {
			if strings.EqualFold(parsed.Scheme, "http") {
				tlsDisabled = true
			}

			return strings.TrimRight(parsed.Host+parsed.Path, "/"), tlsDisabled
		}
	}

	return strings.TrimRight(raw, "/"), tlsDisabled
}

// EndpointURL returns the normalized scheme + host endpoint URL, or "" when
// targeting standard AWS S3 endpoints.
func (t Target) EndpointURL() string {
	host, tlsDisabled := t.NormalizedEndpoint()
	if host == "" {
		return ""
	}

	if tlsDisabled {
		return "http://" + host
	}

	return "https://" + host
}

// Validate checks that t contains the minimum required object-store coordinates
// for an archive or restore operation.
func (t Target) Validate() error {
	if strings.TrimSpace(t.Bucket) == "" {
		return errors.New("storage archive bucket is not configured")
	}

	return nil
}

// ResolveTarget resolves the effective bucket, region, prefix, endpoint, and
// snapshot ID for workspace.
func (c Config) ResolveTarget(workspace *workspacesv1alpha1.Workspace) Target {
	storage := ptr.Deref(workspace.Spec.Storage, workspacesv1alpha1.PersistentStorageSpec{})
	spec := ptr.Deref(storage.Archive, workspacesv1alpha1.StorageArchiveSpec{})
	s3 := ptr.Deref(spec.S3, workspacesv1alpha1.S3ArchiveTarget{})

	prefix := strings.Trim(spec.Prefix, "/")
	if prefix == "" {
		prefix = fmt.Sprintf("%s/%s/%s", cmp.Or(c.ClusterName, "default"), workspace.Namespace, workspace.Name)
	}

	return Target{
		Bucket:     cmp.Or(s3.Bucket, c.DefaultBucket),
		Region:     cmp.Or(s3.Region, c.DefaultRegion),
		Prefix:     prefix,
		Endpoint:   c.Endpoint,
		DisableTLS: c.DisableTLS,
		SnapshotID: ptr.Deref(workspace.Status.StorageArchive, workspacesv1alpha1.WorkspaceStorageArchiveStatus{}).SnapshotID,
	}
}

// DeriveRepoPassword derives a per-Workspace Kopia repository password via
// HMAC-SHA256 using RepoPasswordSecret.
func (c Config) DeriveRepoPassword(workspace *workspacesv1alpha1.Workspace) (string, error) {
	if strings.TrimSpace(c.RepoPasswordSecret) == "" {
		return "", errors.New("storage archive repository password secret (RC_ARCHIVE_REPO_PASSWORD_SECRET) is not configured")
	}

	mac := hmac.New(sha256.New, []byte(c.RepoPasswordSecret))
	_, _ = mac.Write([]byte(workspace.Namespace + "/" + workspace.Name + "/" + string(workspace.UID)))

	return hex.EncodeToString(mac.Sum(nil)), nil
}
