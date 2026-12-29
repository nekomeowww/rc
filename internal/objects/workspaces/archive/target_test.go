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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

func TestResolveTarget(t *testing.T) {
	t.Parallel()

	cfg := Config{
		DefaultBucket: testBucket,
		DefaultRegion: testRegion,
	}
	ws := &workspacesv1alpha1.Workspace{
		Name:      "workspace",
		Namespace: "team",
	}
	target := cfg.ResolveTarget(ws)
	assert.Equal(t, "default/team/workspace", target.Prefix)
	assert.Empty(t, target.SnapshotID)

	ws.Spec.Storage = &workspacesv1alpha1.PersistentStorageSpec{
		Archive: &workspacesv1alpha1.StorageArchiveSpec{
			Prefix: "///",
			S3: &workspacesv1alpha1.S3ArchiveTarget{
				Bucket: "override",
			},
		},
	}
	target.Bucket = "override"
	assert.Equal(t, target, cfg.ResolveTarget(ws))
}

func TestTargetEndpointAndValidation(t *testing.T) {
	t.Parallel()

	ws := &workspacesv1alpha1.Workspace{
		Name:      "dev-ws",
		Namespace: "team-a",
		UID:       types.UID("uid-123"),
		Spec: workspacesv1alpha1.WorkspaceSpec{
			Storage: &workspacesv1alpha1.PersistentStorageSpec{
				Archive: &workspacesv1alpha1.StorageArchiveSpec{
					Enabled: true,
					Prefix:  "/custom/prefix/",
				},
			},
		},
		Status: workspacesv1alpha1.WorkspaceStatus{
			StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
				SnapshotID: Ext4BlockSnapshotPrefix + "snap-01",
			},
		},
	}

	cfg := Config{
		ClusterName:        "cluster-1",
		DefaultBucket:      testBucket,
		DefaultRegion:      testRegion,
		Endpoint:           "http://s3.internal:9000/",
		RepoPasswordSecret: "top-secret",
	}

	target := cfg.ResolveTarget(ws)
	require.NoError(t, target.Validate())
	assert.Equal(t, testBucket, target.Bucket)
	assert.Equal(t, testRegion, target.Region)
	assert.Equal(t, "custom/prefix", target.Prefix)
	assert.Equal(t, Ext4BlockSnapshotPrefix+"snap-01", target.SnapshotID)

	host, tlsDisabled := target.NormalizedEndpoint()
	assert.Equal(t, "s3.internal:9000", host)
	assert.True(t, tlsDisabled)
	assert.Equal(t, "http://s3.internal:9000", target.EndpointURL())

	httpsTarget := Target{
		Bucket:   testBucket,
		Endpoint: "HTTPS://s3.example.test/",
	}
	httpsHost, httpsDisabled := httpsTarget.NormalizedEndpoint()
	assert.Equal(t, "s3.example.test", httpsHost)
	assert.False(t, httpsDisabled)
	assert.Equal(t, "https://s3.example.test", httpsTarget.EndpointURL())

	upperHTTP := Target{
		Bucket:   testBucket,
		Endpoint: "  HTTP://s3.internal:9000/  ",
	}
	upperHost, upperDisabled := upperHTTP.NormalizedEndpoint()
	assert.Equal(t, "s3.internal:9000", upperHost)
	assert.True(t, upperDisabled)
	assert.Equal(t, "http://s3.internal:9000", upperHTTP.EndpointURL())

	assert.Empty(t, (Target{}).EndpointURL())
	require.Error(t, (Target{}).Validate())

	pass1, err := cfg.DeriveRepoPassword(ws)
	require.NoError(t, err)

	pass2, err := cfg.DeriveRepoPassword(ws)
	require.NoError(t, err)
	assert.Equal(t, pass1, pass2)
	assert.Len(t, pass1, 64)

	_, err = (Config{}).DeriveRepoPassword(ws)
	require.Error(t, err)
}
