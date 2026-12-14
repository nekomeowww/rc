//go:build !linux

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

package blockdev

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

func mountExt4(ctx context.Context, devicePath, mountPath string, readOnly bool) error {
	mountArgs := []string{"-t", ext4FSType}
	if readOnly {
		mountArgs = append(mountArgs, "-o", "ro,noload")
	}

	mountArgs = append(mountArgs, devicePath, mountPath)

	mountOut, mountErr := exec.CommandContext(ctx, "mount", mountArgs...).CombinedOutput()
	if mountErr != nil {
		return fmt.Errorf("mount %s on %s: %w (%s)", devicePath, mountPath, mountErr, strings.TrimSpace(string(mountOut)))
	}

	return nil
}
