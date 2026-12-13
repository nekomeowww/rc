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
)

func TestMountHomeRunnerLifecycle(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	readyFile := filepath.Join(dir, ".rc-home-ready")
	mountPath := filepath.Join(dir, "agent")

	ctx, cancel := context.WithCancel(context.Background())

	var (
		mountedOpts   mountHomeOptions
		unmountedPath string
	)

	runner := &mountHomeRunner{
		opts: mountHomeOptions{
			blockDevice: "/dev/rc-home",
			mountPath:   mountPath,
			readyFile:   readyFile,
			uid:         1000,
			gid:         1000,
		},
		mountFn: func(_ context.Context, opts mountHomeOptions) error {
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
	}, defaultMountHomeShutdownTimeout, defaultDockerLazyPollInterval, "ready file should be written after mount")

	cancel()
	require.NoError(t, <-done)

	assert.Equal(t, "/dev/rc-home", mountedOpts.blockDevice)
	assert.Equal(t, mountPath, mountedOpts.mountPath)
	assert.Equal(t, 1000, mountedOpts.uid)
	assert.Equal(t, 1000, mountedOpts.gid)
	assert.Equal(t, mountPath, unmountedPath)

	_, err := os.Stat(readyFile)
	assert.True(t, os.IsNotExist(err), "ready file should be removed on shutdown")
}

func TestMountHomeRunnerMountFailure(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	readyFile := filepath.Join(dir, ".rc-home-ready")
	unmountCalled := false

	runner := &mountHomeRunner{
		opts: mountHomeOptions{
			blockDevice: "/dev/rc-home",
			mountPath:   filepath.Join(dir, "agent"),
			readyFile:   readyFile,
		},
		mountFn: func(_ context.Context, _ mountHomeOptions) error {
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
