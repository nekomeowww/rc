//go:build ignore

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

package main

import (
	"log"

	"github.com/nekomeowww/rc/pkg/cfval/cfvalgen"
)

// Only non-secret archive settings may enter the manager document.
func main() {
	const archive = "github.com/nekomeowww/rc/internal/objects/workspaces/archive.Config"
	const manager = "github.com/nekomeowww/rc/internal/managerconfig."
	err := cfvalgen.Write(cfvalgen.Config{
		Projects: []cfvalgen.Projection{
			{
				Name: "projectKopiaEnvironment",
				From: archive,
				To:   manager + "KopiaConfig",
				Fields: []cfvalgen.Mapping{
					{To: "Image", From: "KopiaImage", When: "RC_ARCHIVE_KOPIA_IMAGE"},
					{To: "ContentCacheMB", From: "KopiaContentCacheMB", When: "RC_ARCHIVE_KOPIA_CONTENT_CACHE_MB"},
					{To: "MetadataCacheMB", From: "KopiaMetadataCacheMB", When: "RC_ARCHIVE_KOPIA_METADATA_CACHE_MB"},
				},
			},
			{
				Name: "projectArchiveEnvironment",
				From: archive,
				To:   manager + "StorageArchiveConfig",
				Fields: []cfvalgen.Mapping{
					{To: "ClusterName", When: "RC_ARCHIVE_CLUSTER_NAME"},
					{To: "Bucket", From: "DefaultBucket", When: "RC_ARCHIVE_S3_BUCKET"},
					{To: "Region", From: "DefaultRegion", When: "RC_ARCHIVE_AWS_REGION"},
					{To: "Endpoint", When: "RC_ARCHIVE_S3_ENDPOINT"},
					{To: "DisableTLS", When: "RC_ARCHIVE_S3_DISABLE_TLS"},
					{To: "AccessRoleARN", When: "RC_ARCHIVE_ACCESS_ROLE_ARN"},
					{To: "BlockArchiveImage", When: "RC_ARCHIVE_BLOCK_ARCHIVE_IMAGE"},
					{To: "HoldImage", When: "RC_ARCHIVE_HOLD_IMAGE"},
					{To: "Format", When: "RC_ARCHIVE_FORMAT"},
					{To: "RestoreParallel", When: "RC_ARCHIVE_RESTORE_PARALLEL"},
					{To: "RestoreMode", When: "RC_ARCHIVE_RESTORE_MODE"},
				},
			},
		},
	})
	if err != nil {
		log.Fatal(err)
	}
}
