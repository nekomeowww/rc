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
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/rckube/dockerlazy"
	"github.com/nekomeowww/rc/pkg/blockdev"
)

const testMountBlockDevice = "/dev/rc-block-home"

func TestMountBlockRunnerLifecycle(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	readyFile := filepath.Join(dir, ".rc-mount-home-ready")
	mountPath := filepath.Join(dir, "agent")

	ctx, cancel := context.WithCancel(context.Background())

	var (
		mountedOpts   blockdev.Ext4Options
		unmountedPath string
	)

	runner := &mountBlockRunner{
		opts: mountBlockOptions{
			blockDevice: testMountBlockDevice,
			mountPath:   mountPath,
			readyFile:   readyFile,
			uid:         1000,
			gid:         1000,
		},
		mountFn: func(_ context.Context, opts blockdev.Ext4Options) error {
			mountedOpts = opts
			return nil
		},
		unmountFn: func(p string) error {
			unmountedPath = p
			return nil
		},
		removeFile: os.Remove,
	}

	done := make(chan error, 1)
	go func() {
		done <- runner.run(ctx)
	}()

	require.Eventually(t, func() bool {
		_, err := os.Stat(readyFile)
		return err == nil
	}, blockdev.DefaultUnmountTimeout, dockerlazy.DefaultPollInterval, "ready file should be written after mount")

	cancel()
	require.NoError(t, <-done)

	assert.Equal(t, testMountBlockDevice, mountedOpts.DevicePath)
	assert.Equal(t, mountPath, mountedOpts.MountPath)
	assert.Equal(t, 1000, mountedOpts.UID)
	assert.Equal(t, 1000, mountedOpts.GID)
	assert.Equal(t, mountPath, unmountedPath)

	_, err := os.Stat(readyFile)
	assert.True(t, os.IsNotExist(err), "ready file should be removed on shutdown")
}

func TestMountBlockRunnerMountFailure(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	readyFile := filepath.Join(dir, ".rc-mount-home-ready")
	unmountCalled := false

	runner := &mountBlockRunner{
		opts: mountBlockOptions{
			blockDevice: testMountBlockDevice,
			mountPath:   filepath.Join(dir, "agent"),
			readyFile:   readyFile,
		},
		mountFn: func(_ context.Context, _ blockdev.Ext4Options) error {
			return errors.New("mkfs failed")
		},
		unmountFn: func(_ string) error {
			unmountCalled = true
			return nil
		},
		removeFile: os.Remove,
	}

	err := runner.run(context.Background())
	require.Error(t, err)
	require.EqualError(t, err, "mkfs failed")
	assert.False(t, unmountCalled)

	_, statErr := os.Stat(readyFile)
	assert.True(t, os.IsNotExist(statErr))
}

func TestMountBlockRunnerInstallDir(t *testing.T) {
	t.Parallel()

	t.Run("InstallsBeforeMountingAndWritingReadyFile", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		readyFile := filepath.Join(dir, ".rc-mount-home-ready")
		installDir := filepath.Join(dir, "bin")

		ctx, cancel := context.WithCancel(context.Background())

		var events []string

		runner := &mountBlockRunner{
			opts: mountBlockOptions{
				blockDevice: testMountBlockDevice,
				mountPath:   filepath.Join(dir, "agent"),
				readyFile:   readyFile,
				installDir:  installDir,
			},
			installFn: func(targetDir string) error {
				assert.Equal(t, installDir, targetDir)

				events = append(events, "install")

				return nil
			},
			mountFn: func(_ context.Context, _ blockdev.Ext4Options) error {
				events = append(events, "mount")
				return nil
			},
			unmountFn: func(_ string) error {
				events = append(events, "unmount")
				return nil
			},
			removeFile: os.Remove,
		}

		done := make(chan error, 1)
		go func() {
			done <- runner.run(ctx)
		}()

		require.Eventually(t, func() bool {
			_, err := os.Stat(readyFile)
			return err == nil
		}, blockdev.DefaultUnmountTimeout, dockerlazy.DefaultPollInterval)

		cancel()
		require.NoError(t, <-done)
		assert.Equal(t, []string{"install", "mount", "unmount"}, events)
	})

	t.Run("InstallFailureAbortsBeforeMount", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		readyFile := filepath.Join(dir, ".rc-mount-home-ready")
		mountCalled := false

		runner := &mountBlockRunner{
			opts: mountBlockOptions{
				blockDevice: testMountBlockDevice,
				mountPath:   filepath.Join(dir, "agent"),
				readyFile:   readyFile,
				installDir:  filepath.Join(dir, "bin"),
			},
			installFn: func(_ string) error {
				return errors.New("copy failed")
			},
			mountFn: func(_ context.Context, _ blockdev.Ext4Options) error {
				mountCalled = true
				return nil
			},
			unmountFn:  func(_ string) error { return nil },
			removeFile: os.Remove,
		}

		err := runner.run(context.Background())
		require.Error(t, err)
		require.ErrorContains(t, err, "copy failed")
		assert.False(t, mountCalled)

		_, statErr := os.Stat(readyFile)
		assert.True(t, os.IsNotExist(statErr))
	})
}
