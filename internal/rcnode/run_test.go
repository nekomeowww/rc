//go:build !windows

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

package rcnode

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"
)

// ROOT CAUSE:
//
// When ctx ended before the Pod cache synced, the controller member of the
// errgroup returned groupCtx.Err(), so a SIGTERM during startup made Run
// fail with "context canceled" and rc-node exit non-zero.
//
// The member now returns nil; a member that failed reports its own error.
func TestRun(t *testing.T) {
	t.Parallel()

	t.Run("returns nil when ctx ends before the cache syncs", func(t *testing.T) {
		t.Parallel()

		//nolint:usetesting // macOS t.TempDir() paths can exceed the 104-byte sun_path limit.
		socketDir, err := os.MkdirTemp("", "rcnode")
		require.NoError(t, err)
		t.Cleanup(func() { _ = os.RemoveAll(socketDir) })

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		err = Run(ctx, Config{
			NodeName:    "node-a",
			CSIEndpoint: "unix://" + filepath.Join(socketDir, "csi.sock"),
			KubeletDir:  t.TempDir(),
			StateDir:    t.TempDir(),
			CRIEndpoint: "unix://" + filepath.Join(socketDir, "cri.sock"),
			RESTConfig:  &rest.Config{Host: "https://192.0.2.1:6443"},
			Log:         logr.Discard(),
		})
		require.NoError(t, err)
	})
}
