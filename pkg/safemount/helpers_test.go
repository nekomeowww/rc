//go:build linux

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

package safemount

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func requireMounts(t *testing.T) {
	t.Helper()

	if mountSkipReason != "" {
		t.Skip(mountSkipReason)
	}
}

// realRoot reports whether the tests run as root in the initial user
// namespace, where IDs other than the caller's are mapped.
func realRoot() bool {
	return os.Getenv(namespaceEnv) == "root"
}

func mountTmpfs(t *testing.T, dir string) {
	t.Helper()
	requireMounts(t)

	require.NoError(t, unix.Mount("tmpfs", dir, "tmpfs", 0, "mode=0755"))
	t.Cleanup(func() { _ = unix.Unmount(dir, unix.MNT_DETACH) })
}

func openRoot(t *testing.T, path string) *Dir {
	t.Helper()

	dir, err := OpenRoot(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = dir.Close() })

	return dir
}

func deviceOf(t *testing.T, path string) uint64 {
	t.Helper()

	var st unix.Stat_t
	require.NoError(t, unix.Stat(path, &st))

	return uint64(st.Dev) //nolint:unconvert // st.Dev is uint32 on some GOARCH values.
}

func isMounted(t *testing.T, path string) bool {
	t.Helper()

	dir := openRoot(t, path)
	mounted, err := dir.IsMountPoint()
	require.NoError(t, err)

	return mounted
}
