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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFormatBlockRunner(t *testing.T) {
	t.Parallel()

	t.Run("invokes formatFn with configured block device", func(t *testing.T) {
		t.Parallel()

		var gotDevice string

		runner := &formatBlockRunner{
			opts: formatBlockOptions{
				blockDevice: "/dev/docker-data",
			},
			formatFn: func(_ context.Context, devicePath string) error {
				gotDevice = devicePath
				return nil
			},
		}

		require.NoError(t, runner.run(context.Background()))
		assert.Equal(t, "/dev/docker-data", gotDevice)
	})

	t.Run("propagates format errors", func(t *testing.T) {
		t.Parallel()

		runner := &formatBlockRunner{
			opts: formatBlockOptions{
				blockDevice: "/dev/docker-data",
			},
			formatFn: func(_ context.Context, _ string) error {
				return errors.New("mkfs.ext4 failed")
			},
		}

		err := runner.run(context.Background())
		require.EqualError(t, err, "mkfs.ext4 failed")
	})

	t.Run("rejects empty block device flag", func(t *testing.T) {
		t.Parallel()

		err := runFormatBlock(context.Background(), formatBlockOptions{})
		require.EqualError(t, err, "--block-device must be set")
	})
}
