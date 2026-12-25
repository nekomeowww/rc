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

package s3archive_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
	"github.com/nekomeowww/rc/internal/objects/workspaces/archive/s3archive"
)

func TestNewFromConfig(t *testing.T) {
	t.Parallel()

	t.Run("returns no client without a credential source", func(t *testing.T) {
		t.Parallel()

		client, err := s3archive.NewFromConfig(t.Context(), archiveobj.Config{DefaultRegion: "us-west-2"})
		require.NoError(t, err)
		require.Nil(t, client)
	})

	t.Run("rejects a role and static credentials together", func(t *testing.T) {
		t.Parallel()

		_, err := s3archive.NewFromConfig(t.Context(), archiveobj.Config{
			AccessRoleARN:         "arn:aws:iam::123456789012:role/archive",
			StaticAccessKeyID:     "access",
			StaticSecretAccessKey: "secret",
		})
		require.ErrorContains(t, err, "not both")
	})
}
